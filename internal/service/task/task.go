package task

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"github.com/welovemedia/ffmate/v2/internal/service/ffmpeg"
	"github.com/welovemedia/ffmate/v2/internal/service/preset"
	"github.com/welovemedia/ffmate/v2/internal/service/webhook"
	"github.com/welovemedia/ffmate/v2/internal/service/websocket"
)

type Repository interface {
	List(page int, perPage int, status dto.TaskStatus) (*[]model.Task, int64, error)
	ListByBatch(uuid string, page int, perPage int) (*[]model.Task, int64, error)
	Add(task *model.Task) (*model.Task, error)
	Update(task *model.Task) (*model.Task, error)
	UpdateFields(uuid string, fields map[string]any, unlessStatus ...dto.TaskStatus) (*model.Task, error)
	UpdateFieldsUnlessFinal(uuid string, fields map[string]any) (*model.Task, error)
	UpdateUnlessCanceled(task *model.Task) (*model.Task, error)
	First(uuid string) (*model.Task, error)
	Delete(task *model.Task) error
	DeleteInactive(task *model.Task) (bool, error)
	Count() (int64, error)
	CountUnfinishedByBatch(uuid string) (int64, error)
	BatchTimes(uuid string) (createdAt int64, finishedAt int64, err error)
	NextQueued(amount int, labels dto.Labels) (*[]model.Task, error)
	FailRunningTasksForStartingClient(identifier string) ([]model.Task, error)
	FailRunningTasksForOfflineClients() ([]model.Task, error)
}

type Service struct {
	repository       Repository
	presetService    *preset.Service
	webhookService   *webhook.Service
	websocketService *websocket.Service
	ffmpegService    *ffmpeg.Service

	// onFFmpegFound is called once ffmpeg has been found by the background lookup
	onFFmpegFound atomic.Pointer[func()]
}

func NewService(repository Repository, presetService *preset.Service, webhookService *webhook.Service, websocketService *websocket.Service, ffmpegService *ffmpeg.Service, startCleanupProcessor bool) *Service {
	s := &Service{
		repository:       repository,
		presetService:    presetService,
		webhookService:   webhookService,
		websocketService: websocketService,
		ffmpegService:    ffmpegService,
	}

	if startCleanupProcessor {
		go s.cleanupProcessor()
	}

	return s.startQueue()
}

// cleanupProcessor fails running jobs of offline (crashed) clients
func (s *Service) cleanupProcessor() {
	// fail active tasks that belong to current identifier on startup (crashed client)
	start := time.Now()
	tasks, err := s.repository.FailRunningTasksForStartingClient(cfg.GetString("ffmate.identifier"))
	metrics.ObserveQuery(metrics.QueryCleanup, start)
	if err != nil {
		debug.Task.Error("failed to clean up running tasks on startup: %v", err)
	}
	debug.Task.Debug("cleaned up %d running tasks on startup", len(tasks))

	// sleep before notifying to enable websocket connections to re-connect first
	time.Sleep(3 * time.Second)
	s.notifyCleanedUp(tasks)

	// fail active tasks of clients every 5s that havn't been seen for >= 60s in cluster mode
	if cfg.GetBool("ffmate.isCluster") {
		for {
			time.Sleep(5 * time.Second)
			start := time.Now()
			tasks, err := s.repository.FailRunningTasksForOfflineClients()
			metrics.ObserveQuery(metrics.QueryCleanup, start)
			if err != nil {
				debug.Task.Error("failed to clean up running tasks of offline clients: %v", err)
			}
			if len(tasks) > 0 {
				s.notifyCleanedUp(tasks)
				debug.Task.Debug("cleaned up %d running tasks of offline clients", len(tasks))
			}
		}
	}
}

