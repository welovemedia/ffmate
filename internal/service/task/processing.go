package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-shellwords"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service/ffmpeg"
)

func (s *Service) runPreProcessing(task *model.Task) error {
	if err := s.prePostProcessTask(task, task.PreProcessing, "pre"); err != nil {
		return fmt.Errorf("PreProcessing failed: %v", err)
	}
	return nil
}

// resolveTaskFiles resolves the input and output file once at the start of processing,
// so pre-processing, the ffmpeg command and post-processing all see the same values
// (wildcards like ${UUID} or ${TIMESTAMP_*} would otherwise resolve differently each time).
func (s *Service) resolveTaskFiles(task *model.Task) {
	task.InputFile.Resolved = s.wildcardReplacer(task.InputFile.Raw, task.InputFile.Raw, task.OutputFile.Raw, task.Source, task.Metadata)
	task.OutputFile.Resolved = s.wildcardReplacer(task.OutputFile.Raw, task.InputFile.Resolved, task.OutputFile.Raw, task.Source, task.Metadata)
}

func (s *Service) prepareTaskFiles(task *model.Task) {
	// re-resolve only if an imported sidecar changed the raw value (and therefore cleared the resolved one)
	if task.InputFile.Resolved == "" {
		task.InputFile.Resolved = s.wildcardReplacer(task.InputFile.Raw, task.InputFile.Raw, task.OutputFile.Raw, task.Source, task.Metadata)
	}
	if task.OutputFile.Resolved == "" {
		task.OutputFile.Resolved = s.wildcardReplacer(task.OutputFile.Raw, task.InputFile.Resolved, task.OutputFile.Raw, task.Source, task.Metadata)
	}
	task.Command.Resolved = s.wildcardReplacerCommand(task.Command.Raw, task.InputFile.Resolved, task.OutputFile.Resolved, task.Source, task.Metadata)

	task.Status = dto.Running
	if _, err := s.updateRunningTask(task); err != nil {
		debug.Log.Error("failed to save task (uuid: %s)", task.UUID)
	}
}

func (s *Service) createOutputDirectory(task *model.Task) error {
	if err := os.MkdirAll(filepath.Dir(task.OutputFile.Resolved), 0755); err != nil {
		return fmt.Errorf("failed to create non-existing output directory: %v", err)
	}
	return nil
}

func (s *Service) executeFFmpeg(task *model.Task) error {
	debug.Task.Debug("starting ffmpeg process (uuid: %s)", task.UUID)

	var err error

	// load taskContext from taskQueue
	if ctxVal, ok := taskQueue.Load(task.UUID); !ok {
		err = fmt.Errorf("taskContext for task has not been found (uuid: %s)", task.UUID)
	} else {
		// typecast ctxVal to taskContext
		if ctx, ok2 := ctxVal.(taskContext); !ok2 {
			err = fmt.Errorf("taskQueue context for uuid %s is not of type taskContext", task.UUID)
		} else {
			// executed ffmpeg with found context
			err = s.ffmpegService.Execute(&ffmpeg.ExecutionRequest{
				Task:    task,
				Command: task.Command.Resolved,
				Ctx:     ctx.ctx,
				UpdateFunc: func(progress, remaining float64) {
					task.Progress = progress
					task.Remaining = remaining
					if _, err := s.updateRunningTask(task); err != nil {
						debug.Log.Error("failed to save task (uuid: %s): %v", task.UUID, err)
					}
				},
			})

			task.Progress = 100
			task.Remaining = -1

			// check for cancelation first
			if cause := context.Cause(ctx.ctx); cause != nil {
				s.cancelTask(task)
				return cause
			}
		}
	}

	// check for ffmpeg related errors
	if err != nil {
		debug.Task.Debug("finished processing with error (uuid: %s): %v", task.UUID, err)
		s.failTask(task, metrics.StageFFmpeg, err)
		return err
	}

	debug.Task.Debug("finished processing (uuid: %s)", task.UUID)
	return nil
}

func (s *Service) runPostProcessing(task *model.Task) error {
	if err := s.prePostProcessTask(task, task.PostProcessing, "post"); err != nil {
		return fmt.Errorf("PostProcessing failed: %v", err)
	}
	return nil
}

func (s *Service) finalizeTask(task *model.Task) {
	task.FinishedAt = time.Now().UnixMilli()
	task.Status = dto.DoneSuccessful
	t, err := s.updateRunningTask(task)
	if err != nil {
		debug.Log.Error("failed to save task (uuid: %s)", task.UUID)
		return
	}
	// nothing written: canceled (counted by Cancel()) or deleted in the meantime
	if t == nil {
		observeTaskDuration(task, metrics.ResultCanceled)
		return
	}
	metrics.TasksFinished.WithLabelValues(metrics.ResultSuccess, metrics.Source(string(task.Source))).Inc()
	observeTaskDuration(task, metrics.ResultSuccess)
	if size, ok := localFileSize(task.InputFile); ok {
		metrics.InputBytes.Add(float64(size))
	}
	if size, ok := localFileSize(task.OutputFile); ok {
		metrics.OutputBytes.Add(float64(size))
	}
	debug.Task.Info("task successful (uuid: %s)", task.UUID)
}

