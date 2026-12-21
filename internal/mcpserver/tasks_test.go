package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFFmate keeps tasks in memory and serves the task endpoints used by the tasks extension
type fakeFFmate struct {
	tasks    map[string]*ffmateTask
	batches  map[string][]string
	headers  []http.Header
	canceled []string
	mu       sync.Mutex
	nextID   int
}

func newFakeFFmate(t *testing.T) (*fakeFFmate, *httptest.Server) {
	f := &fakeFFmate{tasks: map[string]*ffmateTask{}, batches: map[string][]string{}}
	mux := http.NewServeMux()
	writeTask := func(w http.ResponseWriter, task *ffmateTask) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(task)
	}
	notFound := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"task for given uuid not found"}`))
	}
	mux.HandleFunc("POST /api/v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["command"] == "" || body["command"] == nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"command is required"}`))
			return
		}
		f.nextID++
		task := &ffmateTask{UUID: fmt.Sprintf("uuid-%d", f.nextID), Status: "QUEUED", CreatedAt: 1764680000000, UpdatedAt: 1764680000000}
		f.tasks[task.UUID] = task
		writeTask(w, task)
	})
	mux.HandleFunc("POST /api/v1/batches", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tasks []map[string]any `json:"tasks"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		batch := fmt.Sprintf("batch-%d", len(f.batches)+1)
		tasks := []*ffmateTask{}
		for range body.Tasks {
			f.nextID++
			task := &ffmateTask{UUID: fmt.Sprintf("uuid-%d", f.nextID), Status: "QUEUED", CreatedAt: 1764680000000 + int64(f.nextID), UpdatedAt: 1764680000000}
			f.tasks[task.UUID] = task
			tasks = append(tasks, task)
		}
		// like ffmate, an empty batch is not stored (no task refers to it)
		for _, task := range tasks {
			f.batches[batch] = append(f.batches[batch], task.UUID)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": batch, "tasks": tasks})
	})
	mux.HandleFunc("GET /api/v1/batches/{uuid}", func(w http.ResponseWriter, r *http.Request) {
		// like ffmate, unknown batches are answered with an empty list of tasks
		ids := f.batches[r.PathValue("uuid")]
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		perPage, _ := strconv.Atoi(r.URL.Query().Get("perPage"))
		tasks := []*ffmateTask{}
		for i := page * perPage; i < len(ids) && i < (page+1)*perPage; i++ {
			tasks = append(tasks, f.tasks[ids[i]])
		}
		w.Header().Set("X-Total", strconv.Itoa(len(ids)))
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": r.PathValue("uuid"), "tasks": tasks})
	})
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.0.0"}`))
	})
	mux.HandleFunc("GET /api/v1/tasks/{uuid}", func(w http.ResponseWriter, r *http.Request) {
		task, ok := f.tasks[r.PathValue("uuid")]
		if !ok {
			notFound(w)
			return
		}
		writeTask(w, task)
	})
	mux.HandleFunc("PATCH /api/v1/tasks/{uuid}/cancel", func(w http.ResponseWriter, r *http.Request) {
		task, ok := f.tasks[r.PathValue("uuid")]
		if !ok {
			notFound(w)
			return
		}
		f.canceled = append(f.canceled, task.UUID)
		task.Status = "DONE_CANCELED"
		writeTask(w, task)
	})
	mux.HandleFunc("PATCH /api/v1/tasks/{uuid}/restart", func(w http.ResponseWriter, r *http.Request) {
		task, ok := f.tasks[r.PathValue("uuid")]
		if !ok {
			notFound(w)
			return
		}
		task.Status = "QUEUED"
		writeTask(w, task)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.headers = append(f.headers, r.Header.Clone())
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeFFmate) set(uuid string, fn func(task *ffmateTask)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.tasks[uuid])
}

func (f *fakeFFmate) lastHeader() http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.headers[len(f.headers)-1]
}

func (f *fakeFFmate) canceledTasks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.canceled...)
}

// rpc sends raw json-rpc requests, so the tasks extension (unknown to the sdk client) can be used
type rpc interface {
	call(t *testing.T, method string, params map[string]any) map[string]any
}

// requestMeta is the per-request _meta of protocol 2026-07-28
func requestMeta(withTasks bool) map[string]any {
	caps := map[string]any{}
	if withTasks {
		caps["extensions"] = map[string]any{tasksExtension: map[string]any{}}
	}
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": caps,
	}
}

