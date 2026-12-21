package mcpserver

// Support for the mcp tasks extension (io.modelcontextprotocol/tasks, protocol 2026-07-28):
// https://tasks.extensions.modelcontextprotocol.io/specification/2026-07-28/tasks
//
// Tool calls of operations marked with `@x-mcp-task` return a task handle instead of the immediate response, if the
// client declared the extension. No state is kept in the mcp server, the task id refers to ffmate directly:
//   - "<uuid>" is the ffmate task with this uuid (operations marked with `@x-mcp-task "task"`)
//   - "batch:<uuid>" is the ffmate batch with this uuid, it tracks all tasks of the batch (`@x-mcp-task "batch"`)
//
// tasks/get, tasks/update and tasks/cancel are answered by asking the ffmate instance.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	tasksExtension = "io.modelcontextprotocol/tasks"

	// json-rpc error codes (implementation defined server errors) for credentials rejected by the ffmate instance
	codeUnauthorized = -32001
	codeForbidden    = -32003

	// maxBatchResultSize is the size above which the result of a finished batch is summarized
	maxBatchResultSize = 256 << 10
	// maxSummaryErrorLength is the length error messages are cut to in a summarized batch result
	maxSummaryErrorLength = 500
	// cancelConcurrency is the number of tasks of a batch canceled at the same time
	cancelConcurrency = 5

	// taskPollInterval is suggested to clients polling tasks/get
	taskPollInterval = 2 * time.Second

	// batchTaskPrefix marks task ids that refer to an ffmate batch
	batchTaskPrefix = "batch:"
	// batchPageSize is the maximum page size of getBatch
	batchPageSize = 100

	// the operations used to answer tasks/get and tasks/cancel
	getTaskOperation    = "getTask"
	cancelTaskOperation = "cancelTask"
	getBatchOperation   = "getBatch"

	resultTypeTask     = "task"
	resultTypeComplete = "complete"
)

// mcp task status
const (
	taskWorking   = "working"
	taskCompleted = "completed"
	taskCancelled = "cancelled" // nolint:misspell // spelling defined by the spec
)

// ffmate task status
const (
	ffmateDoneSuccessful = "DONE_SUCCESSFUL"
	ffmateDoneError      = "DONE_ERROR"
	ffmateDoneCanceled   = "DONE_CANCELED"
	ffmateQueued         = "QUEUED"
	ffmateRunning        = "RUNNING"
)

// Task is the state of a task as defined by the tasks extension
type Task struct {
	TTLMs          *int64 `json:"ttlMs"`
	TaskID         string `json:"taskId"`
	Status         string `json:"status"`
	StatusMessage  string `json:"statusMessage,omitempty"`
	CreatedAt      string `json:"createdAt"`
	LastUpdatedAt  string `json:"lastUpdatedAt"`
	PollIntervalMs int64  `json:"pollIntervalMs,omitempty"`
}

// createTaskResult is returned by tools/call instead of a [mcp.CallToolResult]
type createTaskResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
	Task
}

// getTaskResult is the answer to tasks/get; completed tasks carry the result of the tool call
type getTaskResult struct {
	mcp.ResultBase
	Result     *mcp.CallToolResult `json:"result,omitempty"`
	ResultType string              `json:"resultType"`
	Task
}

// ackResult is the empty answer to tasks/update and tasks/cancel
type ackResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
}

type taskParams struct {
	mcp.ParamsBase
	InputResponses map[string]any `json:"inputResponses,omitempty"`
	TaskID         string         `json:"taskId"`
}

