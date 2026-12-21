package task

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

func TestRestartRejectsActiveTask(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	for _, status := range []dto.TaskStatus{dto.PreProcessing, dto.Running, dto.PostProcessing} {
		task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: status, Progress: 42})
		assert.NoError(t, err)

		_, err = svc.Restart(task.UUID)
		assert.ErrorIs(t, err, ErrTaskActiveRestart, "restart of a %s task", status)

		stored, _ := taskRepo.First(task.UUID)
		assert.Equal(t, status, stored.Status, "an active task keeps its status")
		assert.InDelta(t, 42, stored.Progress, 0, "an active task keeps its progress")
	}
}

func TestRestartRequeuesFinishedTask(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Status: dto.DoneError, Progress: 100, Retried: 2, Error: "boom", StartedAt: 1, FinishedAt: 2})
	assert.NoError(t, err)

	restarted, err := svc.Restart(task.UUID)
	assert.NoError(t, err)
	assert.Equal(t, dto.Queued, restarted.Status)
	assert.Zero(t, restarted.Progress)
	assert.Zero(t, restarted.Retried)
	assert.Empty(t, restarted.Error)
	assert.Zero(t, restarted.StartedAt)
	assert.Zero(t, restarted.FinishedAt)
}

func TestRestartUnknownTask(t *testing.T) {
	svc, _, _, _ := newServiceWithWebhooks(t)
	_, err := svc.Restart(uuid.NewString())
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrTaskActiveRestart)
}

func TestCancelStopsRunningScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	cfg.Set("ffmate.ffmpeg", "ffmpeg") // used by the wildcard replacer

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	marker := filepath.Join(dir, "done")
	// the child process must be stopped too, not only the shell running the script
	script := filepath.Join(dir, "slow.sh")
	assert.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nsleep 30 &\necho $! > "+pidFile+"\nwait\ntouch "+marker+"\n"), 0o755))

	svc, taskRepo, _, _ := newServiceWithWebhooks(t)
	task, err := taskRepo.Add(&model.Task{
		UUID:       uuid.NewString(),
		Status:     dto.PreProcessing,
		InputFile:  &dto.RawResolved{Raw: "/in.mp4"},
		OutputFile: &dto.RawResolved{Raw: "/out.mp4"},
	})
	assert.NoError(t, err)
	ctx, cancel := context.WithCancelCause(context.Background())
	taskQueue.Store(task.UUID, taskContext{ctx, cancel})
	defer taskQueue.Delete(task.UUID)

	go func() {
		assert.Eventually(t, func() bool { _, err := os.Stat(pidFile); return err == nil }, 5*time.Second, 10*time.Millisecond)
		cancel(errors.New("task has been canceled"))
	}()

	processor := &dto.PrePostProcessing{ScriptPath: &dto.RawResolved{Raw: script}}
	start := time.Now()
	assert.NoError(t, svc.handleScriptExecution(task, processor, "pre"))
	assert.Less(t, time.Since(start), 10*time.Second, "the script stops when the task is canceled")
	assert.NotEmpty(t, processor.Error, "a killed script is reported as failed")

	_, err = os.Stat(marker)
	assert.True(t, os.IsNotExist(err), "the script did not run to completion")

	data, err := os.ReadFile(pidFile)
	assert.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	assert.NoError(t, err)
	assert.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) != nil
	}, 5*time.Second, 10*time.Millisecond, "the script's child process has been killed")
}