// notifyCleanedUp runs failed tasks of crashed/offline clients through the regular update notification
// (webhooks, websocket, batch.finished and retries)
func (s *Service) notifyCleanedUp(tasks []model.Task) {
	for i := range tasks {
		metrics.TasksUpdated.Inc()
		// a task that is retried has not reached a final state (the retry is counted by tasks_retried_total)
		if !s.mustRetryTask(&tasks[i]) {
			metrics.TasksFinished.WithLabelValues(metrics.ResultError, metrics.Source(string(tasks[i].Source))).Inc()
			metrics.TasksFailed.WithLabelValues(metrics.StageInterrupted).Inc()
			observeTaskDuration(&tasks[i], metrics.ResultError)
		}
		s.notifyUpdated(&tasks[i])
	}
}

func (s *Service) Get(uuid string) (*model.Task, error) {
	w, err := s.repository.First(uuid)
	if err != nil {
		return nil, err
	}

	if w == nil {
		return nil, errors.New("task for given uuid not found")
	}

	return w, nil
}

func (s *Service) Update(task *model.Task) (*model.Task, error) {
	task.ClientIdentifier = cfg.GetString("ffmate.identifier")
	task, err := s.repository.Update(task)
	if err != nil {
		return nil, err
	}

	s.notifyUpdated(task)
	return task, nil
}

// notifyUpdated fires webhooks / websocket events for an updated task
func (s *Service) notifyUpdated(task *model.Task) {
	s.webhookService.Fire(dto.TaskUpdated, task.ToDTO())
	s.webhookService.FireDirect(task.Webhooks, dto.TaskUpdated, task.ToDTO())
	s.websocketService.Broadcast(websocket.TaskUpdated, task.ToDTO())

	if task.Batch != "" {
		switch task.Status {
		case dto.DoneSuccessful, dto.DoneError, dto.DoneCanceled:
			// a failed task that is retried has not reached its final state yet
			if s.mustRetryTask(task) {
				break
			}
			c, _ := s.repository.CountUnfinishedByBatch(task.Batch)
			if c == 0 && finishedBatches.claim(task.Batch) {
				metrics.BatchesFinished.Inc()
				s.observeBatchDuration(task.Batch)
				s.webhookService.Fire(dto.BatchFinished, task.ToDTO())
			}
		}
	}

	// retry task until task.Retried == task.Retries after 3s delay
	if s.mustRetryTask(task) {
		uuid := task.UUID
		go func() {
			time.Sleep(3 * time.Second)
			t, err := s.repository.First(uuid)
			if err != nil {
				debug.Task.Warn("failed to retry task (uuid: %s): %v", uuid, err)
				return
			}
			if t == nil {
				debug.Task.Warn("failed to retry task - task no more found (uuid: %s)", uuid)
				return
			}
			if s.mustRetryTask(t) {
				t.Retried++
				t.Status = dto.Queued
				_, err := s.Update(t)
				if err != nil {
					debug.Task.Error("failed to retry task (uuid: %s)", t.UUID)
					return
				}
				metrics.TasksUpdated.Inc()
				metrics.TasksRetried.Inc()
				debug.Task.Debug("retried task %d/%d (uuid: %s): %v", t.Retried, t.Retries, uuid, err)
			}
		}()
	}
}

// observeBatchDuration records the time from the creation of a batch until its last task finished
func (s *Service) observeBatchDuration(batch string) {
	createdAt, finishedAt, err := s.repository.BatchTimes(batch)
	if err != nil {
		debug.Task.Error("failed to read batch times (batch: %s): %v", batch, err)
		return
	}
	if createdAt > 0 && finishedAt >= createdAt {
		metrics.BatchDuration.Observe(float64(finishedAt-createdAt) / 1000)
	}
}

// batchClaims remembers recently finished batches, so two tasks of a batch finishing at the same time
// announce (and count) the batch only once on this instance
type batchClaims struct {
	mu      sync.Mutex
	claimed map[string]time.Time
}

var finishedBatches = &batchClaims{claimed: map[string]time.Time{}}

// batchClaimTTL is how long a finished batch is remembered; a batch restarted later can finish again
const batchClaimTTL = 10 * time.Second

func (b *batchClaims) claim(batch string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for k, at := range b.claimed {
		if now.Sub(at) > batchClaimTTL {
			delete(b.claimed, k)
		}
	}
	if _, ok := b.claimed[batch]; ok {
		return false
	}
	b.claimed[batch] = now
	return true
}