type stdioRPC struct {
	w  io.Writer
	r  *bufio.Scanner
	id int
}

func newStdioRPC(t *testing.T, server *mcp.Server) *stdioRPC {
	clientReader, serverWriter := io.Pipe()
	serverReader, clientWriter := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = server.Run(ctx, &mcp.IOTransport{Reader: serverReader, Writer: serverWriter}) }()
	scanner := bufio.NewScanner(clientReader)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	return &stdioRPC{w: clientWriter, r: scanner}
}

func (c *stdioRPC) notify(t *testing.T, method string) {
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	_, err := c.w.Write(append(msg, '\n'))
	require.NoError(t, err)
}

func (c *stdioRPC) call(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	c.id++
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	_, err := c.w.Write(append(msg, '\n'))
	require.NoError(t, err)
	for c.r.Scan() {
		var m map[string]any
		require.NoError(t, json.Unmarshal(c.r.Bytes(), &m))
		if id, ok := m["id"].(float64); ok && int(id) == c.id {
			return m
		}
	}
	t.Fatalf("no response for %s", method)
	return nil
}

type httpRPC struct {
	header  http.Header
	url     string
	version string
	id      int
}

func (c *httpRPC) call(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	c.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	req, err := http.NewRequest(http.MethodPost, c.url, strings.NewReader(string(b)))
	require.NoError(t, err)
	for k, v := range c.header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.version != "" {
		req.Header.Set("Mcp-Protocol-Version", c.version)
	}
	if c.version == "2026-07-28" {
		// the 2026-07-28 http transport requires the method and the name of its target as headers
		req.Header.Set("Mcp-Method", method)
		if name, ok := params["name"].(string); ok {
			req.Header.Set("Mcp-Name", name)
		}
		if id, ok := params["taskId"].(string); ok {
			req.Header.Set("Mcp-Name", id)
		}
		if uri, ok := params["uri"].(string); ok {
			req.Header.Set("Mcp-Name", uri)
		}
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close() // nolint:errcheck
	body, _ := io.ReadAll(res.Body)

	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "data: ")
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["jsonrpc"] != nil {
			return m
		}
	}
	t.Fatalf("no json-rpc response for %s: %d %s", method, res.StatusCode, body)
	return nil
}

func resultOf(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	r, ok := m["result"].(map[string]any)
	require.True(t, ok, "expected a result: %v", m)
	return r
}

func errorCode(t *testing.T, m map[string]any) int {
	t.Helper()
	e, ok := m["error"].(map[string]any)
	require.True(t, ok, "expected an error: %v", m)
	return int(e["code"].(float64))
}

func toolText(t *testing.T, r map[string]any) string {
	t.Helper()
	content := r["content"].([]any)
	return content[0].(map[string]any)["text"].(string)
}

func callTool(name string, args map[string]any, withTasks bool, metaOn bool) map[string]any {
	params := map[string]any{"name": name, "arguments": args}
	if metaOn {
		params["_meta"] = requestMeta(withTasks)
	}
	return params
}

func taskRequest(id string, withTasks bool, metaOn bool) map[string]any {
	params := map[string]any{"taskId": id}
	if metaOn {
		params["_meta"] = requestMeta(withTasks)
	}
	return params
}

var newTaskArgs = map[string]any{"name": "test", "command": "-i ${INPUT_FILE} ${OUTPUT_FILE}"}