// ffmateTask holds the fields of an ffmate task (dto.Task) that are needed to describe an mcp task
type ffmateTask struct {
	UUID      string  `json:"uuid"`
	Name      string  `json:"name"`
	Status    string  `json:"status"`
	Error     string  `json:"error"`
	Progress  float64 `json:"progress"`
	Remaining float64 `json:"remaining"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
	Retries   int     `json:"retries"`
	Retried   int     `json:"retried"`
}

// retrying reports whether a failed task will be retried by ffmate (DONE_ERROR is not final then)
func (t *ffmateTask) retrying() bool {
	return t.Status == ffmateDoneError && t.Retries > 0 && t.Retried < t.Retries
}

func (t *ffmateTask) done() bool {
	if t.retrying() {
		return false
	}
	return t.Status == ffmateDoneSuccessful || t.Status == ffmateDoneError || t.Status == ffmateDoneCanceled
}

// mcpStatus maps the ffmate status onto the mcp task status.
// DONE_ERROR is "completed" as the tool result carries the error, "failed" is reserved for json-rpc errors.
func (t *ffmateTask) mcpStatus() string {
	if t.retrying() {
		return taskWorking
	}
	switch t.Status {
	case ffmateDoneSuccessful, ffmateDoneError:
		return taskCompleted
	case ffmateDoneCanceled:
		return taskCancelled
	default:
		return taskWorking
	}
}

func (t *ffmateTask) statusMessage() string {
	if t.retrying() {
		msg := fmt.Sprintf("RETRYING (%d/%d)", t.Retried+1, t.Retries)
		if t.Error != "" {
			msg += ": " + t.Error
		}
		return msg
	}
	switch t.Status {
	case ffmateRunning:
		msg := fmt.Sprintf("RUNNING %.0f%%", t.Progress)
		if t.Remaining > 0 {
			msg += fmt.Sprintf(" (about %s left)", (time.Duration(t.Remaining) * time.Second).Round(time.Second))
		}
		return msg
	case ffmateDoneError:
		if t.Error != "" {
			return "DONE_ERROR: " + t.Error
		}
	}
	return t.Status
}

// snapshot is the current state of an mcp task, which is either a single ffmate task or a batch
type snapshot struct {
	// body is the result of the tool call once the task is completed
	body []byte
	// pending holds the uuids of the unfinished ffmate tasks
	pending []string
	task    Task
	isError bool
}

func newTaskSnapshot(t *ffmateTask, body []byte) *snapshot {
	s := &snapshot{
		task: Task{
			TaskID:        t.UUID,
			Status:        t.mcpStatus(),
			StatusMessage: t.statusMessage(),
			CreatedAt:     formatMillis(t.CreatedAt),
			LastUpdatedAt: formatMillis(t.UpdatedAt),
		},
		body:    body,
		isError: t.Status == ffmateDoneError,
	}
	if !t.done() {
		s.pending = []string{t.UUID}
	}
	s.finish()
	return s
}

// newBatchSnapshot aggregates the tasks of a batch: it is working until all tasks are done, taskCancelled if all tasks
// have been canceled and completed otherwise. Failed tasks turn the result into an error result.
func newBatchSnapshot(uuid string, tasks []ffmateTask, body []byte) *snapshot {
	s := &snapshot{task: Task{TaskID: batchTaskPrefix + uuid}, body: body}

	var created, updated int64
	var progress float64
	var running, queued, retrying int
	done := map[string]int{}
	for i := range tasks {
		t := &tasks[i]
		if created == 0 || (t.CreatedAt > 0 && t.CreatedAt < created) {
			created = t.CreatedAt
		}
		updated = max(updated, t.UpdatedAt)

		switch {
		case t.done():
			done[t.Status]++
			progress += 100
		case t.retrying():
			retrying++
			progress += t.Progress
			s.pending = append(s.pending, t.UUID)
		case t.Status == ffmateQueued:
			queued++
			s.pending = append(s.pending, t.UUID)
		default:
			running++
			progress += t.Progress
			s.pending = append(s.pending, t.UUID)
		}
	}
	s.task.CreatedAt = formatMillis(created)
	s.task.LastUpdatedAt = formatMillis(updated)
	s.isError = done[ffmateDoneError] > 0

	total := len(tasks)
	finished := done[ffmateDoneSuccessful] + done[ffmateDoneError] + done[ffmateDoneCanceled]
	switch {
	case finished < total:
		s.task.Status = taskWorking
		s.task.StatusMessage = fmt.Sprintf("%.0f%%: %d/%d tasks done, %d running, %d queued", progress/float64(total), finished, total, running, queued)
		if retrying > 0 {
			s.task.StatusMessage += fmt.Sprintf(", %d retrying", retrying)
		}
	case done[ffmateDoneCanceled] == total:
		s.task.Status = taskCancelled
		s.task.StatusMessage = fmt.Sprintf("%d/%d tasks DONE_CANCELED", total, total)
	default:
		s.task.Status = taskCompleted
		parts := []string{}
		for _, status := range []string{ffmateDoneSuccessful, ffmateDoneError, ffmateDoneCanceled} {
			if done[status] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", done[status], status))
			}
		}
		s.task.StatusMessage = fmt.Sprintf("%d/%d tasks done: %s", finished, total, strings.Join(parts, ", "))
	}
	s.finish()
	return s
}

func (s *snapshot) finish() {
	if s.task.Status == taskWorking {
		s.task.PollIntervalMs = taskPollInterval.Milliseconds()
	}
}

// result is the result of the tool call, it is only available for completed tasks
func (s *snapshot) result() *mcp.CallToolResult {
	if s.task.Status != taskCompleted {
		return nil
	}
	if s.isError {
		// errors carry no structured content
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(s.errorBody())}},
			IsError: true,
		}
	}
	v, ok := parseJSON(s.body)
	if !ok {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSpace(string(s.body))}}}
	}
	v = trimErrors(v)
	text, _ := json.Marshal(v)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(text)}}, StructuredContent: v}
}

// errorBody is the body with the errors of tasks shortened to their end
func (s *snapshot) errorBody() []byte {
	if v, ok := parseJSON(s.body); ok {
		if b, err := json.Marshal(trimErrors(v)); err == nil {
			return b
		}
	}
	return bytes.TrimSpace(s.body)
}

func formatMillis(ms int64) string {
	if ms <= 0 {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// tasks implements the tasks extension for all operations marked with [ExtensionTask]
type tasks struct {
	client     *Client
	getTask    *Operation
	cancelTask *Operation
	getBatch   *Operation
	operations map[string]TaskKind // tool name -> what it responds with
}

// newTasks returns nil if no operation is marked as task
func newTasks(spec *Spec, client *Client) (*tasks, error) {
	t := &tasks{client: client, operations: map[string]TaskKind{}}
	batches := false
	for i := range spec.Operations {
		op := &spec.Operations[i]
		switch op.ID {
		case getTaskOperation:
			t.getTask = op
		case cancelTaskOperation:
			t.cancelTask = op
		case getBatchOperation:
			t.getBatch = op
		}
		if op.TaskKind != "" {
			t.operations[op.ID] = op.TaskKind
			batches = batches || op.TaskKind == TaskKindBatch
		}
	}
	if len(t.operations) == 0 {
		return nil, nil
	}
	if t.getTask == nil || t.cancelTask == nil {
		return nil, fmt.Errorf("operations %q and %q are required to support tasks", getTaskOperation, cancelTaskOperation)
	}
	if batches && t.getBatch == nil {
		return nil, fmt.Errorf("operation %q is required to support batches as tasks", getBatchOperation)
	}
	return t, nil
}

func (t *tasks) register(server *mcp.Server) error {
	server.AddReceivingMiddleware(t.middleware)
	if err := mcp.AddReceivingCustomMethod(server, "tasks/get", t.get); err != nil {
		return err
	}
	if err := mcp.AddReceivingCustomMethod(server, "tasks/update", t.update); err != nil {
		return err
	}
	return mcp.AddReceivingCustomMethod(server, "tasks/cancel", t.cancel)
}

type requestExtraKey struct{}

// middleware turns tool calls of task operations into task handles. It also passes the request extra (http headers)
// on to the tasks/* handlers, which only receive the params.
func (t *tasks) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		ctx = context.WithValue(ctx, requestExtraKey{}, req.GetExtra())

		call, ok := req.(*mcp.CallToolRequest)
		if !ok || method != "tools/call" || !supportsTasks(call.ClientCapabilities()) {
			return next(ctx, method, req)
		}
		kind := t.operations[call.Params.Name]
		if kind == "" {
			return next(ctx, method, req)
		}

		res, err := next(ctx, method, req)
		if err != nil {
			return nil, err
		}
		// errors (eg. a rejected task) and unexpected responses are returned immediately
		result, ok := res.(*mcp.CallToolResult)
		if !ok || result.IsError {
			return res, nil
		}
		s, err := snapshotOfResult(kind, result)
		if err != nil {
			return res, nil
		}
		return &createTaskResult{ResultType: resultTypeTask, Task: s.task}, nil
	}
}

// snapshotOfResult reads the ffmate task or batch from the result of a tool call
func snapshotOfResult(kind TaskKind, result *mcp.CallToolResult) (*snapshot, error) {
	// the first content is the response of ffmate, others are notes
	if len(result.Content) == 0 {
		return nil, fmt.Errorf("expected a content")
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		return nil, fmt.Errorf("expected text content")
	}
	body := []byte(text.Text)

	if kind == TaskKindBatch {
		var batch struct {
			UUID  string       `json:"uuid"`
			Tasks []ffmateTask `json:"tasks"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, err
		}
		// an empty batch is not stored by ffmate, so there is nothing to track
		if batch.UUID == "" || len(batch.Tasks) == 0 {
			return nil, fmt.Errorf("response has no batch uuid or no tasks")
		}
		return newBatchSnapshot(batch.UUID, batch.Tasks, body), nil
	}

	var task ffmateTask
	if err := json.Unmarshal(body, &task); err != nil {
		return nil, err
	}
	if task.UUID == "" {
		return nil, fmt.Errorf("response has no task uuid")
	}
	return newTaskSnapshot(&task, body), nil
}

