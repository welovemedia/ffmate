package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// callOperation calls an operation of the embedded spec against a fake ffmate answering with status, header and body
func callOperation(t *testing.T, id string, args map[string]any, status int, header http.Header, body string) *mcp.CallToolResult {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	spec, err := LoadSpec()
	require.NoError(t, err)
	client, err := NewClient(srv.URL, spec.BasePath, "")
	require.NoError(t, err)
	return client.Call(context.Background(), findOperation(t, spec, id), args, nil)
}

func texts(r *mcp.CallToolResult) []string {
	var out []string
	for _, c := range r.Content {
		out = append(out, c.(*mcp.TextContent).Text)
	}
	return out
}

func validateOutput(t *testing.T, id string, v any) {
	t.Helper()
	spec, err := LoadSpec()
	require.NoError(t, err)
	b, _ := json.Marshal(findOperation(t, spec, id).OutputSchema)
	var s jsonschema.Schema
	require.NoError(t, json.Unmarshal(b, &s))
	resolved, err := s.Resolve(nil)
	require.NoError(t, err)
	// validate the result as the client sees it
	raw, _ := json.Marshal(v)
	var instance any
	require.NoError(t, json.Unmarshal(raw, &instance))
	assert.NoError(t, resolved.Validate(instance))
}

func TestResultObject(t *testing.T) {
	r := callOperation(t, "getTask", map[string]any{"uuid": "a"}, http.StatusOK, nil, `{"uuid":"a","status":"QUEUED","priority":12345678901234}`)
	assert.False(t, r.IsError)
	assert.Equal(t, []string{`{"priority":12345678901234,"status":"QUEUED","uuid":"a"}`}, texts(r))
	assert.Equal(t, "a", r.StructuredContent.(map[string]any)["uuid"])
	assert.Nil(t, r.Meta, "no pagination without X-Total")
	validateOutput(t, "getTask", r.StructuredContent)
}

func TestResultNoContent(t *testing.T) {
	r := callOperation(t, "deleteTask", map[string]any{"uuid": "a"}, http.StatusNoContent, nil, "")
	assert.False(t, r.IsError)
	assert.Nil(t, r.StructuredContent)
	assert.Equal(t, []string{"success (status 204)"}, texts(r))
}

func TestResultError(t *testing.T) {
	r := callOperation(t, "getTask", map[string]any{"uuid": "a"}, http.StatusBadRequest, nil, `{"message":"task for given uuid not found"}`)
	assert.True(t, r.IsError)
	assert.Nil(t, r.StructuredContent, "errors carry no structured content")
	assert.Contains(t, texts(r)[0], "task for given uuid not found")
}

func TestResultPagination(t *testing.T) {
	header := http.Header{"X-Total": []string{"3"}}
	r := callOperation(t, "listPresets", map[string]any{"page": 0, "perPage": 1}, http.StatusOK, header, `[{"uuid":"p1"}]`)
	assert.Equal(t, &Pagination{Total: 3, Page: 0, PerPage: 1, Returned: 1, HasMore: true}, r.Meta[paginationMeta])
	assert.Equal(t, []string{`[{"uuid":"p1"}]`, "Pagination: page 0, perPage 1, returned 1 of 3 total (hasMore: true)"}, texts(r))
	assert.Len(t, r.StructuredContent, 1)
	validateOutput(t, "listPresets", r.StructuredContent)

	// the last page
	r = callOperation(t, "listPresets", map[string]any{"page": 2, "perPage": 1}, http.StatusOK, header, `[{"uuid":"p3"}]`)
	assert.False(t, r.Meta[paginationMeta].(*Pagination).HasMore)

	// the defaults of the spec apply to omitted arguments
	r = callOperation(t, "listTasks", map[string]any{}, http.StatusOK, header, `[{"uuid":"a"},{"uuid":"b"},{"uuid":"c"}]`)
	p := r.Meta[paginationMeta].(*Pagination)
	assert.Equal(t, 0, p.Page)
	assert.Positive(t, p.PerPage)
	assert.False(t, p.HasMore)

	// the tasks of a batch are its list
	r = callOperation(t, "getBatch", map[string]any{"uuid": "b", "perPage": 2}, http.StatusOK, header, `{"uuid":"b","tasks":[{"uuid":"a"},{"uuid":"b"}]}`)
	assert.Equal(t, &Pagination{Total: 3, Page: 0, PerPage: 2, Returned: 2, HasMore: true}, r.Meta[paginationMeta])
	validateOutput(t, "getBatch", r.StructuredContent)
}

func TestResultTrimsErrors(t *testing.T) {
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	task, _ := json.Marshal(map[string]any{"uuid": "a", "status": "DONE_ERROR", "error": strings.Join(lines, "\n")})
	r := callOperation(t, "getTask", map[string]any{"uuid": "a"}, http.StatusOK, nil, string(task))
	msg := r.StructuredContent.(map[string]any)["error"].(string)
	assert.True(t, strings.HasPrefix(msg, "[... 60 lines omitted from start of error ...]\nline 61\n"), msg)
	assert.True(t, strings.HasSuffix(msg, "\nline 100"))

	// a single long line is cut at the size limit
	long := tailError(strings.Repeat("x", 3*maxErrorSize))
	assert.Contains(t, long, fmt.Sprintf("[... %d bytes omitted from start of error ...]", 2*maxErrorSize))
	assert.LessOrEqual(t, len(long), maxErrorSize+100)

	assert.Equal(t, "short\nerror", tailError("short\nerror"))
}

func TestResultTrimsLongLists(t *testing.T) {
	tasks := make([]map[string]any, 200)
	for i := range tasks {
		tasks[i] = map[string]any{"uuid": fmt.Sprintf("task-%d", i), "name": strings.Repeat("n", 1000)}
	}
	body, _ := json.Marshal(tasks)
	r := callOperation(t, "listTasks", map[string]any{"perPage": 200}, http.StatusOK, http.Header{"X-Total": []string{"500"}}, string(body))

	text := texts(r)
	assert.LessOrEqual(t, len(text[0]), maxResultSize)
	var trimmed []map[string]any
	require.NoError(t, json.Unmarshal([]byte(text[0]), &trimmed), "the text is valid json")
	assert.Less(t, len(trimmed), 200)
	assert.Equal(t, "task-0", trimmed[0]["uuid"], "trailing items are dropped")
	assert.Len(t, r.StructuredContent, len(trimmed))
	assert.Contains(t, text, fmt.Sprintf("Response truncated from 200 to %d items to fit the context budget; narrow it with a smaller perPage or filters.", len(trimmed)))
	// pagination reports what ffmate returned
	assert.Equal(t, 200, r.Meta[paginationMeta].(*Pagination).Returned)
	validateOutput(t, "listTasks", r.StructuredContent)
}

func TestResultTooLarge(t *testing.T) {
	r := callOperation(t, "listTasks", nil, http.StatusOK, nil, `["`+strings.Repeat("x", maxResponseSize)+`"]`)
	assert.True(t, r.IsError)
	assert.Contains(t, texts(r)[0], "larger than 10 MiB")
}

func TestToolsAdvertiseOutputSchema(t *testing.T) {
	srv, _ := newFFmate(t, http.StatusOK, "{}")
	session := connect(t, Options{Server: srv.URL, Version: "1"})
	res, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range res.Tools {
		if tool.Name == "deleteTask" {
			assert.Nil(t, tool.OutputSchema, "no response body")
		}
		if tool.Name == "getTask" {
			assert.NotNil(t, tool.OutputSchema)
		}
	}
}
