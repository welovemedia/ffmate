package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Header http.Header
	Method string
	URI    string
	Body   string
}

// newFFmate starts a fake ffmate instance that records the requests and answers with the given status and body
func newFFmate(t *testing.T, status int, body string) (*httptest.Server, func() recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var last recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		last = recordedRequest{Method: r.Method, URI: r.URL.RequestURI(), Body: string(b), Header: r.Header.Clone()}
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func connect(t *testing.T, opts Options) *mcp.ClientSession {
	t.Helper()
	server, err := New(opts)
	require.NoError(t, err)

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err = server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, session *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func text(res *mcp.CallToolResult) string {
	return res.Content[0].(*mcp.TextContent).Text
}

func TestListTools(t *testing.T) {
	srv, _ := newFFmate(t, http.StatusOK, "{}")
	session := connect(t, Options{Server: srv.URL, Version: "1.2.3"})

	spec, err := LoadSpec()
	require.NoError(t, err)

	res, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	assert.Len(t, res.Tools, len(spec.Operations))

	tools := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}
	assert.Equal(t, "1.2.3", session.InitializeResult().ServerInfo.Version)

	assert.True(t, tools["listTasks"].Annotations.ReadOnlyHint)
	assert.True(t, *tools["deleteTask"].Annotations.DestructiveHint)
	assert.False(t, tools["createTask"].Annotations.ReadOnlyHint)
	for name, tool := range tools {
		// omitted destructive and open world hints default to true: all hints are explicit
		require.NotNil(t, tool.Annotations.DestructiveHint, name)
		require.NotNil(t, tool.Annotations.OpenWorldHint, name)
	}
	assert.False(t, *tools["cancelTask"].Annotations.DestructiveHint)
	assert.True(t, tools["cancelTask"].Annotations.IdempotentHint)
	assert.True(t, *tools["createTask"].Annotations.OpenWorldHint)
	assert.False(t, *tools["getTask"].Annotations.OpenWorldHint)
	assert.Nil(t, tools["createTask"].InputSchema.(map[string]any)["properties"].(map[string]any)["body"], "the body is flattened")
	assert.Equal(t, "Add a new task", tools["createTask"].Title)
}

func TestCallToolBuildsRequest(t *testing.T) {
	srv, last := newFFmate(t, http.StatusOK, `{"uuid":"a b"}`)
	session := connect(t, Options{Server: srv.URL + "/", BasicAuth: "user:pass"})

	res := call(t, session, "updatePreset", map[string]any{"uuid": "a b/c", "name": "x", "priority": 2})
	assert.False(t, res.IsError, text(res))
	assert.Equal(t, `{"uuid":"a b"}`, text(res))

	req := last()
	assert.Equal(t, http.MethodPut, req.Method)
	assert.Equal(t, "/api/v1/presets/a%20b%2Fc", req.URI)
	assert.JSONEq(t, `{"name":"x","priority":2}`, req.Body)
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	username, password, ok := (&http.Request{Header: req.Header}).BasicAuth()
	assert.True(t, ok)
	assert.Equal(t, "user", username)
	assert.Equal(t, "pass", password)

	res = call(t, session, "listTasks", map[string]any{"page": 2, "perPage": 50, "status": "RUNNING"})
	assert.False(t, res.IsError, text(res))
	assert.Equal(t, "/api/v1/tasks?page=2&perPage=50&status=RUNNING", last().URI)
}

func TestCallToolErrors(t *testing.T) {
	srv, _ := newFFmate(t, http.StatusBadRequest, `{"message":"task for given uuid not found"}`)
	session := connect(t, Options{Server: srv.URL})

	res := call(t, session, "getTask", map[string]any{"uuid": "unknown"})
	assert.True(t, res.IsError)
	assert.Contains(t, text(res), "status 400")
	assert.Contains(t, text(res), "task for given uuid not found")

	// the request body is validated by ffmate, path parameters must be checked before building the url
	res = call(t, session, "getTask", map[string]any{})
	assert.True(t, res.IsError)
	assert.Equal(t, `missing required argument "uuid"`, text(res))
	res = call(t, session, "getTask", map[string]any{"uuid": ""})
	assert.True(t, res.IsError)
	assert.Equal(t, `argument "uuid" must not be empty`, text(res))

	unreachable := connect(t, Options{Server: "http://127.0.0.1:1"})
	res = call(t, unreachable, "getVersion", map[string]any{})
	assert.True(t, res.IsError)
	assert.Contains(t, text(res), "failed to reach ffmate")
}

func TestCallToolNoContent(t *testing.T) {
	srv, last := newFFmate(t, http.StatusNoContent, "")
	session := connect(t, Options{Server: srv.URL})

	res := call(t, session, "deleteTask", map[string]any{"uuid": "abc"})
	assert.False(t, res.IsError)
	assert.Equal(t, "success (status 204)", text(res))
	assert.Equal(t, http.MethodDelete, last().Method)
	assert.Empty(t, last().Header.Get("Authorization"), "no credentials must be sent when none are configured")
}

func TestForwardHeaders(t *testing.T) {
	srv, last := newFFmate(t, http.StatusOK, "{}")
	client, err := NewClient(srv.URL, "/api/v1", "static:secret")
	require.NoError(t, err)
	op := &Operation{ID: "getVersion", Method: http.MethodGet, Path: "/version"}

	// credentials of the incoming request take precedence over the static basic auth
	incoming := http.Header{}
	incoming.Set("X-API-Key", "key-123")
	res := client.Call(context.Background(), op, nil, incoming)
	assert.False(t, res.IsError)
	assert.Equal(t, "key-123", last().Header.Get("X-API-Key"))
	assert.Empty(t, last().Header.Get("Authorization"))

	incoming = http.Header{}
	incoming.Set("Authorization", "Basic Zm9vOmJhcg==")
	client.Call(context.Background(), op, nil, incoming)
	assert.Equal(t, "Basic Zm9vOmJhcg==", last().Header.Get("Authorization"))

	// a bearer token is an api key, ffmate expects it as X-API-Key
	incoming = http.Header{}
	incoming.Set("Authorization", "Bearer ffm_token")
	client.Call(context.Background(), op, nil, incoming)
	assert.Equal(t, "ffm_token", last().Header.Get("X-API-Key"))
	assert.Empty(t, last().Header.Get("Authorization"))

	// without incoming credentials the static basic auth is used
	client.Call(context.Background(), op, nil, nil)
	assert.Equal(t, "Basic c3RhdGljOnNlY3JldA==", last().Header.Get("Authorization"))
	assert.Empty(t, last().Header.Get("X-API-Key"))

	// credentials without a colon are an api key
	client, err = NewClient(srv.URL, "/api/v1", "ffm_abc-123")
	require.NoError(t, err)
	client.Call(context.Background(), op, nil, nil)
	assert.Equal(t, "ffm_abc-123", last().Header.Get("X-API-Key"))
	assert.Empty(t, last().Header.Get("Authorization"))
}

func TestNewClientValidation(t *testing.T) {
	for _, server := range []string{"", "localhost:3000", "ftp://localhost", "http://"} {
		_, err := NewClient(server, "/api/v1", "")
		assert.Error(t, err, "server %q", server)
	}
	client, err := NewClient("https://ffmate.example.com/prefix/", "/api/v1", "")
	require.NoError(t, err)
	assert.Equal(t, "https://ffmate.example.com/prefix/api/v1", client.baseURL)
}

func TestStringify(t *testing.T) {
	assert.Equal(t, "2", stringify(float64(2)))
	assert.Equal(t, "2.5", stringify(2.5))
	assert.Equal(t, "true", stringify(true))
	assert.Equal(t, "abc", stringify("abc"))
	raw, _ := json.Marshal(map[string]any{"a": 1})
	assert.Equal(t, string(raw), stringify(string(raw)))
}

func TestInstructions(t *testing.T) {
	const internalURL = "http://10.0.1.42:3000"
	session := connect(t, Options{Server: internalURL, Version: "1"})
	got := session.InitializeResult().Instructions
	assert.Equal(t, instructions, got)
	assert.Less(t, len(got), 2500, "clients may cut long instructions")
	assert.NotContains(t, got, internalURL, "the ffmate instance must not be exposed")
	assert.NotContains(t, got, "%!", "no formatting leftovers")

	// server/discover (2026-07-28) returns the same instructions
	server, err := New(Options{Server: internalURL, Version: "1"})
	require.NoError(t, err)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	discover := resultOf(t, (&httpRPC{url: srv.URL, version: "2026-07-28"}).call(t, "server/discover", map[string]any{"_meta": requestMeta(false)}))
	assert.Equal(t, instructions, discover["instructions"])

	// every tool named in the instructions exists
	spec, err := LoadSpec()
	require.NoError(t, err)
	tools := map[string]bool{}
	for _, op := range spec.Operations {
		tools[op.ID] = true
	}
	named := regexp.MustCompile("`([a-z][A-Za-z]+)`").FindAllStringSubmatch(got, -1)
	require.NotEmpty(t, named)
	for _, m := range named {
		if m[1] == "command" || m[1] == "preset" || m[1] == "ffmpeg" {
			continue
		}
		assert.True(t, tools[m[1]], "unknown tool %q in the instructions", m[1])
	}
}

func TestDiscoverMetadataAndCaching(t *testing.T) {
	server, err := New(Options{Server: "http://127.0.0.1:1", Version: "2.4.0"})
	require.NoError(t, err)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	c := &httpRPC{url: srv.URL, version: "2026-07-28"}

	discover := resultOf(t, c.call(t, "server/discover", map[string]any{"_meta": requestMeta(false)}))
	assert.InDelta(t, 300000, discover["ttlMs"], 0)
	assert.Equal(t, "public", discover["cacheScope"])
	capabilities := discover["capabilities"].(map[string]any)
	assert.Contains(t, capabilities, "tools")
	assert.NotEqual(t, true, capabilities["tools"].(map[string]any)["listChanged"], "the tools never change")
	assert.NotContains(t, capabilities, "logging")
	assert.Contains(t, capabilities["extensions"], tasksExtension)

	info := discover["_meta"].(map[string]any)["io.modelcontextprotocol/serverInfo"].(map[string]any)
	assert.Equal(t, "FFmate", info["title"])
	assert.Equal(t, "2.4.0", info["version"])
	assert.NotEmpty(t, info["description"])
	assert.Equal(t, "https://ffmate.io", info["websiteUrl"])
	icon := info["icons"].([]any)[0].(map[string]any)
	assert.True(t, strings.HasPrefix(icon["src"].(string), "https://"), "the icon is referenced, not embedded")

	tools := resultOf(t, c.call(t, "tools/list", map[string]any{"_meta": requestMeta(false)}))
	assert.InDelta(t, 300000, tools["ttlMs"], 0)
	assert.Equal(t, "public", tools["cacheScope"])
}