func (s *Service) mustRetryTask(task *model.Task) bool {
	return task.Status == dto.DoneError && task.Retries > 0 && task.Retried < task.Retries
}

// Cancel cancels a task that has not reached a final state yet (also a failed task waiting for its retry).
// Finished tasks are left untouched.
// The status check is part of the UPDATE statement, so a concurrent final write (success / failure,
// also from another cluster instance) is never overwritten and each task is counted as finished once.
func (s *Service) Cancel(uuid string) (*model.Task, error) {
	t, err := s.repository.UpdateFieldsUnlessFinal(uuid, map[string]any{
		"status":            dto.DoneCanceled,
		"remaining":         -1,
		"progress":          100,
		"finished_at":       time.Now().UnixMilli(),
		"client_identifier": cfg.GetString("ffmate.identifier"),
	})
	if err != nil {
		return nil, err
	}

	if t == nil {
		// already final (finished in the meantime or canceled before) or deleted: nothing is announced
		current, err := s.repository.First(uuid)
		if err != nil {
			return nil, err
		}
		if current == nil {
			return nil, errors.New("task for given uuid not found")
		}
		return current, nil
	}

	metrics.TasksCanceled.Inc()
	metrics.TasksFinished.WithLabelValues(metrics.ResultCanceled, metrics.Source(string(t.Source))).Inc()
	debug.Log.Info("canceled task (uuid: %s)", uuid)

	s.notifyUpdated(t)

	// stop the execution right away if the task is being processed by this instance
	// (other instances stop it on their next progress update, which no longer overwrites the cancelation)
	if ctxVal, ok := taskQueue.Load(uuid); ok {
		if tc, ok2 := ctxVal.(taskContext); ok2 {
			tc.cancel(errors.New("task has been canceled"))
		}
	}

	return t, nil
}

func (s *Service) Restart(uuid string) (*model.Task, error) {
	w, err := s.repository.First(uuid)
	if err != nil {
		return nil, err
	}

	if w == nil {
		return nil, errors.New("task for given uuid not found")
	}

	// a task that is being processed must be canceled first, otherwise it would run twice
	if isActive(w.Status) {
		return nil, ErrTaskActiveRestart
	}

	// the status check is part of the UPDATE statement, so a task picked up in the meantime is not reset
	t, err := s.repository.UpdateFields(uuid, map[string]any{
		"status":            dto.Queued,
		"progress":          0,
		"started_at":        0,
		"finished_at":       0,
		"retried":           0,
		"error":             "",
		"client_identifier": cfg.GetString("ffmate.identifier"),
	}, activeStatuses...)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, ErrTaskActiveRestart
	}

	metrics.TasksRestarted.Inc()
	debug.Log.Info("restarted task (uuid: %s)", uuid)

	s.notifyUpdated(t)
	return t, nil
}

func (s *Service) List(page int, perPage int, status dto.TaskStatus) (*[]model.Task, int64, error) {
	return s.repository.List(page, perPage, status)
}

func (s *Service) GetBatch(uuid string, page int, perPage int) (*dto.Batch, int64, error) {
	tasks, count, err := s.repository.ListByBatch(uuid, page, perPage)
	if err != nil {
		return nil, count, err
	}

	var taskDTOs = []*dto.Task{}
	for _, task := range *tasks {
		taskDTOs = append(taskDTOs, task.ToDTO())
	}

	return &dto.Batch{
		UUID:  uuid,
		Tasks: taskDTOs,
	}, count, err
}

func (s *Service) Add(newTask *dto.NewTask, source dto.TaskSource, batch string) (*model.Task, error) {
	return s.add(newTask, source, batch, nil)
}

