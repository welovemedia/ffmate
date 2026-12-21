package task

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/exception"
	"github.com/welovemedia/ffmate/v2/internal/middleware"
	"github.com/welovemedia/ffmate/v2/internal/service"
	taskSvc "github.com/welovemedia/ffmate/v2/internal/service/task"
	"github.com/welovemedia/ffmate/v2/internal/validate"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/util/typeutil"
)

type Service interface {
	List(page int, perPage int, status dto.TaskStatus) (*[]model.Task, int64, error)
	GetBatch(uuid string, page int, perPage int) (*dto.Batch, int64, error)
	Add(task *dto.NewTask, source dto.TaskSource, batch string) (*model.Task, error)
	AddBatch(btach *dto.NewBatch) (*dto.Batch, error)
	Delete(uuid string) error
	Get(uuid string) (*model.Task, error)
	Cancel(uuid string) (*model.Task, error)
	Restart(uuid string) (*model.Task, error)
}

type Controller struct {
	goyave.Component
	taskService Service
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	c.taskService = server.Service(service.Task).(Service)
	debug.Controller.Debug("registered task controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	router.Delete("/tasks/{uuid}", c.delete).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Post("/tasks", c.add).ValidateBody(NewTaskRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Get("/tasks", c.list).ValidateQuery(validate.PaginationRequestWithTaskFilter).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	router.Get("/tasks/{uuid}", c.get).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	router.Patch("/tasks/{uuid}/cancel", c.cancel).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Patch("/tasks/{uuid}/restart", c.restart).SetMeta(middleware.MetaAccess, middleware.AccessWrite)

	router.Post("/batches", c.addBatch).ValidateBody(NewBatchRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Get("/batches/{uuid}", c.getBatch).ValidateQuery(validate.PaginationRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
}

// @Summary Delete a task
// @Description Delete a task by its uuid
// @Tags tasks
// @Param uuid path string true "the tasks uuid"
// @Produce json
// @Success 204
// @Failure 412 {object} exception.HTTPError "task is being processed, cancel it first"
// @ID deleteTask
// @x-mcp-access "write"
// @Router /tasks/{uuid} [delete]
func (c *Controller) delete(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]
	err := c.taskService.Delete(uuid)

	if errors.Is(err, taskSvc.ErrTaskActive) {
		response.JSON(http.StatusPreconditionFailed, exception.HTTPPreconditionFailed(err, "https://docs.ffmate.io/docs/tasks#deleting-a-task"))
		return
	}
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#deleting-a-task"))
		return
	}

	response.Status(204)
}

// @Summary List all tasks
// @Description List all existing tasks
// @Tags tasks
// @Param page query int false "Zero-based page index" minimum(0) default(0)
// @Param perPage query int false "Maximum number of results per page" minimum(1) maximum(100) default(100)
// @Produce json
// @Success 200 {object} []dto.Task
// @Param status query string false "filter tasks by status" default(ALL) Enums(ALL, QUEUED, RUNNING, PRE_PROCESSING, POST_PROCESSING, DONE_SUCCESSFUL, DONE_ERROR, DONE_CANCELED)
// @ID listTasks
// @x-mcp-access "read"
// @Router /tasks [get]
func (c *Controller) list(response *goyave.Response, request *goyave.Request) {
	paginationWithFilter := typeutil.MustConvert[*dto.PaginationWithFilter](request.Query)

	tasks, total, err := c.taskService.List(paginationWithFilter.Page.Default(0), paginationWithFilter.PerPage.Default(100), paginationWithFilter.Status.Default(dto.All))
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#monitoring-a-task"))
		return
	}

	response.Header().Set("X-Total", fmt.Sprintf("%d", total))

	// Transform each preset to its DTO
	var taskDTOs = []dto.Task{}
	for _, task := range *tasks {
		taskDTOs = append(taskDTOs, *task.ToDTO())
	}

	response.JSON(200, taskDTOs)
}

