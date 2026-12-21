package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"github.com/welovemedia/ffmate/v2/internal/service/client"
	"github.com/welovemedia/ffmate/v2/testsuite"

	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
	"goyave.dev/goyave/v5/util/testutil"
)

var newTask = &dto.NewTask{
	Name:       "Test task",
	Command:    "-y",
	Priority:   100,
	Labels:     []string{"test-label-1", "test-label-2", "test-label-3"},
	Retries:    5,
	OutputFile: "/dev/null",
	PreProcessing: &dto.NewPrePostProcessing{
		SidecarPath:   "/dev/null",
		ScriptPath:    "/dev/null",
		ImportSidecar: true,
	},
	PostProcessing: &dto.NewPostProcessing{
		SidecarPath: "/dev/null",
		ScriptPath:  "/dev/null",
	},
	Webhooks: &dto.TaskDirectWebhooks{
		dto.NewTaskWebhook{
			Event: dto.TaskWebhookCreated,
			URL:   "https://example.com",
		},
	},
	Metadata: &dto.MetadataMap{
		"foo": "bar",
	},
}

func createTask(t *testing.T, server *testutil.TestServer) *http.Response {
	body, _ := json.Marshal(newTask)
	request := testsuite.NewRequest(http.MethodPost, "/api/v1/tasks", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := server.TestRequest(request)
	assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/tasks")
	return response
}

func TestTaskCreate(t *testing.T) {
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	task, _ := testsuite.ParseJSONBody[dto.Task](response.Body)

	assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/tasks")
	assert.Equal(t, "Test task", task.Name, "POST /api/v1/tasks")
	assert.Contains(t, task.Labels, "test-label-1", "POST /api/v1/tasks")
	assert.Contains(t, task.Labels, "test-label-2", "POST /api/v1/tasks")
	assert.Contains(t, task.Labels, "test-label-3", "POST /api/v1/tasks")
	assert.NotContains(t, task.Labels, "test-label-0", "POST /api/v1/tasks")
	assert.Equal(t, dto.Queued, task.Status, "POST /api/v1/tasks")
	assert.Equal(t, "Test task", task.Name, "POST /api/v1/tasks")
	assert.Equal(t, dto.Queued, task.Status, "POST /api/v1/tasks")
	assert.NotNil(t, task.Metadata, "POST /api/v1/tasks")
	assert.NotEmpty(t, task.UUID, "POST /api/v1/tasks")
	assert.InDelta(t, 5, task.Retries, 0, "POST /api/v1/tasks")
	assert.InDelta(t, 0, task.Retried, 0, "POST /api/v1/tasks")
	assert.Len(t, *task.Webhooks, 1, "POST /api/v1/task")
	assert.NotNil(t, task.PreProcessing, "POST /api/v1/tasks")
	assert.NotNil(t, task.PostProcessing, "POST /api/v1/tasks")
	assert.True(t, task.PreProcessing.ImportSidecar, "POST /api/v1/tasks")
	assert.Equal(t, "/dev/null", task.PreProcessing.SidecarPath.Raw, "POST /api/v1/tasks")
	assert.Equal(t, "/dev/null", task.PreProcessing.ScriptPath.Raw, "POST /api/v1/tasks")
	assert.Equal(t, "/dev/null", task.PostProcessing.SidecarPath.Raw, "POST /api/v1/tasks")
	assert.Equal(t, "/dev/null", task.PostProcessing.ScriptPath.Raw, "POST /api/v1/tasks")
}

func TestTaskList(t *testing.T) {
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck

	request := testsuite.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck

	tasks, _ := testsuite.ParseJSONBody[[]dto.Task](response.Body)

	assert.Equal(t, http.StatusOK, response.StatusCode, "GET /api/v1/tasks")
	assert.Len(t, tasks, 1, "GET /api/v1/tasks")
	assert.Equal(t, "1", response.Header.Get("X-Total"), "GET /api/v1/tasks")
}

func TestTaskListStatusFilter(t *testing.T) {
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck

	request := testsuite.NewRequest(http.MethodGet, "/api/v1/tasks?status=QUEUED", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck

	tasks, _ := testsuite.ParseJSONBody[[]dto.Task](response.Body)

	assert.Equal(t, http.StatusOK, response.StatusCode, "GET /api/v1/tasks?status=QUEUED")
	assert.Len(t, tasks, 1, "GET /api/v1/tasks?status=QUEUED")

	request = testsuite.NewRequest(http.MethodGet, "/api/v1/tasks?status=QUEUED&status=RUNNING", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck

	assert.Equal(t, http.StatusUnprocessableEntity, response.StatusCode, "GET /api/v1/tasks?status=QUEUED&status=RUNNING")

	request = testsuite.NewRequest(http.MethodGet, "/api/v1/tasks?status=INVALID", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck

	assert.Equal(t, http.StatusUnprocessableEntity, response.StatusCode, "GET /api/v1/tasks?status=INVALID")
}

func TestTaskDelete(t *testing.T) {
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	task, _ := testsuite.ParseJSONBody[dto.Task](response.Body)

	request := testsuite.NewRequest(http.MethodDelete, "/api/v1/tasks/"+task.UUID, nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, 204, response.StatusCode, "DELETE /api/v1/tasks")

	request = testsuite.NewRequest(http.MethodDelete, "/api/v1/tasks/"+task.UUID, nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, 400, response.StatusCode, "DELETE /api/v1/tasks")
}

func TestTaskDeleteActiveRequiresCancel(t *testing.T) {
	server := testsuite.InitServer(t)

	for _, status := range []dto.TaskStatus{dto.PreProcessing, dto.Running, dto.PostProcessing} {
		response := createTask(t, server)
		task, _ := testsuite.ParseJSONBody[dto.Task](response.Body)
		_ = response.Body.Close()

		// simulate a task that is being processed
		assert.NoError(t, server.DB().Table("tasks").Where("uuid = ?", task.UUID).Update("status", status).Error)

		request := testsuite.NewRequest(http.MethodDelete, "/api/v1/tasks/"+task.UUID, nil)
		response = server.TestRequest(request)
		body, _ := testsuite.ParseBody(response.Body)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusPreconditionFailed, response.StatusCode, "DELETE %s task", status)
		assert.Contains(t, string(body), "cancel it before deleting", "DELETE %s task", status)

		request = testsuite.NewRequest(http.MethodGet, "/api/v1/tasks/"+task.UUID, nil)
		response = server.TestRequest(request)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusOK, response.StatusCode, "%s task must still exist", status)

		// cancel first, then delete works
		request = testsuite.NewRequest(http.MethodPatch, "/api/v1/tasks/"+task.UUID+"/cancel", nil)
		response = server.TestRequest(request)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusOK, response.StatusCode, "cancel %s task", status)

		request = testsuite.NewRequest(http.MethodDelete, "/api/v1/tasks/"+task.UUID, nil)
		response = server.TestRequest(request)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusNoContent, response.StatusCode, "DELETE canceled task")
	}
}