// localFileSize returns the size of a resolved task file if it is a regular local file.
// URLs, devices, pipes and patterns (e.g. out_%03d.png) are skipped.
func localFileSize(file *dto.RawResolved) (int64, bool) {
	if file == nil || file.Resolved == "" {
		return 0, false
	}
	info, err := os.Stat(file.Resolved)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Size(), true
}

func (s *Service) prePostProcessTask(task *model.Task, processor *dto.PrePostProcessing, processorType string) error {
	if processor == nil || (processor.SidecarPath == nil && processor.ScriptPath == nil) {
		return nil
	}

	trackLegacyProcessingMetrics(processor, processorType)

	start := time.Now()
	err := s.runProcessing(task, processor, processorType)

	result := metrics.ResultSuccess
	if err != nil {
		result = metrics.ResultError
	}
	metrics.ProcessingRuns.WithLabelValues(processorType, result).Inc()
	metrics.ProcessingDuration.WithLabelValues(processorType).Observe(time.Since(start).Seconds())

	return err
}

// trackLegacyProcessingMetrics feeds the historic telemetry series "task.preProcessing" / "task.postProcessing"
// (labels: whether sidecarPath / scriptPath are set but empty)
func trackLegacyProcessingMetrics(processor *dto.PrePostProcessing, processorType string) {
	sidecarEmpty := strconv.FormatBool(processor.SidecarPath != nil && processor.SidecarPath.Raw == "")
	scriptEmpty := strconv.FormatBool(processor.ScriptPath != nil && processor.ScriptPath.Raw == "")

	vec := metrics.LegacyPreProcessing
	if processorType == metrics.ProcessingPost {
		vec = metrics.LegacyPostProcessing
	}
	vec.WithLabelValues(sidecarEmpty, scriptEmpty).Inc()
}

func (s *Service) runProcessing(task *model.Task, processor *dto.PrePostProcessing, processorType string) error {
	s.initializeProcessing(task, processor, processorType)

	if err := s.handleSidecar(task, processor); err != nil {
		processor.Error = err.Error()
		return s.finalizeProcessing(processor, processorType, task)
	}

	if err := s.handleScriptExecution(task, processor, processorType); err != nil {
		processor.Error = err.Error()
		return s.finalizeProcessing(processor, processorType, task)
	}

	if err := s.reimportSidecarIfNeeded(task, processor, processorType); err != nil {
		processor.Error = err.Error()
		return s.finalizeProcessing(processor, processorType, task)
	}

	return s.finalizeProcessing(processor, processorType, task)
}

func (s *Service) initializeProcessing(task *model.Task, processor *dto.PrePostProcessing, processorType string) {
	debug.Task.Debug("starting %sProcessing (uuid: %s)", processorType, task.UUID)
	processor.StartedAt = time.Now().UnixMilli()
	processor.FinishedAt = 0
	processor.Error = ""

	if processorType == "pre" {
		task.Status = dto.PreProcessing
	} else {
		task.Status = dto.PostProcessing
	}

	if _, err := s.updateRunningTask(task); err != nil {
		debug.Log.Error("failed to save task (uuid: %s)", task.UUID)
	}
}

func (s *Service) handleSidecar(task *model.Task, processor *dto.PrePostProcessing) error {
	if processor.SidecarPath == nil || processor.SidecarPath.Raw == "" {
		return nil
	}

	// Resolve path and save
	processor.SidecarPath.Resolved = s.wildcardReplacer(processor.SidecarPath.Raw, task.InputFile.Resolved, task.OutputFile.Resolved, task.Source, task.Metadata)
	if _, err := s.updateRunningTask(task); err != nil {
		debug.Log.Error("failed to save task (uuid: %s)", task.UUID)
	}

	// Write file
	data, err := json.Marshal(task.ToDTO())
	if err != nil {
		debug.Log.Error("failed to marshal task to write sidecar file: %v", err)
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(processor.SidecarPath.Resolved), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(processor.SidecarPath.Resolved, data, 0644); err != nil {
		processor.Error = fmt.Errorf("failed to write sidecar: %v", err).Error()
		debug.Log.Error("failed to write sidecar file: %v", err)
	}
	return nil
}

func (s *Service) handleScriptExecution(task *model.Task, processor *dto.PrePostProcessing, processorType string) error {
	if processor.Error != "" || processor.ScriptPath == nil || processor.ScriptPath.Raw == "" {
		return nil
	}

	processor.ScriptPath.Resolved = s.wildcardReplacerCommand(processor.ScriptPath.Raw, task.InputFile.Resolved, task.OutputFile.Resolved, task.Source, task.Metadata)
	if _, err := s.updateRunningTask(task); err != nil {
		debug.Log.Error("failed to save task (uuid: %s)", task.UUID)
	}

	args, err := shellwords.NewParser().Parse(processor.ScriptPath.Resolved)
	if err != nil {
		processor.Error = err.Error()
		debug.Task.Debug("failed to parse %sProcessing script (uuid: %s): %v", processorType, task.UUID, err)
		return nil
	}

	if len(args) == 0 {
		processor.Error = "processing script resolves to an empty command"
		return nil
	}

	// run the script with the task's context, so canceling the task stops the script
	cmd := exec.CommandContext(s.taskCtx(task.UUID), args[0], args[1:]...)
	killProcessTreeOnCancel(cmd)
	// do not wait forever for output of orphaned child processes after the script has been killed
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		// the script could not be started at all (e.g. not found, not executable)
		metrics.ProcessingExitCodes.WithLabelValues(processorType, "-1").Inc()
		processor.Error = fmt.Sprintf("failed to start script: %v", err)
		debug.Task.Debug("script failed to start (uuid: %s): %v", task.UUID, err)
		return nil
	}
	err = cmd.Wait()
	metrics.ProcessingExitCodes.WithLabelValues(processorType, strconv.Itoa(cmd.ProcessState.ExitCode())).Inc()
	if err != nil {
		msg := stderr.String()
		if strings.TrimSpace(msg) == "" {
			msg = err.Error() // no stderr output, use the process error (e.g. killed by signal)
		}
		processor.Error = fmt.Sprintf("%s (exit code: %d)", msg, cmd.ProcessState.ExitCode())
		debug.Task.Debug("script failed (uuid: %s): stderr: %s", task.UUID, stderr.String())
	}
	return nil
}