// add creates a task. presets caches presets by uuid for the duration of a
// single batch creation; it may be nil.
func (s *Service) add(newTask *dto.NewTask, source dto.TaskSource, batch string, presets map[string]*model.Preset) (*model.Task, error) { // nolint:gocyclo
	webhooks := newTask.Webhooks.ToDirectWebhooks()
	if newTask.Preset != "" {
		preset := presets[newTask.Preset]
		if preset == nil {
			var err error
			preset, err = s.presetService.Get(newTask.Preset)
			if err != nil {
				return nil, err
			}
			if presets != nil {
				presets[newTask.Preset] = preset
			}
		}

		newTask.Command = preset.Command
		if newTask.OutputFile == "" {
			newTask.OutputFile = preset.OutputFile
		}
		if newTask.Priority == 0 {
			newTask.Priority = preset.Priority
		}
		if preset.PreProcessing != nil && newTask.PreProcessing == nil {
			newTask.PreProcessing = &dto.NewPrePostProcessing{ScriptPath: preset.PreProcessing.ScriptPath, SidecarPath: preset.PreProcessing.SidecarPath, ImportSidecar: preset.PreProcessing.ImportSidecar}
		}
		if preset.PostProcessing != nil && newTask.PostProcessing == nil {
			newTask.PostProcessing = &dto.NewPostProcessing{ScriptPath: preset.PostProcessing.ScriptPath, SidecarPath: preset.PostProcessing.SidecarPath}
		}
		if preset.Retries > 0 && newTask.Retries == 0 {
			newTask.Retries = preset.Retries
		}

		// apply labels from preset if no direct labels are set
		if len(newTask.Labels) == 0 && len(preset.Labels) > 0 {
			var labels = make(dto.Labels, len(preset.Labels))
			for i, label := range preset.Labels {
				labels[i] = label.Value
			}
			newTask.Labels = labels
		}

		// the preset's webhooks come first; a new slice keeps the (cached) preset untouched
		if preset.Webhooks != nil {
			merged := append(dto.DirectWebhooks{}, *preset.Webhooks...)
			if webhooks != nil {
				merged = append(merged, *webhooks...)
			}
			webhooks = &merged
		}
	}

	// filter webhooks so only "task.*" events remain
	if webhooks != nil {
		filtered := make(dto.DirectWebhooks, 0, len(*webhooks))
		for _, wh := range *webhooks {
			if strings.HasPrefix(string(wh.Event), "task.") {
				filtered = append(filtered, wh)
			}
		}
		webhooks = &filtered
	}

	var labels = make([]model.Label, len(newTask.Labels))
	for i, label := range newTask.Labels {
		labels[i] = model.Label{Value: label}
	}

	task := &model.Task{
		UUID:             uuid.NewString(),
		Command:          &dto.RawResolved{Raw: newTask.Command},
		InputFile:        &dto.RawResolved{Raw: newTask.InputFile},
		OutputFile:       &dto.RawResolved{Raw: newTask.OutputFile},
		Metadata:         newTask.Metadata,
		Name:             newTask.Name,
		Priority:         newTask.Priority,
		Progress:         0,
		Retries:          newTask.Retries,
		Retried:          0,
		Source:           source,
		Labels:           labels,
		Status:           dto.Queued,
		Batch:            batch,
		Webhooks:         webhooks,
		ClientIdentifier: cfg.GetString("ffmate.identifier"),
	}

	if newTask.PreProcessing != nil {
		task.PreProcessing = &dto.PrePostProcessing{
			ScriptPath: &dto.RawResolved{
				Raw:      newTask.PreProcessing.ScriptPath,
				Resolved: "",
			},
			SidecarPath: &dto.RawResolved{
				Raw:      newTask.PreProcessing.SidecarPath,
				Resolved: "",
			},
			ImportSidecar: newTask.PreProcessing.ImportSidecar,
		}
	}
	if newTask.PostProcessing != nil {
		task.PostProcessing = &dto.PrePostProcessing{
			ScriptPath: &dto.RawResolved{
				Raw:      newTask.PostProcessing.ScriptPath,
				Resolved: "",
			},
			SidecarPath: &dto.RawResolved{
				Raw:      newTask.PostProcessing.SidecarPath,
				Resolved: "",
			},
		}
	}

	w, err := s.repository.Add(task)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("task not found after creation")
	}
	debug.Task.Info("created task (uuid: %s)", w.UUID)

	metrics.TasksCreated.WithLabelValues(metrics.Source(string(w.Source))).Inc()
	s.webhookService.Fire(dto.TaskCreated, w.ToDTO())
	s.webhookService.FireDirect(w.Webhooks, dto.TaskCreated, w.ToDTO())
	s.websocketService.Broadcast(websocket.TaskCreated, w.ToDTO())

	return w, nil
}

