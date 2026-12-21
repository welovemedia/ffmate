package task

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	promDto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

// metricDelta returns a function reporting how much the given counter changed since this call
func metricDelta(c prometheus.Collector) func() float64 {
	before := promtest.ToFloat64(c)
	return func() float64 { return promtest.ToFloat64(c) - before }
}

func TestCancelRunningTaskNotifiesOnce(t *testing.T) {
	svc, taskRepo, _, rec := newServiceWithWebhooks(t, dto.TaskUpdated, dto.BatchFinished)

	task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, Batch: uuid.NewString()})
	assert.NoError(t, err)

	canceled := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultCanceled, metrics.SourceAPI))
	failed := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultError, metrics.SourceAPI))
	failedFFmpeg := metricDelta(metrics.TasksFailed.WithLabelValues(metrics.StageFFmpeg))

	// API cancel
	_, err = svc.Cancel(task.UUID)
	assert.NoError(t, err)

	// the processing goroutine notices the cancelation (ffmpeg stopped) and finishes the task
	running := *task
	svc.cancelTask(&running)
	// a pre/post-processing script failing after the cancelation must not overwrite it either
	svc.failTask(&running, metrics.StageFFmpeg, errors.New("script failed"))
	// canceling again is a no-op
	_, err = svc.Cancel(task.UUID)
	assert.NoError(t, err)

	assert.Eventually(t, func() bool {
		return rec.count(dto.TaskUpdated, task.UUID) >= 1 && rec.count(dto.BatchFinished, task.UUID) >= 1
	}, 5*time.Second, 50*time.Millisecond)
	time.Sleep(500 * time.Millisecond) // give duplicate deliveries time to arrive

	assert.Equal(t, 1, rec.count(dto.TaskUpdated, task.UUID), "one task.updated per cancel")
	assert.Equal(t, 1, rec.count(dto.BatchFinished, task.UUID), "one batch.finished per batch")
	for _, e := range rec.all() {
		assert.Equal(t, dto.DoneCanceled, e.Data.Status)
	}

	stored, _ := taskRepo.First(task.UUID)
	assert.Equal(t, dto.DoneCanceled, stored.Status, "the canceled state must not be overwritten")
	assert.Empty(t, stored.Error)

	assert.InDelta(t, 1, canceled(), 0, "a cancelation is counted once")
	assert.InDelta(t, 0, failed(), 0, "a failure after the cancelation is not counted")
	assert.InDelta(t, 0, failedFFmpeg(), 0, "a failure after the cancelation is not counted")
}

func TestFailTaskStillNotifiesWhenNotCanceled(t *testing.T) {
	svc, taskRepo, _, rec := newServiceWithWebhooks(t, dto.TaskUpdated)

	task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running})
	assert.NoError(t, err)
	failed := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultError, metrics.SourceAPI))
	failedFFmpeg := metricDelta(metrics.TasksFailed.WithLabelValues(metrics.StageFFmpeg))
	svc.failTask(task, metrics.StageFFmpeg, errors.New("boom"))
	assert.InDelta(t, 1, failed(), 0)
	assert.InDelta(t, 1, failedFFmpeg(), 0)

	assert.Eventually(t, func() bool { return rec.count(dto.TaskUpdated, task.UUID) == 1 }, 5*time.Second, 50*time.Millisecond)
	stored, _ := taskRepo.First(task.UUID)
	assert.Equal(t, dto.DoneError, stored.Status)
	assert.Equal(t, "boom", stored.Error)
}