func TestTaskGet(t *testing.T) {
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	task, _ := testsuite.ParseJSONBody[dto.Task](response.Body)

	request := testsuite.NewRequest(http.MethodGet, "/api/v1/tasks/"+task.UUID, nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	task, _ = testsuite.ParseJSONBody[dto.Task](response.Body)
	assert.Equal(t, 200, response.StatusCode, "GET /api/v1/tasks/{uuid}")
	assert.Equal(t, "Test task", task.Name, "GET /api/v1/tasks/{uuid}")
}

func TestTaskUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	task, _ := testsuite.ParseJSONBody[dto.Task](response.Body)
	assert.Equal(t, "test-client", task.Client.Identifier, "GET /api/v1/tasks/{uuid}")

	// change client identifier
	svc, _ := server.Service(service.Client).(*client.Service)
	cfg.Set("ffmate.identifier", "test-client-changed")

	svc.UpdateClientInfo(false)

	request := testsuite.NewRequest(http.MethodPatch, "/api/v1/tasks/"+task.UUID+"/cancel", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	task, _ = testsuite.ParseJSONBody[dto.Task](response.Body)
	assert.Equal(t, 200, response.StatusCode, "GET /api/v1/tasks/{uuid}")
	assert.Equal(t, dto.DoneCanceled, task.Status, "GET /api/v1/tasks/{uuid}")
	assert.Equal(t, "test-client-changed", task.Client.Identifier, "GET /api/v1/tasks/{uuid}")

	request = testsuite.NewRequest(http.MethodPatch, "/api/v1/tasks/"+task.UUID+"/restart", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	task, _ = testsuite.ParseJSONBody[dto.Task](response.Body)
	assert.Equal(t, 200, response.StatusCode, "GET /api/v1/tasks/{uuid}")
	assert.Equal(t, dto.Queued, task.Status, "GET /api/v1/tasks/{uuid}")
	assert.Equal(t, "test-client-changed", task.Client.Identifier, "GET /api/v1/tasks/{uuid}")
}

func TestTaskCreateBatch(t *testing.T) {
	server := testsuite.InitServer(t)

	// create batch
	batch := dto.NewBatch{
		Tasks: []*dto.NewTask{
			{
				Name:    "Test task 1",
				Command: "",
			},
		},
	}
	b, _ := json.Marshal(batch)
	request := testsuite.NewRequest(http.MethodPost, "/api/v1/batches", bytes.NewReader(b))
	request.Header.Set("Content-Type", "application/json")
	response := server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	body, _ := testsuite.ParseJSONBody[dto.Batch](response.Body)
	assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/batches")
	assert.NotEmpty(t, body.UUID, "POST /api/v1/batches")

	// list tasks for batch
	request = testsuite.NewRequest(http.MethodGet, "/api/v1/batches/"+body.UUID, nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	body2, _ := testsuite.ParseJSONBody[dto.Batch](response.Body)
	assert.Equal(t, http.StatusOK, response.StatusCode, "Get /api/v1/batches/{uuid}")
	assert.Len(t, body2.Tasks, 1, "GET /api/v1/batches/{uuid}")
	assert.Equal(t, body2.Tasks[0].Batch, body.UUID, "GET /api/v1/batches/{uuid}")
	assert.Equal(t, body2.UUID, body.UUID, "GET /api/v1/batches/{uuid}")
}

func TestTaskCreateBatchWithDifferentPresets(t *testing.T) {
	server := testsuite.InitServer(t)

	createNamedPreset := func(name, command, outputFile string) string {
		body, _ := json.Marshal(&dto.NewPreset{Name: name, Command: command, OutputFile: outputFile})
		request := testsuite.NewRequest(http.MethodPost, "/api/v1/presets", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := server.TestRequest(request)
		defer response.Body.Close() // nolint:errcheck
		preset, _ := testsuite.ParseJSONBody[dto.Preset](response.Body)
		assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/presets")
		return preset.UUID
	}
	a := createNamedPreset("A", "-y -vf scale=320:240", "a.mp4")
	b := createNamedPreset("B", "-y -vf scale=160:120", "b.mp4")

	batch := dto.NewBatch{
		Tasks: []*dto.NewTask{
			{Preset: a, InputFile: "t1.mp4"},
			{Preset: b, InputFile: "t2.mp4"},
			{Preset: a, InputFile: "t3.mp4"},
			{Preset: b, InputFile: "t4.mp4"},
		},
	}
	body, _ := json.Marshal(batch)
	request := testsuite.NewRequest(http.MethodPost, "/api/v1/batches", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	created, _ := testsuite.ParseJSONBody[dto.Batch](response.Body)
	assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/batches")
	assert.Len(t, created.Tasks, 4, "POST /api/v1/batches")

	expected := []struct{ command, outputFile string }{
		{"-y -vf scale=320:240", "a.mp4"},
		{"-y -vf scale=160:120", "b.mp4"},
		{"-y -vf scale=320:240", "a.mp4"},
		{"-y -vf scale=160:120", "b.mp4"},
	}
	for i, task := range created.Tasks {
		assert.Equal(t, expected[i].command, task.Command.Raw, "task %d command", i)
		assert.Equal(t, expected[i].outputFile, task.OutputFile.Raw, "task %d outputFile", i)
	}
}

func TestTaskNextFromQueue(t *testing.T) {
	// tasks by label
	server := testsuite.InitServer(t)

	response := createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck

	taskRepo := (&repository.Task{DB: server.DB()}).Setup()
	tasks, err := taskRepo.NextQueued(3, cfg.GetStringSlice("ffmate.labels"))
	assert.NotNil(t, tasks, "Find next tasks by labels")
	assert.NoError(t, err, "Find next tasks by labels")
	assert.Len(t, *tasks, 3, "Find next tasks by labels")

	// no matching tasks
	cfg.Set("ffmate.labels", []string{"no-labels"})
	server = testsuite.InitServer(t)

	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck

	taskRepo = (&repository.Task{DB: server.DB()}).Setup()
	tasks, _ = taskRepo.NextQueued(3, cfg.GetStringSlice("ffmate.labels"))
	assert.Nil(t, tasks, "Find next tasks by labels")

	// 1/3 matching tasks
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck
	response = createTask(t, server)
	defer response.Body.Close() // nolint:errcheck

	b := *newTask
	b.Labels = append(b.Labels, "no-labels")
	body, _ := json.Marshal(b)
	request := testsuite.NewRequest(http.MethodPost, "/api/v1/tasks", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, http.StatusOK, response.StatusCode, "POST /api/v1/tasks")

	taskRepo = (&repository.Task{DB: server.DB()}).Setup()
	tasks, err = taskRepo.NextQueued(3, cfg.GetStringSlice("ffmate.labels"))
	assert.NotNil(t, tasks, "Find next tasks by labels")
	assert.NoError(t, err, "Find next tasks by labels")
	assert.Len(t, *tasks, 1, "Find next tasks by labels")
}