func (s *Service) AddBatch(newBatch *dto.NewBatch) (*dto.Batch, error) {
	batchUUID := uuid.NewString()
	tasks := []model.Task{}
	presets := map[string]*model.Preset{}
	for _, task := range newBatch.Tasks {
		t, err := s.add(task, "api", batchUUID, presets)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *t)
	}

	// transform each task to its DTO
	var taskDTOs = []*dto.Task{}
	for _, task := range tasks {
		taskDTOs = append(taskDTOs, task.ToDTO())
	}

	metrics.BatchesCreated.Inc()
	s.webhookService.Fire(dto.BatchCreated, taskDTOs)

	batch := &dto.Batch{
		UUID:  batchUUID,
		Tasks: taskDTOs,
	}

	return batch, nil
}

// ErrTaskActive is returned when deleting a task that is currently being processed
var ErrTaskActive = errors.New("task is currently being processed, cancel it before deleting")

// ErrTaskActiveRestart is returned when restarting a task that is currently being processed
var ErrTaskActiveRestart = errors.New("task is currently being processed, cancel it before restarting")

// activeStatuses are the statuses of tasks that are currently being processed
var activeStatuses = []dto.TaskStatus{dto.PreProcessing, dto.Running, dto.PostProcessing}

// isActive reports whether a task with the given status is currently being processed
func isActive(status dto.TaskStatus) bool {
	return status == dto.PreProcessing || status == dto.Running || status == dto.PostProcessing
}

func (s *Service) Delete(uuid string) error {
	w, err := s.repository.First(uuid)
	if err != nil {
		return err
	}

	if w == nil {
		return errors.New("task for given uuid not found")
	}

	// a task that is being processed must be canceled first
	if isActive(w.Status) {
		return ErrTaskActive
	}

	deleted, err := s.repository.DeleteInactive(w)
	if err != nil {
		debug.Log.Error("failed to delete task (uuid: %s)", uuid)
		return err
	}
	if !deleted {
		// the task has been picked up for processing in the meantime
		return ErrTaskActive
	}

	debug.Log.Info("deleted task (uuid: %s)", uuid)

	metrics.TasksDeleted.Inc()
	s.webhookService.Fire(dto.TaskDeleted, w.ToDTO())
	s.webhookService.FireDirect(w.Webhooks, dto.TaskDeleted, w.ToDTO())
	s.websocketService.Broadcast(websocket.TaskDeleted, w.ToDTO())

	return nil
}

/**
 * Task processing
 */

func (s *Service) startQueue() *Service {
	// lookup ffmpeg (path)
	if !s.checkFFmpeg() {
		go func() {
			for {
				time.Sleep(10 * time.Second)
				if s.checkFFmpeg() {
					if fn := s.onFFmpegFound.Load(); fn != nil {
						(*fn)()
					}
					return
				}
			}
		}()
	}

	go s.processQueue()

	return s
}

// OnFFmpegFound registers a callback that is invoked when ffmpeg is found after it was missing on startup
func (s *Service) OnFFmpegFound(fn func()) {
	s.onFFmpegFound.Store(&fn)
}

func (s *Service) checkFFmpeg() bool {
	if !cfg.Has("ffmate.ffmpeg") || cfg.GetString("ffmate.ffmpeg") == "" {
		cfg.Set("ffmate.ffmpeg", "ffmpeg")
	}
	if path, err := exec.LookPath(cfg.GetString("ffmate.ffmpeg")); err != nil {
		debug.Task.Error("ffmpeg binary not found in PATH. Please install ffmpeg or set the path to the ffmpeg binary with the --ffmpeg flag. Error: %s", err)
	} else {
		cfg.Set("ffmate.ffmpeg", path)
		cfg.Set("ffmate.isFFmpeg", true)
		debug.Log.Info("ffmpeg binary found at '%s'", cfg.GetString("ffmate.ffmpeg"))
		return true
	}
	return false
}