func TestCancelStopsParallelRunningTasks(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	cfg.Set("ffmate.ffmpeg", ffmpegPath)
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)
	dir := t.TempDir()

	const n = 30
	tasks := make([]*model.Task, n)
	var wg sync.WaitGroup
	// never leave ffmpeg processes behind, even if the test fails
	t.Cleanup(func() {
		for _, task := range tasks {
			if task == nil {
				continue
			}
			if ctxVal, ok := taskQueue.Load(task.UUID); ok {
				ctxVal.(taskContext).cancel(errors.New("test cleanup"))
			}
		}
		wg.Wait()
	})
	for i := range tasks {
		task, err := taskRepo.Add(&model.Task{
			UUID:   uuid.NewString(),
			Status: dto.Running,
			// -stats_period 30: without progress updates, only a direct context cancel stops ffmpeg in time
			Command:    &dto.RawResolved{Raw: "-re -f lavfi -i testsrc=d=60:s=64x64 -stats_period 30 -y ${OUTPUT_FILE}"},
			InputFile:  &dto.RawResolved{},
			OutputFile: &dto.RawResolved{Raw: filepath.Join(dir, fmt.Sprintf("out-%d.mp4", i))},
		})
		assert.NoError(t, err)
		tasks[i] = task
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.processNewTask(task)
		}()
	}

	// wait until all tasks are running and ffmpeg has started
	assert.Eventually(t, func() bool {
		for _, task := range tasks {
			stored, _ := taskRepo.First(task.UUID)
			if stored == nil || stored.Status != dto.Running || stored.Command.Resolved == "" {
				return false
			}
		}
		return true
	}, 20*time.Second, 200*time.Millisecond, "all tasks running")
	time.Sleep(time.Second)

	// cancel all tasks at the same time
	var cancels sync.WaitGroup
	for _, task := range tasks {
		cancels.Add(1)
		go func() {
			defer cancels.Done()
			_, err := svc.Cancel(task.UUID)
			assert.NoError(t, err)
		}()
	}
	cancels.Wait()

	// processing must stop right away (not at the end of the 60s source)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled tasks are still being processed")
	}

	for _, task := range tasks {
		stored, _ := taskRepo.First(task.UUID)
		assert.Equal(t, dto.DoneCanceled, stored.Status, "task %s must stay canceled", task.UUID)
	}
}

// a task finalized after the cancel request read it (stale read) must keep its result and be counted once
func TestCancelDoesNotOverwriteFinishedTask(t *testing.T) {
	svc, taskRepo, _, rec := newServiceWithWebhooks(t, dto.TaskUpdated)

	for _, status := range []dto.TaskStatus{dto.DoneSuccessful, dto.DoneError} {
		task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: status})
		assert.NoError(t, err)

		canceled := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultCanceled, metrics.SourceAPI))
		canceledTotal := metricDelta(metrics.TasksCanceled)

		got, err := svc.Cancel(task.UUID)
		assert.NoError(t, err)
		assert.Equal(t, status, got.Status, "the returned task shows the stored final state")

		stored, _ := taskRepo.First(task.UUID)
		assert.Equal(t, status, stored.Status, "a final state must not be overwritten by a cancel")
		assert.InDelta(t, 0, canceled(), 0)
		assert.InDelta(t, 0, canceledTotal(), 0)

		time.Sleep(300 * time.Millisecond)
		assert.Equal(t, 0, rec.count(dto.TaskUpdated, task.UUID), "nothing is announced")
	}
}

// a cancel stored before the processing instance finalizes the task wins, success is not counted
func TestFinalizeAfterCancelCountsCanceledOnly(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, StartedAt: time.Now().UnixMilli()})
	assert.NoError(t, err)
	ctx, cancel := context.WithCancelCause(context.Background())
	taskQueue.Store(task.UUID, taskContext{ctx, cancel})
	defer taskQueue.Delete(task.UUID)

	success := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultSuccess, metrics.SourceAPI))
	canceled := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultCanceled, metrics.SourceAPI))

	_, err = svc.Cancel(task.UUID)
	assert.NoError(t, err)
	running := *task
	svc.finalizeTask(&running)

	stored, _ := taskRepo.First(task.UUID)
	assert.Equal(t, dto.DoneCanceled, stored.Status)
	assert.InDelta(t, 1, canceled(), 0)
	assert.InDelta(t, 0, success(), 0)
}

func TestCancelUnknownTask(t *testing.T) {
	svc, _, _, _ := newServiceWithWebhooks(t)
	_, err := svc.Cancel(uuid.NewString())
	assert.Error(t, err)
}