// runTaskLifecycle checks the whole task flow, metaOn sends the client capabilities with every request (2026-07-28)
func runTaskLifecycle(t *testing.T, c rpc, f *fakeFFmate, metaOn bool) {
	// task operation -> task handle
	r := resultOf(t, c.call(t, "tools/call", callTool("createTask", newTaskArgs, true, metaOn)))
	assert.Equal(t, "task", r["resultType"])
	assert.Equal(t, "working", r["status"])
	assert.Equal(t, "QUEUED", r["statusMessage"])
	assert.EqualValues(t, 2000, r["pollIntervalMs"])
	assert.Nil(t, r["ttlMs"])
	assert.Contains(t, r, "ttlMs")
	assert.Equal(t, "2025-12-02T12:53:20Z", r["createdAt"])
	assert.NotContains(t, r, "content")
	id := r["taskId"].(string)
	assert.NotEmpty(t, id)

	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "complete", r["resultType"])
	assert.Equal(t, "working", r["status"])
	assert.NotContains(t, r, "result")

	f.set(id, func(task *ffmateTask) { task.Status = "RUNNING"; task.Progress = 42.4; task.Remaining = 190 })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "working", r["status"])
	assert.Equal(t, "RUNNING 42% (about 3m10s left)", r["statusMessage"])

	f.set(id, func(task *ffmateTask) { task.Status = "DONE_SUCCESSFUL"; task.Progress = 100; task.Remaining = -1 })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "completed", r["status"])
	assert.NotContains(t, r, "pollIntervalMs")
	result := r["result"].(map[string]any)
	assert.Contains(t, toolText(t, result), `"status":"DONE_SUCCESSFUL"`)
	assert.Nil(t, result["isError"])

	// canceling a finished task must not change it
	resultOf(t, c.call(t, "tasks/cancel", taskRequest(id, true, metaOn)))
	assert.Empty(t, f.canceledTasks())

	// restartTask is a task operation as well
	r = resultOf(t, c.call(t, "tools/call", callTool("restartTask", map[string]any{"uuid": id}, true, metaOn)))
	assert.Equal(t, "task", r["resultType"])
	assert.Equal(t, id, r["taskId"])

	// a failed ffmate task completes with an error result
	f.set(id, func(task *ffmateTask) { task.Status = "DONE_ERROR"; task.Error = "exit status 1" })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "completed", r["status"])
	assert.Equal(t, "DONE_ERROR: exit status 1", r["statusMessage"])
	assert.Equal(t, true, r["result"].(map[string]any)["isError"])

	// canceling an unfinished task cancels it in ffmate
	f.set(id, func(task *ffmateTask) { task.Status = "RUNNING" })
	r = resultOf(t, c.call(t, "tasks/cancel", taskRequest(id, true, metaOn)))
	assert.Equal(t, "complete", r["resultType"])
	assert.Equal(t, []string{id}, f.canceledTasks())
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, taskCancelled, r["status"])

	// ffmate never asks for input, tasks/update is acknowledged
	r = resultOf(t, c.call(t, "tasks/update", map[string]any{"taskId": id, "inputResponses": map[string]any{}, "_meta": requestMeta(true)}))
	assert.Equal(t, "complete", r["resultType"])

	// unknown tasks
	assert.Equal(t, -32602, errorCode(t, c.call(t, "tasks/get", taskRequest("unknown", true, metaOn))))
	assert.Equal(t, -32602, errorCode(t, c.call(t, "tasks/cancel", taskRequest("unknown", true, metaOn))))

	// a task rejected by ffmate is returned immediately as tool error
	r = resultOf(t, c.call(t, "tools/call", callTool("createTask", map[string]any{}, true, metaOn)))
	assert.Equal(t, true, r["isError"])
	assert.Contains(t, toolText(t, r), "command is required")

	// operations that are no task operations are not affected
	r = resultOf(t, c.call(t, "tools/call", callTool("getVersion", map[string]any{}, true, metaOn)))
	assert.NotEqual(t, "task", r["resultType"])
	assert.Contains(t, toolText(t, r), `"version"`)

	runBatchLifecycle(t, c, f, metaOn)
}

func newBatchArgs(n int) map[string]any {
	tasks := make([]any, n)
	for i := range tasks {
		tasks[i] = map[string]any{"command": "-i ${INPUT_FILE} ${OUTPUT_FILE}"}
	}
	return map[string]any{"tasks": tasks}
}

func batchTaskIDs(t *testing.T, f *fakeFFmate, id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	uuid, ok := strings.CutPrefix(id, batchTaskPrefix)
	require.True(t, ok, "batch task ids are prefixed: %s", id)
	return append([]string{}, f.batches[uuid]...)
}