func (s *Service) processQueue() {
	for {
		time.Sleep(1 * time.Second)

		if !cfg.GetBool("ffmate.isFFmpeg") {
			debug.Task.Debug("ffmpeg not configured yet, skipping processing")
			continue
		}

		taskQueueLength := s.taskQueueLength()
		var maxConcurrentTasks = cfg.GetInt("ffmate.maxConcurrentTasks")
		if maxConcurrentTasks == 0 || maxConcurrentTasks <= taskQueueLength {
			debug.Task.Debug("maximum concurrent tasks reached (tasks: %d/%d)", taskQueueLength, maxConcurrentTasks)
			continue
		}

		start := time.Now()
		task, err := s.repository.NextQueued(maxConcurrentTasks-taskQueueLength, cfg.GetStringSlice("ffmate.labels"))
		metrics.ObserveQuery(metrics.QueryQueuePoll, start)
		if err != nil {
			debug.Log.Error("failed to receive queued task from db: %v", err)
			continue
		}
		if task == nil || len(*task) == 0 {
			debug.Task.Debug("no queued tasks found")
			continue
		}

		for _, t := range *task {
			go s.processNewTask(&t)
		}
	}
}

type taskContext struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

// taskQueue holds taskContext for each running task.UUID
var taskQueue = sync.Map{}

func (s *Service) processNewTask(task *model.Task) {
	debug.Task.Info("processing task (uuid: %s)", task.UUID)

	ctx, cancel := context.WithCancelCause(context.Background())
	if _, running := taskQueue.LoadOrStore(task.UUID, taskContext{ctx, cancel}); running {
		// never run the same task twice at once on this instance
		cancel(nil)
		debug.Task.Warn("task is already being processed, skipping (uuid: %s)", task.UUID)
		return
	}
	metrics.TasksRunning.Inc()
	defer func() {
		taskQueue.Delete(task.UUID)
		metrics.TasksRunning.Dec()
	}()

	task.StartedAt = time.Now().UnixMilli()
	observeQueueWait(task)

	s.resolveTaskFiles(task)

	if err := s.runPreProcessing(task); err != nil {
		s.failTask(task, metrics.StagePreProcessing, err)
		return
	}

	s.prepareTaskFiles(task)

	if err := s.createOutputDirectory(task); err != nil {
		s.failTask(task, metrics.StageSetup, err)
		return
	}

	if err := s.executeFFmpeg(task); err != nil {
		return // failure already handled inside executeFFmpeg
	}

	if err := s.runPostProcessing(task); err != nil {
		s.failTask(task, metrics.StagePostProcessing, err)
		return
	}

	s.finalizeTask(task)
}

// observeQueueWait records how long the task waited since it has been (re-)queued.
// UpdatedAt is the time of the last write while the task was queued (creation, retry or restart).
func observeQueueWait(task *model.Task) {
	queuedAt := task.UpdatedAt
	if queuedAt == 0 {
		queuedAt = task.CreatedAt
	}
	if queuedAt > 0 && task.StartedAt >= queuedAt {
		metrics.TaskQueueWait.Observe(float64(task.StartedAt-queuedAt) / 1000)
	}
}

// observeTaskDuration records the processing time of a task that reached a final state on this instance
func observeTaskDuration(task *model.Task, result string) {
	if task.StartedAt > 0 && task.FinishedAt >= task.StartedAt {
		metrics.TaskDuration.WithLabelValues(result).Observe(float64(task.FinishedAt-task.StartedAt) / 1000)
	}
}

