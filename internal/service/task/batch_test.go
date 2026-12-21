package task

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promDto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

func histogramSamples(t *testing.T, h prometheus.Histogram) (uint64, float64) {
	m := &promDto.Metric{}
	assert.NoError(t, h.Write(m))
	return m.GetHistogram().GetSampleCount(), m.GetHistogram().GetSampleSum()
}

func TestBatchFinishedOnceWithDuration(t *testing.T) {
	svc, taskRepo, db, rec := newServiceWithWebhooks(t, dto.BatchFinished)

	batch := uuid.NewString()
	created := time.Now().Add(-30 * time.Second).UnixMilli()
	finished := time.Now().UnixMilli()
	var tasks []*model.Task
	for range 3 {
		task, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Batch: batch, Status: dto.DoneSuccessful, FinishedAt: finished})
		assert.NoError(t, err)
		assert.NoError(t, db.Model(task).UpdateColumn("created_at", created).Error)
		tasks = append(tasks, task)
	}

	count, sum := histogramSamples(t, metrics.BatchDuration)
	finishedBatches := metricDelta(metrics.BatchesFinished)
	// all tasks finish at the same time: each sees no unfinished task left
	for _, task := range tasks {
		svc.notifyUpdated(task)
	}

	newCount, newSum := histogramSamples(t, metrics.BatchDuration)
	assert.Equal(t, count+1, newCount, "one observation per batch")
	assert.InDelta(t, 30, newSum-sum, 1, "from the creation of the batch until its last task finished")
	assert.InDelta(t, 1, finishedBatches(), 0)
	assert.Eventually(t, func() bool {
		return rec.count(dto.BatchFinished, tasks[0].UUID)+rec.count(dto.BatchFinished, tasks[1].UUID)+rec.count(dto.BatchFinished, tasks[2].UUID) == 1
	}, 5*time.Second, 50*time.Millisecond)
}

func TestBatchWithRetryingTaskIsNotFinished(t *testing.T) {
	svc, taskRepo, _, _ := newServiceWithWebhooks(t)

	batch := uuid.NewString()
	done, err := taskRepo.Add(&model.Task{UUID: uuid.NewString(), Batch: batch, Status: dto.DoneSuccessful})
	assert.NoError(t, err)
	_, err = taskRepo.Add(&model.Task{UUID: uuid.NewString(), Batch: batch, Status: dto.DoneError, Retries: 1, Retried: 0})
	assert.NoError(t, err)

	c, err := taskRepo.CountUnfinishedByBatch(batch)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), c, "a failed task that will be retried is not final")

	finishedBatches := metricDelta(metrics.BatchesFinished)
	svc.notifyUpdated(done)
	assert.InDelta(t, 0, finishedBatches(), 0)
}

func TestAddBatchUsesDistinctPresetsPerTask(t *testing.T) {
	svc, _, _, _ := newServiceWithWebhooks(t)

	presetA, err := svc.presetService.Add(&dto.NewPreset{
		Name:       "h264",
		Command:    "-i ${INPUT_FILE} -c:v libx264 ${OUTPUT_FILE}",
		OutputFile: "${INPUT_FILE_BASENAME}_h264.mp4",
	})
	require.NoError(t, err)

	presetB, err := svc.presetService.Add(&dto.NewPreset{
		Name:       "aac",
		Command:    "-i ${INPUT_FILE} -c:a aac ${OUTPUT_FILE}",
		OutputFile: "${INPUT_FILE_BASENAME}_aac.m4a",
	})
	require.NoError(t, err)

	batch, err := svc.AddBatch(&dto.NewBatch{
		Tasks: []*dto.NewTask{
			{Name: "t1", InputFile: "a.wav", Preset: presetA.UUID},
			{Name: "t2", InputFile: "b.wav", Preset: presetB.UUID},
			{Name: "t3", InputFile: "c.wav", Preset: presetA.UUID},
		},
	})
	require.NoError(t, err)
	require.Len(t, batch.Tasks, 3)

	assert.Equal(t, presetA.Command, batch.Tasks[0].Command.Raw)
	assert.Equal(t, presetA.OutputFile, batch.Tasks[0].OutputFile.Raw)
	assert.Equal(t, presetB.Command, batch.Tasks[1].Command.Raw)
	assert.Equal(t, presetB.OutputFile, batch.Tasks[1].OutputFile.Raw)
	assert.Equal(t, presetA.Command, batch.Tasks[2].Command.Raw)
	assert.Equal(t, presetA.OutputFile, batch.Tasks[2].OutputFile.Raw)
}