// runBatchLifecycle checks batches tracked as a single mcp task
func runBatchLifecycle(t *testing.T, c rpc, f *fakeFFmate, metaOn bool) {
	canceledBefore := len(f.canceledTasks())

	r := resultOf(t, c.call(t, "tools/call", callTool("createBatch", newBatchArgs(3), true, metaOn)))
	assert.Equal(t, "task", r["resultType"])
	assert.Equal(t, "working", r["status"])
	assert.Equal(t, "0%: 0/3 tasks done, 0 running, 3 queued", r["statusMessage"])
	assert.EqualValues(t, 2000, r["pollIntervalMs"])
	id := r["taskId"].(string)
	uuids := batchTaskIDs(t, f, id)
	require.Len(t, uuids, 3)

	f.set(uuids[0], func(task *ffmateTask) {
		task.Status = "DONE_SUCCESSFUL"
		task.Progress = 100
		task.UpdatedAt = 1764680100000
	})
	f.set(uuids[1], func(task *ffmateTask) { task.Status = "RUNNING"; task.Progress = 50 })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "complete", r["resultType"])
	assert.Equal(t, id, r["taskId"])
	assert.Equal(t, "working", r["status"])
	assert.Equal(t, "50%: 1/3 tasks done, 1 running, 1 queued", r["statusMessage"])
	assert.Equal(t, "2025-12-02T12:55:00Z", r["lastUpdatedAt"])
	assert.NotContains(t, r, "result")

	// canceling the batch cancels its unfinished tasks only
	resultOf(t, c.call(t, "tasks/cancel", taskRequest(id, true, metaOn)))
	assert.ElementsMatch(t, uuids[1:], f.canceledTasks()[canceledBefore:])

	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "completed", r["status"])
	assert.Equal(t, "3/3 tasks done: 1 DONE_SUCCESSFUL, 2 DONE_CANCELED", r["statusMessage"])
	assert.NotContains(t, r, "pollIntervalMs")
	result := r["result"].(map[string]any)
	assert.Nil(t, result["isError"])
	var batch struct {
		UUID  string       `json:"uuid"`
		Tasks []ffmateTask `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal([]byte(toolText(t, result)), &batch))
	assert.Equal(t, strings.TrimPrefix(id, batchTaskPrefix), batch.UUID)
	assert.Len(t, batch.Tasks, 3)

	// a failed task turns the batch result into an error result
	f.set(uuids[1], func(task *ffmateTask) { task.Status = "DONE_ERROR" })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, "completed", r["status"])
	assert.Equal(t, "3/3 tasks done: 1 DONE_SUCCESSFUL, 1 DONE_ERROR, 1 DONE_CANCELED", r["statusMessage"])
	assert.Equal(t, true, r["result"].(map[string]any)["isError"])

	// a batch that only consists of canceled tasks has the mcp status taskCancelled
	f.set(uuids[0], func(task *ffmateTask) { task.Status = "DONE_CANCELED" })
	f.set(uuids[1], func(task *ffmateTask) { task.Status = "DONE_CANCELED" })
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(id, true, metaOn)))
	assert.Equal(t, taskCancelled, r["status"])
	assert.NotContains(t, r, "result")

	// batches with more tasks than a page of getBatch are read completely
	r = resultOf(t, c.call(t, "tools/call", callTool("createBatch", newBatchArgs(150), true, metaOn)))
	big := r["taskId"].(string)
	for _, uuid := range batchTaskIDs(t, f, big) {
		f.set(uuid, func(task *ffmateTask) { task.Status = "DONE_SUCCESSFUL" })
	}
	r = resultOf(t, c.call(t, "tasks/get", taskRequest(big, true, metaOn)))
	assert.Equal(t, "150/150 tasks done: 150 DONE_SUCCESSFUL", r["statusMessage"])
	require.NoError(t, json.Unmarshal([]byte(toolText(t, r["result"].(map[string]any))), &batch))
	assert.Len(t, batch.Tasks, 150)

	// unknown batches
	assert.Equal(t, -32602, errorCode(t, c.call(t, "tasks/get", taskRequest("batch:unknown", true, metaOn))))
	assert.Equal(t, -32602, errorCode(t, c.call(t, "tasks/get", taskRequest("batch:", true, metaOn))))

	// an empty batch is not stored by ffmate, its result is returned immediately
	r = resultOf(t, c.call(t, "tools/call", callTool("createBatch", newBatchArgs(0), true, metaOn)))
	assert.NotEqual(t, "task", r["resultType"])
	assert.Contains(t, toolText(t, r), `"tasks":[]`)
}

func newTaskServer(t *testing.T, server string, basicAuth string) *mcp.Server {
	s, err := New(Options{Server: server, BasicAuth: basicAuth, Version: "1.0.0"})
	require.NoError(t, err)
	return s
}

func TestTasksStdio(t *testing.T) {
	f, srv := newFakeFFmate(t)
	c := newStdioRPC(t, newTaskServer(t, srv.URL, "user:pass"))

	disc := resultOf(t, c.call(t, "server/discover", map[string]any{"_meta": requestMeta(false)}))
	caps := disc["capabilities"].(map[string]any)
	assert.Contains(t, caps["extensions"], tasksExtension)
	assert.Contains(t, caps, "tools")

	runTaskLifecycle(t, c, f, true)

	// the configured credentials are used for tasks/* as well
	user, pass, ok := (&http.Request{Header: f.lastHeader()}).BasicAuth()
	assert.True(t, ok)
	assert.Equal(t, "user:pass", user+":"+pass)

	// clients without the extension get the immediate result and must not use tasks/*
	r := resultOf(t, c.call(t, "tools/call", callTool("createTask", newTaskArgs, false, true)))
	assert.Equal(t, "complete", r["resultType"])
	assert.Contains(t, toolText(t, r), `"status":"QUEUED"`)
	assert.Equal(t, -32021, errorCode(t, c.call(t, "tasks/get", taskRequest("uuid-1", false, true))))
}

func TestTasksStdioLegacyProtocol(t *testing.T) {
	f, srv := newFakeFFmate(t)
	c := newStdioRPC(t, newTaskServer(t, srv.URL, ""))

	init := resultOf(t, c.call(t, "initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"clientInfo":      map[string]any{"name": "legacy", "version": "1"},
		"capabilities":    map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}},
	}))
	assert.Equal(t, "2025-11-25", init["protocolVersion"])
	assert.Contains(t, init["capabilities"].(map[string]any)["extensions"], tasksExtension)
	c.notify(t, "notifications/initialized")

	// the capabilities declared on initialize apply to the whole session
	runTaskLifecycle(t, c, f, false)
}

func newHTTPTaskServer(t *testing.T, ffmateURL string) *httptest.Server {
	server := newTaskServer(t, ffmateURL, "")
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTasksHTTP(t *testing.T) {
	f, ffmate := newFakeFFmate(t)
	srv := newHTTPTaskServer(t, ffmate.URL)

	c := &httpRPC{url: srv.URL, version: "2026-07-28", header: http.Header{"X-Api-Key": []string{"ffm_key"}}}
	runTaskLifecycle(t, c, f, true)

	// the credentials of the mcp request are forwarded for tasks/* as well
	resultOf(t, c.call(t, "tasks/get", taskRequest("uuid-1", true, true)))
	assert.Equal(t, "ffm_key", f.lastHeader().Get("X-API-Key"))

	// clients without the extension get the immediate result
	r := resultOf(t, c.call(t, "tools/call", callTool("createTask", newTaskArgs, false, true)))
	assert.Contains(t, toolText(t, r), `"status":"QUEUED"`)
	assert.Equal(t, -32021, errorCode(t, c.call(t, "tasks/get", taskRequest("uuid-1", false, true))))
}

// the stateless transport must keep serving clients that initialize a session (protocol < 2026-07-28)
func TestHTTPLegacyClient(t *testing.T) {
	_, ffmate := newFakeFFmate(t)
	srv := newHTTPTaskServer(t, ffmate.URL)

	c := &httpRPC{url: srv.URL}
	init := resultOf(t, c.call(t, "initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"clientInfo":      map[string]any{"name": "legacy", "version": "1"},
		"capabilities":    map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}},
	}))
	assert.Equal(t, "2025-11-25", init["protocolVersion"])

	// without a session the capabilities of initialize are unknown: the immediate result is returned
	c.version = "2025-11-25"
	r := resultOf(t, c.call(t, "tools/call", map[string]any{"name": "createTask", "arguments": newTaskArgs}))
	assert.NotEqual(t, "task", r["resultType"])
	assert.Contains(t, toolText(t, r), `"status":"QUEUED"`)

	tools := resultOf(t, c.call(t, "tools/list", map[string]any{}))
	assert.NotEmpty(t, tools["tools"])
}

func TestFFmateTaskMapping(t *testing.T) {
	tests := []struct {
		task    ffmateTask
		status  string
		message string
	}{
		{ffmateTask{Status: "QUEUED"}, "working", "QUEUED"},
		{ffmateTask{Status: "PRE_PROCESSING"}, "working", "PRE_PROCESSING"},
		{ffmateTask{Status: "RUNNING", Progress: 99.6}, "working", "RUNNING 100%"},
		{ffmateTask{Status: "RUNNING", Progress: 5, Remaining: 3725.4}, "working", "RUNNING 5% (about 1h2m5s left)"},
		{ffmateTask{Status: "RUNNING", Progress: 5, Remaining: -1}, "working", "RUNNING 5%"},
		{ffmateTask{Status: "POST_PROCESSING"}, "working", "POST_PROCESSING"},
		{ffmateTask{Status: "DONE_SUCCESSFUL"}, "completed", "DONE_SUCCESSFUL"},
		{ffmateTask{Status: "DONE_ERROR"}, "completed", "DONE_ERROR"},
		{ffmateTask{Status: "DONE_ERROR", Error: "boom"}, "completed", "DONE_ERROR: boom"},
		{ffmateTask{Status: "DONE_CANCELED"}, taskCancelled, "DONE_CANCELED"},
	}
	for _, tt := range tests {
		t.Run(tt.message, func(t *testing.T) {
			task := newTaskSnapshot(&tt.task, nil).task
			assert.Equal(t, tt.status, task.Status)
			assert.Equal(t, tt.message, task.StatusMessage)
		})
	}
}

func TestNewTasks(t *testing.T) {
	spec, err := LoadSpec()
	require.NoError(t, err)
	tasks, err := newTasks(spec, nil)
	require.NoError(t, err)
	require.NotNil(t, tasks)
	assert.Equal(t, map[string]TaskKind{"createTask": TaskKindTask, "restartTask": TaskKindTask, "createBatch": TaskKindBatch}, tasks.operations)

	// no task operations: the extension is disabled
	tasks, err = newTasks(&Spec{Operations: []Operation{{ID: "getVersion"}}}, nil)
	require.NoError(t, err)
	assert.Nil(t, tasks)

	// task operations need getTask and cancelTask
	_, err = newTasks(&Spec{Operations: []Operation{{ID: "createTask", TaskKind: TaskKindTask}}}, nil)
	assert.Error(t, err)

	// batch operations need getBatch
	_, err = newTasks(&Spec{Operations: []Operation{{ID: getTaskOperation}, {ID: cancelTaskOperation}, {ID: "createBatch", TaskKind: TaskKindBatch}}}, nil)
	assert.Error(t, err)
}

func TestLoadBatchPaginatesWithoutXTotal(t *testing.T) {
	const totalTasks = batchPageSize + 5
	all := make([]ffmateTask, totalTasks)
	for i := range all {
		all[i] = ffmateTask{UUID: fmt.Sprintf("task-%d", i+1), Status: ffmateDoneSuccessful}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		perPage, _ := strconv.Atoi(r.URL.Query().Get("perPage"))
		start := page * perPage
		end := min(start+perPage, len(all))
		var slice []ffmateTask
		if start < len(all) {
			slice = all[start:end]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "batch-no-total", "tasks": slice})
	}))
	t.Cleanup(srv.Close)

	spec, err := LoadSpec()
	require.NoError(t, err)
	client, err := NewClient(srv.URL, spec.BasePath, "")
	require.NoError(t, err)
	ts, err := newTasks(spec, client)
	require.NoError(t, err)

	snap, err := ts.loadBatch(context.Background(), "batch-no-total")
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%d/%d tasks done: %d DONE_SUCCESSFUL", totalTasks, totalTasks, totalTasks), snap.task.StatusMessage)
}

func TestRetryingTaskIsWorking(t *testing.T) {
	retrying := newTaskSnapshot(&ffmateTask{UUID: "a", Status: ffmateDoneError, Error: "boom", Retries: 2, Retried: 0}, nil)
	assert.Equal(t, taskWorking, retrying.task.Status, "a failed task that will be retried is not final")
	assert.Equal(t, "RETRYING (1/2): boom", retrying.task.StatusMessage)
	assert.Nil(t, retrying.result())
	assert.Equal(t, []string{"a"}, retrying.pending)

	exhausted := newTaskSnapshot(&ffmateTask{UUID: "a", Status: ffmateDoneError, Error: "boom", Retries: 2, Retried: 2}, []byte(`{}`))
	assert.Equal(t, taskCompleted, exhausted.task.Status)
	assert.True(t, exhausted.result().IsError)

	batch := newBatchSnapshot("b", []ffmateTask{
		{UUID: "a", Status: ffmateDoneSuccessful},
		{UUID: "b", Status: ffmateDoneError, Retries: 1, Retried: 0},
	}, nil)
	assert.Equal(t, taskWorking, batch.task.Status, "a batch with a retrying task is not finished")
	assert.Equal(t, "50%: 1/2 tasks done, 0 running, 0 queued, 1 retrying", batch.task.StatusMessage)
	assert.Equal(t, []string{"b"}, batch.pending)
}

func TestTasksHTTPRejectsMismatchedMcpName(t *testing.T) {
	_, ffmate := newFakeFFmate(t)
	srv := newHTTPTaskServer(t, ffmate.URL)
	c := &httpRPC{url: srv.URL, version: "2026-07-28"}
	r := resultOf(t, c.call(t, "tools/call", callTool("createTask", newTaskArgs, true, true)))
	id := r["taskId"].(string)

	// httpRPC sets Mcp-Name from taskId; send the request by hand with a different header
	req := taskRequest(id, true, true)
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tasks/get", "params": req})
	httpReq, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(string(b)))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	httpReq.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	httpReq.Header.Set("Mcp-Method", "tasks/get")
	httpReq.Header.Set("Mcp-Name", "wrong-task-id")
	res, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer res.Body.Close() // nolint:errcheck
	body, _ := io.ReadAll(res.Body)
	assert.Contains(t, string(body), `"code":-32020`, "header mismatch")
}

func TestCancelBatchIsBestEffort(t *testing.T) {
	var mu sync.Mutex
	canceled := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			tasks := []ffmateTask{{UUID: "t1", Status: "QUEUED"}, {UUID: "t2", Status: "QUEUED"}, {UUID: "t3", Status: "QUEUED"}, {UUID: "gone", Status: "QUEUED"}}
			_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "b", "tasks": tasks})
			return
		}
		uuid := strings.Split(r.URL.Path, "/")[4]
		switch uuid {
		case "t1":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
			return
		case "gone":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"task for given uuid not found"}`))
			return
		}
		mu.Lock()
		canceled = append(canceled, uuid)
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	spec, err := LoadSpec()
	require.NoError(t, err)
	client, err := NewClient(srv.URL, spec.BasePath, "")
	require.NoError(t, err)
	ts, err := newTasks(spec, client)
	require.NoError(t, err)

	meta := mcp.Meta{mcp.MetaKeyClientCapabilities: map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}}}
	_, err = ts.cancel(context.Background(), nil, &taskParams{ParamsBase: mcp.ParamsBase{Meta: meta}, TaskID: "batch:b"})
	assert.Error(t, err, "the failed cancel is reported")
	assert.ElementsMatch(t, []string{"t2", "t3"}, canceled, "the other tasks are canceled anyway")
}