// @Summary Get a batch
// @Description	Get a batch by uuid
// @Tags tasks
// @Param uuid path string true "the batch uuid"
// @Produce json
// @Success 200 {object} dto.Batch
// @Param page query int false "Zero-based page index" minimum(0) default(0)
// @Param perPage query int false "Maximum number of results per page" minimum(1) maximum(100) default(100)
// @ID getBatch
// @x-mcp-access "read"
// @Router /batches/{uuid} [get]
func (c *Controller) getBatch(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.Pagination](request.Query)
	uuid := request.RouteParams["uuid"]

	batch, total, err := c.taskService.GetBatch(uuid, query.Page.Default(0), query.PerPage.Default(100))
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#monitoring-all-tasks"))
		return
	}

	response.Header().Set("X-Total", fmt.Sprintf("%d", total))

	response.JSON(200, batch)
}

// @Summary Add a new task
// @Description	Add a new task to the queue
// @Tags tasks
// @Accept json
// @Param request body dto.NewTask true "new task"
// @Produce json
// @Success 200 {object} dto.Task
// @ID createTask
// @x-mcp-task "task"
// @x-mcp-access "write"
// @x-mcp-open-world true
// @Router /tasks [post]
func (c *Controller) add(response *goyave.Response, request *goyave.Request) {
	newTask := typeutil.MustConvert[*dto.NewTask](request.Data)

	preset, err := c.taskService.Add(newTask, dto.API, "")
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#creating-a-task"))
		return
	}

	response.JSON(200, preset.ToDTO())
}

// @Summary Add a batch of tasks
// @Description	Add a batch of new tasks to the queue
// @Tags tasks
// @Accept json
// @Param request body dto.NewBatch true "new batch"
// @Produce json
// @Success 200 {object} dto.Batch
// @ID createBatch
// @x-mcp-task "batch"
// @x-mcp-access "write"
// @x-mcp-open-world true
// @Router /batches [post]
func (c *Controller) addBatch(response *goyave.Response, request *goyave.Request) {
	newBatch := typeutil.MustConvert[*dto.NewBatch](request.Data)

	batch, err := c.taskService.AddBatch(newBatch)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#submitting-multiple-tasks-as-a-batch"))
		return
	}

	response.JSON(200, batch)
}

// @Summary Get single task
// @Description	Get a single task by its uuid
// @Tags tasks
// @Param uuid path string true "the tasks uuid"
// @Produce json
// @Success 200 {object} dto.Task
// @ID getTask
// @x-mcp-access "read"
// @Router /tasks/{uuid} [get]
func (c *Controller) get(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]

	task, err := c.taskService.Get(uuid)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#monitoring-a-task"))
		return
	}

	response.JSON(200, task.ToDTO())
}

// @Summary Cancel a task
// @Description Cancel a task by its uuid
// @Tags tasks
// @Param uuid path string true "the tasks uuid"
// @Produce json
// @Success 200 {object} dto.Task
// @ID cancelTask
// @x-mcp-access "write"
// @x-mcp-destructive false
// @x-mcp-idempotent true
// @Router /tasks/{uuid}/cancel [patch]
func (c *Controller) cancel(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]

	task, err := c.taskService.Cancel(uuid)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#canceling-a-task"))
		return
	}

	response.JSON(200, task.ToDTO())
}

// @Summary Restart a task
// @Description Restart a task by its uuid
// @Tags tasks
// @Param uuid path string true "the tasks uuid"
// @Produce json
// @Success 200 {object} dto.Task
// @Failure 412 {object} exception.HTTPError "task is being processed, cancel it first"
// @ID restartTask
// @x-mcp-task "task"
// @x-mcp-access "write"
// @x-mcp-open-world true
// @Router /tasks/{uuid}/restart [patch]
func (c *Controller) restart(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]

	task, err := c.taskService.Restart(uuid)
	if errors.Is(err, taskSvc.ErrTaskActiveRestart) {
		response.JSON(http.StatusPreconditionFailed, exception.HTTPPreconditionFailed(err, "https://docs.ffmate.io/docs/tasks#restarting-a-task"))
		return
	}
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/tasks#restarting-a-task"))
		return
	}

	response.JSON(200, task.ToDTO())
}