func (t *tasks) get(ctx context.Context, ss *mcp.ServerSession, p *taskParams) (*getTaskResult, error) {
	if err := checkTaskRequest(ctx, ss, p); err != nil {
		return nil, err
	}
	s, err := t.load(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	return &getTaskResult{ResultType: resultTypeComplete, Task: s.task, Result: s.result()}, nil
}

// update acknowledges input responses: ffmate tasks never ask for input, so there is nothing to apply
func (t *tasks) update(ctx context.Context, ss *mcp.ServerSession, p *taskParams) (*ackResult, error) {
	if err := checkTaskRequest(ctx, ss, p); err != nil {
		return nil, err
	}
	if _, err := t.load(ctx, p.TaskID); err != nil {
		return nil, err
	}
	return &ackResult{ResultType: resultTypeComplete}, nil
}

// cancel cancels all unfinished ffmate tasks: ffmate would turn finished tasks into canceled ones
func (t *tasks) cancel(ctx context.Context, ss *mcp.ServerSession, p *taskParams) (*ackResult, error) {
	if err := checkTaskRequest(ctx, ss, p); err != nil {
		return nil, err
	}
	s, err := t.load(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	// best effort: every pending task is canceled, a failure does not stop the others
	header := incomingHeader(ctx)
	var mu sync.Mutex
	var errs []error
	group := make(chan struct{}, cancelConcurrency)
	var wg sync.WaitGroup
	for _, uuid := range s.pending {
		wg.Add(1)
		group <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-group }()
			res, err := t.client.Do(ctx, t.cancelTask, map[string]any{"uuid": uuid}, header)
			if err == nil && !res.OK() {
				// a task deleted in the meantime has nothing left to cancel
				if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotFound {
					return
				}
				err = responseError(res)
			}
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		if rpcErr, ok := errs[0].(*jsonrpc.Error); ok && len(errs) == 1 {
			return nil, rpcErr
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: fmt.Sprintf("failed to cancel %d of %d tasks: %v", len(errs), len(s.pending), errors.Join(errs...))}
	}
	return &ackResult{ResultType: resultTypeComplete}, nil
}

// load fetches the current state of the ffmate task or batch, failures are returned as json-rpc errors
func (t *tasks) load(ctx context.Context, taskID string) (*snapshot, error) {
	if uuid, ok := strings.CutPrefix(taskID, batchTaskPrefix); ok {
		return t.loadBatch(ctx, uuid)
	}

	res, err := t.client.Do(ctx, t.getTask, map[string]any{"uuid": taskID}, incomingHeader(ctx))
	if err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	}
	if !res.OK() {
		return nil, responseError(res)
	}
	var task ffmateTask
	if err := json.Unmarshal(res.Body, &task); err != nil || task.UUID == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "unexpected response of ffmate"}
	}
	return newTaskSnapshot(&task, res.Body), nil
}