// updateRunningTask checks if a given task has status 'canceled' in the database before updating it.
// if task is already canceled, the related context is being canceled to stop the actual execution process (ffmpeg)
// and (nil, nil) is returned, as nothing has been written
func (s *Service) updateRunningTask(task *model.Task) (*model.Task, error) {
	ctxVal, ok := taskQueue.Load(task.UUID)
	if !ok {
		return task, fmt.Errorf("taskContext for task has not been found (uuid: %s)", task.UUID)
	}

	// write conditionally: a cancel stored concurrently (API or another cluster instance) must win
	task.ClientIdentifier = cfg.GetString("ffmate.identifier")
	t, err := s.repository.UpdateUnlessCanceled(task)
	if err != nil {
		return task, fmt.Errorf("failed to update task during processing (uuid: %s): %v", task.UUID, err)
	}
	if t == nil {
		// canceled or deleted: stop the execution (ffmpeg) of this task
		if tc, ok2 := ctxVal.(taskContext); ok2 {
			debug.Task.Debug("denied updating an already canceled or deleted task during processing, canceling context.. (uuid: %s)", task.UUID)
			tc.cancel(errors.New("task has been canceled"))
			return nil, nil
		}
		return task, fmt.Errorf("taskQueue context for uuid %s is not of type taskContext", task.UUID)
	}

	s.notifyUpdated(t)
	return t, nil
}

func (s *Service) cancelTask(task *model.Task) {
	task.FinishedAt = time.Now().UnixMilli()
	task.Progress = 100
	task.Status = dto.DoneCanceled
	// the canceled result is counted by Cancel(), which stores the final state
	observeTaskDuration(task, metrics.ResultCanceled)
	if _, err := s.finishTask(task, map[string]any{
		"finished_at": task.FinishedAt,
		"progress":    task.Progress,
		"remaining":   task.Remaining,
		"status":      task.Status,
	}); err != nil {
		debug.Task.Error("failed to update task after cancel (uuid: %s): %v", task.UUID, err)
	}
	debug.Task.Info("task canceled (uuid: %s)", task.UUID)
}

// failTask stores the failure of a task; stage is the processing stage it failed in (metrics.Stage*)
func (s *Service) failTask(task *model.Task, stage string, err error) {
	task.FinishedAt = time.Now().UnixMilli()
	task.Progress = 100
	task.Status = dto.DoneError
	task.Error = err.Error()
	applied, err := s.finishTask(task, map[string]any{
		"finished_at": task.FinishedAt,
		"progress":    task.Progress,
		"remaining":   task.Remaining,
		"status":      task.Status,
		"error":       task.Error,
	})
	if err != nil {
		debug.Task.Error("failed to update task after fail (uuid: %s): %v", task.UUID, err)
	}
	if applied {
		// a task that is retried has not reached a final state (the retry is counted by tasks_retried_total)
		if !s.mustRetryTask(task) {
			metrics.TasksFinished.WithLabelValues(metrics.ResultError, metrics.Source(string(task.Source))).Inc()
			metrics.TasksFailed.WithLabelValues(stage).Inc()
			observeTaskDuration(task, metrics.ResultError)
		}
	} else if err == nil {
		// canceled or deleted in the meantime
		observeTaskDuration(task, metrics.ResultCanceled)
	}
	debug.Task.Warn("task failed (uuid: %s)", task.UUID)
}

// finishTask writes only the given fields of a task that has reached a final state.
// Nothing is written and no events are fired if the task has been deleted (it is never re-inserted)
// or already canceled: Cancel() has stored and announced the final state already, so a second
// task.updated / batch.finished must not be sent and the canceled state must not be overwritten.
// It reports whether the final state has been written.
func (s *Service) finishTask(task *model.Task, fields map[string]any) (bool, error) {
	task.ClientIdentifier = cfg.GetString("ffmate.identifier")
	fields["client_identifier"] = task.ClientIdentifier
	t, err := s.repository.UpdateFields(task.UUID, fields, dto.DoneCanceled)
	if err != nil {
		return false, err
	}
	if t == nil {
		debug.Task.Debug("task deleted or already canceled, skipping final update (uuid: %s)", task.UUID)
		return false, nil
	}
	s.notifyUpdated(t)
	return true, nil
}

func (s *Service) taskQueueLength() int {
	length := 0
	taskQueue.Range(func(_, _ any) bool {
		length++
		return true
	})
	return length
}

func (s *Service) Name() string {
	return service.Task
}