// taskCtx returns the context of a task being processed by this instance,
// or a background context if the task is not in the local task queue.
func (s *Service) taskCtx(uuid string) context.Context {
	if ctxVal, ok := taskQueue.Load(uuid); ok {
		if tc, ok2 := ctxVal.(taskContext); ok2 {
			return tc.ctx
		}
	}
	return context.Background()
}

func (s *Service) reimportSidecarIfNeeded(task *model.Task, processor *dto.PrePostProcessing, processorType string) error {
	if processor.Error != "" || processorType != "pre" || processor.SidecarPath == nil || processor.SidecarPath.Raw == "" || !processor.ImportSidecar {
		return nil
	}
	data, err := os.ReadFile(processor.SidecarPath.Resolved)
	if err != nil {
		return err
	}
	imported := &sidecarImport{}
	if err := json.Unmarshal(data, imported); err != nil {
		return err
	}
	imported.applyTo(task)

	debug.Task.Debug("re-imported sidecar file (uuid: %s)", task.UUID)
	return nil
}

// sidecarImport holds the task fields a preProcessing script is allowed to change via an imported sidecar.
// All other fields (uuid, status, preProcessing, ...) are protected and ignored.
// Pointers are used to distinguish absent fields (left untouched) from present ones.
type sidecarImport struct {
	Command    *dto.RawResolved `json:"command"`
	InputFile  *dto.RawResolved `json:"inputFile"`
	OutputFile *dto.RawResolved `json:"outputFile"`
	Metadata   *dto.MetadataMap `json:"metadata"`
	Name       *string          `json:"name"`
	Priority   *uint            `json:"priority"`
	Labels     *dto.Labels      `json:"labels"`
}

func (i *sidecarImport) applyTo(task *model.Task) {
	importRaw := func(dst **dto.RawResolved, src *dto.RawResolved) bool {
		if src == nil || src.Raw == "" {
			return false
		}
		if *dst == nil {
			*dst = &dto.RawResolved{}
		}
		if (*dst).Raw != src.Raw {
			(*dst).Raw = src.Raw
			(*dst).Resolved = "" // changed by the sidecar, must be resolved again
			return true
		}
		return false
	}
	importRaw(&task.Command, i.Command)
	inputChanged := importRaw(&task.InputFile, i.InputFile)
	importRaw(&task.OutputFile, i.OutputFile)

	metadataChanged := false
	if i.Metadata != nil {
		task.Metadata = i.Metadata
		metadataChanged = true
	}
	if metadataChanged && task.InputFile != nil && strings.Contains(task.InputFile.Raw, "${METADATA_") {
		task.InputFile.Resolved = ""
		inputChanged = true
	}
	if task.OutputFile != nil &&
		((inputChanged && strings.Contains(task.OutputFile.Raw, "${INPUT_FILE")) ||
			(metadataChanged && strings.Contains(task.OutputFile.Raw, "${METADATA_"))) {
		task.OutputFile.Resolved = ""
	}
	if i.Name != nil {
		task.Name = *i.Name
	}
	if i.Priority != nil {
		task.Priority = *i.Priority
	}
	if i.Labels != nil {
		labels := make([]model.Label, len(*i.Labels))
		for idx, label := range *i.Labels {
			labels[idx] = model.Label{Value: label}
		}
		task.Labels = labels
	}
}

func (s *Service) finalizeProcessing(processor *dto.PrePostProcessing, processorType string, task *model.Task) error {
	processor.FinishedAt = time.Now().UnixMilli()
	if processor.Error != "" {
		debug.Task.Info("finished %sProcessing with error (uuid: %s)", processorType, task.UUID)
		return errors.New(processor.Error)
	}
	debug.Task.Info("finished %sProcessing (uuid: %s)", processorType, task.UUID)
	return nil
}