// loadBatch fetches all pages of the batch
func (t *tasks) loadBatch(ctx context.Context, uuid string) (*snapshot, error) {
	if uuid == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "missing batch uuid"}
	}

	raw := []json.RawMessage{}
	for page := 0; ; page++ {
		res, err := t.client.Do(ctx, t.getBatch, map[string]any{"uuid": uuid, "page": page, "perPage": batchPageSize}, incomingHeader(ctx))
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		if !res.OK() {
			return nil, responseError(res)
		}
		var batch struct {
			Tasks []json.RawMessage `json:"tasks"`
		}
		if err := json.Unmarshal(res.Body, &batch); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "unexpected response of ffmate"}
		}
		raw = append(raw, batch.Tasks...)

		if len(batch.Tasks) < batchPageSize {
			break
		}
		if total, err := strconv.Atoi(res.Header.Get("X-Total")); err == nil && len(raw) >= total {
			break
		}
	}

	// ffmate answers unknown batches with an empty list of tasks
	if len(raw) == 0 {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "batch for given uuid not found"}
	}

	tasks := make([]ffmateTask, len(raw))
	for i := range raw {
		if err := json.Unmarshal(raw[i], &tasks[i]); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "unexpected response of ffmate"}
		}
	}
	// the result is the complete batch, as getBatch would return it without pagination
	body, err := json.Marshal(map[string]any{"uuid": uuid, "tasks": raw})
	if err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	}
	if len(body) > maxBatchResultSize {
		if body, err = summarizeBatch(uuid, tasks); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
	}
	return newBatchSnapshot(uuid, tasks, body), nil
}