// histogramCount returns the number of observations of one histogram series
func histogramCount(t *testing.T, vec *prometheus.HistogramVec, labels ...string) uint64 {
	m := &promDto.Metric{}
	assert.NoError(t, vec.WithLabelValues(labels...).(prometheus.Metric).Write(m))
	return m.GetHistogram().GetSampleCount()
}

func TestCleanupObservesInterruptedDuration(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	identifier := uuid.NewString()
	started := time.Now().Add(-90 * time.Second).UnixMilli()
	_, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, StartedAt: started, ClientIdentifier: identifier})
	assert.NoError(t, err)

	tasks, err := taskRepo.FailRunningTasksForStartingClient(identifier)
	assert.NoError(t, err)
	assert.Len(t, tasks, 1)

	before := histogramCount(t, metrics.TaskDuration, metrics.ResultError)
	interrupted := metricDelta(metrics.TasksFailed.WithLabelValues(metrics.StageInterrupted))
	svc.notifyCleanedUp(tasks)

	assert.Equal(t, before+1, histogramCount(t, metrics.TaskDuration, metrics.ResultError))
	assert.InDelta(t, 1, interrupted(), 0)
}

func TestFailedAttemptsOfRetriedTaskAreNotCountedAsFinished(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	finished := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultError, metrics.SourceAPI))
	failed := metricDelta(metrics.TasksFailed.WithLabelValues(metrics.StageFFmpeg))
	before := histogramCount(t, metrics.TaskDuration, metrics.ResultError)

	// first of three attempts: retried, not final
	task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, Retries: 2, Retried: 0, StartedAt: time.Now().UnixMilli()})
	assert.NoError(t, err)
	svc.failTask(task, metrics.StageFFmpeg, errors.New("boom"))
	assert.InDelta(t, 0, finished(), 0, "a retried attempt is not a finished task")
	assert.InDelta(t, 0, failed(), 0, "a retried attempt is not a failed task")
	assert.Equal(t, before, histogramCount(t, metrics.TaskDuration, metrics.ResultError))

	// last attempt: final
	task, err = taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, Retries: 2, Retried: 2, StartedAt: time.Now().UnixMilli()})
	assert.NoError(t, err)
	svc.failTask(task, metrics.StageFFmpeg, errors.New("boom"))
	assert.InDelta(t, 1, finished(), 0)
	assert.InDelta(t, 1, failed(), 0)
	assert.Equal(t, before+1, histogramCount(t, metrics.TaskDuration, metrics.ResultError))
}

func TestCleanupOfRetriedTaskIsNotCountedAsFinished(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	identifier := uuid.NewString()
	_, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.Running, Retries: 1, StartedAt: time.Now().UnixMilli(), ClientIdentifier: identifier})
	assert.NoError(t, err)
	tasks, err := taskRepo.FailRunningTasksForStartingClient(identifier)
	assert.NoError(t, err)

	interrupted := metricDelta(metrics.TasksFailed.WithLabelValues(metrics.StageInterrupted))
	svc.notifyCleanedUp(tasks)
	assert.InDelta(t, 0, interrupted(), 0, "an interrupted task that is retried is not counted as failed")
}

func TestCancelStopsPendingRetry(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	retrying, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.DoneError, Retries: 1, Retried: 0})
	assert.NoError(t, err)
	canceled, err := svc.Cancel(retrying.UUID)
	assert.NoError(t, err)
	assert.Equal(t, dto.DoneCanceled, canceled.Status, "a task waiting for its retry can be canceled")
	assert.False(t, svc.mustRetryTask(canceled), "and is not retried afterwards")

	failed, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.DoneError, Retries: 1, Retried: 1})
	assert.NoError(t, err)
	unchanged, err := svc.Cancel(failed.UUID)
	assert.NoError(t, err)
	assert.Equal(t, dto.DoneError, unchanged.Status, "a finally failed task is left untouched")
}