func TestLargeBatchResultIsSummarized(t *testing.T) {
	tasks := make([]ffmateTask, 50)
	raw := make([]json.RawMessage, len(tasks))
	for i := range tasks {
		tasks[i] = ffmateTask{UUID: fmt.Sprintf("t%d", i), Name: "n", Status: ffmateDoneError, Error: strings.Repeat("e", 10000)}
		raw[i], _ = json.Marshal(tasks[i])
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "b", "tasks": raw})
	}))
	t.Cleanup(srv.Close)

	spec, err := LoadSpec()
	require.NoError(t, err)
	client, err := NewClient(srv.URL, spec.BasePath, "")
	require.NoError(t, err)
	ts, err := newTasks(spec, client)
	require.NoError(t, err)

	snap, err := ts.loadBatch(context.Background(), "b")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(snap.body), maxBatchResultSize)
	assert.Contains(t, string(snap.body), `"note"`)
	assert.Contains(t, string(snap.body), `"DONE_ERROR":50`)
}

func TestResponseErrorAuth(t *testing.T) {
	for status, code := range map[int]int64{401: codeUnauthorized, 403: codeForbidden, 400: -32602, 404: -32602, 500: -32603} {
		err := responseError(&Response{StatusCode: status, Body: []byte(`{"message":"x"}`)})
		var rpcErr *jsonrpc.Error
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, code, rpcErr.Code, "status %d", status)
	}
}