// summarizeBatch is the result of a batch too large to return completely: the status counts and,
// per task, its uuid, name, status and (shortened) error
func summarizeBatch(uuid string, tasks []ffmateTask) ([]byte, error) {
	type taskSummary struct {
		UUID   string `json:"uuid"`
		Name   string `json:"name,omitempty"`
		Status string `json:"status"`
		Error  string `json:"error,omitempty"`
	}
	counts := map[string]int{}
	summaries := make([]taskSummary, len(tasks))
	for i, t := range tasks {
		counts[t.Status]++
		msg := t.Error
		if len(msg) > maxSummaryErrorLength {
			msg = msg[:maxSummaryErrorLength] + "..."
		}
		summaries[i] = taskSummary{UUID: t.UUID, Name: t.Name, Status: t.Status, Error: msg}
	}
	return json.Marshal(map[string]any{
		"uuid":   uuid,
		"note":   "the batch is too large to return completely; use getTask with a task uuid for all details",
		"total":  len(tasks),
		"status": counts,
		"tasks":  summaries,
	})
}

// responseError maps an ffmate error response onto a json-rpc error: ffmate answers unknown tasks with 400
func responseError(res *Response) error {
	switch res.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: res.Error()}
	case http.StatusUnauthorized:
		return &jsonrpc.Error{Code: codeUnauthorized, Message: "unauthorized: the ffmate instance rejected the credentials (401): " + res.Error()}
	case http.StatusForbidden:
		return &jsonrpc.Error{Code: codeForbidden, Message: "forbidden: the credentials are not allowed to do this on the ffmate instance (403): " + res.Error()}
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: res.Error()}
}

func checkTaskRequest(ctx context.Context, ss *mcp.ServerSession, p *taskParams) error {
	if !supportsTasks(clientCapabilities(ss, p.Meta)) {
		required := &mcp.ClientCapabilities{}
		required.AddExtension(tasksExtension, nil)
		data, _ := json.Marshal(mcp.MissingRequiredClientCapabilityData{RequiredCapabilities: required})
		return &jsonrpc.Error{Code: mcp.CodeMissingRequiredClientCapabilities, Message: "Missing required client capability", Data: data}
	}
	if p.TaskID == "" {
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "missing taskId"}
	}
	// over http the Mcp-Name header must name the task of the request
	if name := incomingHeader(ctx).Get("Mcp-Name"); name != "" && name != p.TaskID {
		return &jsonrpc.Error{Code: mcp.CodeHeaderMismatch, Message: fmt.Sprintf("Mcp-Name header %q does not match taskId %q", name, p.TaskID)}
	}
	return nil
}

// clientCapabilities returns the capabilities sent with the request (protocol 2026-07-28)
// or declared on initialize (earlier protocol versions)
func clientCapabilities(ss *mcp.ServerSession, meta mcp.Meta) *mcp.ClientCapabilities {
	if raw, ok := meta[mcp.MetaKeyClientCapabilities]; ok {
		b, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		var caps mcp.ClientCapabilities
		if err := json.Unmarshal(b, &caps); err != nil {
			return nil
		}
		return &caps
	}
	if ss != nil {
		if params := ss.InitializeParams(); params != nil {
			return params.Capabilities
		}
	}
	return nil
}

func supportsTasks(caps *mcp.ClientCapabilities) bool {
	if caps == nil {
		return false
	}
	_, ok := caps.Extensions[tasksExtension]
	return ok
}

func incomingHeader(ctx context.Context) http.Header {
	if extra, ok := ctx.Value(requestExtraKey{}).(*mcp.RequestExtra); ok && extra != nil {
		return extra.Header
	}
	return nil
}
