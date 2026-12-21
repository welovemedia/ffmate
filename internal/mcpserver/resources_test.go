package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type entity struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// newEntityFFmate serves presets, watchfolders and tasks; unauthorized makes every request fail with 401
func newEntityFFmate(t *testing.T, presets []entity, unauthorized *atomic.Bool) *httptest.Server {
	t.Helper()
	tasks := []entity{{UUID: "task-1", Name: "first"}, {UUID: "task-2", Name: "second"}}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	find := func(list []entity) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			for _, e := range list {
				if e.UUID == r.PathValue("uuid") {
					writeJSON(w, e)
					return
				}
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		}
	}
	mux.HandleFunc("GET /api/v1/presets", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, presets) })
	mux.HandleFunc("GET /api/v1/presets/{uuid}", find(presets))
	mux.HandleFunc("GET /api/v1/tasks", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, tasks) })
	mux.HandleFunc("GET /api/v1/tasks/{uuid}", find(tasks))
	mux.HandleFunc("GET /api/v1/watchfolders", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, []entity{}) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unauthorized != nil && unauthorized.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var testPresets = []entity{{UUID: "p-1", Name: "H264 web"}, {UUID: "p-2", Name: "HEVC archive"}, {UUID: "p-3", Name: "ProRes proxy for web"}}

func TestResourceCapabilities(t *testing.T) {
	session := connect(t, Options{Server: newEntityFFmate(t, testPresets, nil).URL, Version: "1"})
	caps := session.InitializeResult().Capabilities
	require.NotNil(t, caps.Resources)
	assert.False(t, caps.Resources.ListChanged)
	assert.False(t, caps.Resources.Subscribe)
	require.NotNil(t, caps.Prompts)
	assert.False(t, caps.Prompts.ListChanged)
	assert.NotNil(t, caps.Completions)
}

func TestResources(t *testing.T) {
	session := connect(t, Options{Server: newEntityFFmate(t, testPresets, nil).URL, Version: "1"})
	ctx := context.Background()

	list, err := session.ListResources(ctx, nil)
	require.NoError(t, err)
	uris := []string{}
	for _, r := range list.Resources {
		uris = append(uris, r.URI)
	}
	assert.ElementsMatch(t, []string{"ffmate://docs/commands", "ffmate://docs/wildcards", "ffmate://presets", "ffmate://watchfolders"}, uris)

	templates, err := session.ListResourceTemplates(ctx, nil)
	require.NoError(t, err)
	uris = []string{}
	for _, r := range templates.ResourceTemplates {
		uris = append(uris, r.URITemplate)
	}
	assert.ElementsMatch(t, []string{presetTemplate, taskTemplate}, uris)

	// guides
	for _, g := range guides {
		res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: g.uri})
		require.NoError(t, err)
		require.Len(t, res.Contents, 1)
		assert.Equal(t, "text/markdown", res.Contents[0].MIMEType)
		assert.True(t, strings.HasPrefix(res.Contents[0].Text, "# FFmate"))
	}
	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ffmate://docs/wildcards"})
	require.NoError(t, err)
	for _, w := range []string{"INPUT_FILE_BASENAME", "OUTPUT_FILE_DIR", "DATE_SHORTYEAR", "TIMESTAMP_NANOSECONDS", "OS_ARCH", "SOURCE", "UUID", "FFMPEG", "METADATA_"} {
		assert.Contains(t, res.Contents[0].Text, w)
	}

	// live entities
	res, err = session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ffmate://tasks/task-2"})
	require.NoError(t, err)
	assert.Equal(t, "application/json", res.Contents[0].MIMEType)
	assert.JSONEq(t, `{"uuid":"task-2","name":"second"}`, res.Contents[0].Text)

	res, err = session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ffmate://presets"})
	require.NoError(t, err)
	assert.Contains(t, res.Contents[0].Text, "HEVC archive")

	// an unknown entity is an error, not empty contents
	_, err = session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ffmate://tasks/nope"})
	var rpcErr *jsonrpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int64(jsonrpc.CodeInvalidParams), rpcErr.Code)
	assert.Contains(t, string(rpcErr.Data), "ffmate://tasks/nope")
}

func TestResourceUnauthorized(t *testing.T) {
	var unauthorized atomic.Bool
	unauthorized.Store(true)
	session := connect(t, Options{Server: newEntityFFmate(t, testPresets, &unauthorized).URL, Version: "1"})
	_, err := session.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "ffmate://tasks/task-1"})
	var rpcErr *jsonrpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int64(codeUnauthorized), rpcErr.Code)
}

func TestResourceCaching(t *testing.T) {
	server, err := New(Options{Server: newEntityFFmate(t, testPresets, nil).URL, Version: "1"})
	require.NoError(t, err)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	c := &httpRPC{url: srv.URL, version: "2026-07-28"}
	read := func(uri string) map[string]any {
		return resultOf(t, c.call(t, "resources/read", map[string]any{"_meta": requestMeta(false), "uri": uri}))
	}

	guide := read("ffmate://docs/commands")
	assert.InDelta(t, guideTTL.Milliseconds(), guide["ttlMs"], 0)
	assert.Equal(t, "public", guide["cacheScope"])

	task := read("ffmate://tasks/task-1")
	assert.InDelta(t, 0, task["ttlMs"], 0, "live entities are not cached")
	assert.Equal(t, "private", task["cacheScope"])

	prompts := resultOf(t, c.call(t, "prompts/list", map[string]any{"_meta": requestMeta(false)}))
	assert.InDelta(t, cacheTTL.Milliseconds(), prompts["ttlMs"], 0)
}

func TestPrompts(t *testing.T) {
	session := connect(t, Options{Server: newEntityFFmate(t, testPresets, nil).URL, Version: "1"})
	ctx := context.Background()

	list, err := session.ListPrompts(ctx, nil)
	require.NoError(t, err)
	names := []string{}
	for _, p := range list.Prompts {
		names = append(names, p.Name)
	}
	assert.ElementsMatch(t, []string{promptTranscode, promptDiagnose}, names)

	// required arguments are checked
	_, err = session.GetPrompt(ctx, &mcp.GetPromptParams{Name: promptTranscode})
	var rpcErr *jsonrpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int64(jsonrpc.CodeInvalidParams), rpcErr.Code)

	res, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: promptTranscode, Arguments: map[string]string{"input_file": "/media/in.mov", "preset": "p-1", "goal": "web"}})
	require.NoError(t, err)
	require.Len(t, res.Messages, 3)
	text := res.Messages[0].Content.(*mcp.TextContent).Text
	assert.Contains(t, text, `"/media/in.mov"`)
	assert.Contains(t, text, "p-1")
	assert.Contains(t, text, "Goal: web")
	assert.Contains(t, res.Messages[1].Content.(*mcp.EmbeddedResource).Resource.Text, "# FFmate commands")
	assert.Equal(t, "ffmate://docs/wildcards", res.Messages[2].Content.(*mcp.ResourceLink).URI)

	res, err = session.GetPrompt(ctx, &mcp.GetPromptParams{Name: promptDiagnose, Arguments: map[string]string{"task_uuid": "task-1"}})
	require.NoError(t, err)
	assert.Contains(t, res.Messages[0].Content.(*mcp.TextContent).Text, "task-1")
	assert.Equal(t, "ffmate://tasks/task-1", res.Messages[1].Content.(*mcp.ResourceLink).URI)

	_, err = session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "nope"})
	assert.Error(t, err)
}

func TestCompletion(t *testing.T) {
	var unauthorized atomic.Bool
	session := connect(t, Options{Server: newEntityFFmate(t, testPresets, &unauthorized).URL, Version: "1"})
	complete := func(ref *mcp.CompleteReference, arg, value string) mcp.CompletionResultDetails {
		t.Helper()
		res, err := session.Complete(context.Background(), &mcp.CompleteParams{Ref: ref, Argument: mcp.CompleteParamsArgument{Name: arg, Value: value}})
		require.NoError(t, err)
		return res.Completion
	}
	transcode := &mcp.CompleteReference{Type: "ref/prompt", Name: promptTranscode}

	// names and uuids match, prefixes first
	assert.Equal(t, []string{"p-1", "p-3"}, complete(transcode, "preset", "web").Values)
	got := complete(transcode, "preset", "h")
	assert.Equal(t, []string{"p-1", "p-2"}, got.Values, "H264 and HEVC start with h")
	assert.Equal(t, 2, got.Total)
	assert.False(t, got.HasMore)
	assert.Equal(t, []string{"p-2"}, complete(transcode, "preset", "ARCH").Values, "case-insensitive")
	assert.Equal(t, []string{"p-1", "p-2", "p-3"}, complete(transcode, "preset", "").Values)

	assert.Equal(t, []string{"task-2"}, complete(&mcp.CompleteReference{Type: "ref/prompt", Name: promptDiagnose}, "task_uuid", "sec").Values)
	assert.Equal(t, []string{"task-1"}, complete(&mcp.CompleteReference{Type: "ref/resource", URI: taskTemplate}, "uuid", "task-1").Values)
	assert.Equal(t, []string{"p-3"}, complete(&mcp.CompleteReference{Type: "ref/resource", URI: presetTemplate}, "uuid", "p-3").Values)

	// unknown arguments and failures yield no values
	assert.Empty(t, complete(transcode, "input_file", "/").Values)
	unauthorized.Store(true)
	assert.Empty(t, complete(transcode, "preset", "").Values)
}

func TestCompletionCap(t *testing.T) {
	presets := make([]entity, 150)
	for i := range presets {
		presets[i] = entity{UUID: fmt.Sprintf("p-%03d", i), Name: "preset"}
	}
	session := connect(t, Options{Server: newEntityFFmate(t, presets, nil).URL, Version: "1"})
	res, err := session.Complete(context.Background(), &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: promptTranscode},
		Argument: mcp.CompleteParamsArgument{Name: "preset", Value: "p"},
	})
	require.NoError(t, err)
	assert.Len(t, res.Completion.Values, maxCompletions)
	assert.Equal(t, 150, res.Completion.Total)
	assert.True(t, res.Completion.HasMore)
}

func TestRankMatches(t *testing.T) {
	entities := []entity{{"a-1", "proxy for web"}, {"b-2", "Web master"}, {"c-3", "other"}}
	get := func(i int) (string, string) { return entities[i].UUID, entities[i].Name }
	assert.Equal(t, []string{"b-2", "a-1"}, rankMatches("web", 3, get), "prefix matches first")
	assert.Empty(t, rankMatches("zzz", 3, get))
	assert.Len(t, rankMatches("  ", 3, get), 3)
}
