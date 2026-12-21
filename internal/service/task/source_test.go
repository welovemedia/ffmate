package task

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

func TestCreatedAndFinishedTasksHaveSource(t *testing.T) {
	svc, _, _, _ := newServiceWithWebhooks(t)

	createdAPI := metricDelta(metrics.TasksCreated.WithLabelValues(metrics.SourceAPI))
	createdWatchfolder := metricDelta(metrics.TasksCreated.WithLabelValues(metrics.SourceWatchfolder))
	canceledWatchfolder := metricDelta(metrics.TasksFinished.WithLabelValues(metrics.ResultCanceled, metrics.SourceWatchfolder))

	_, err := svc.Add(&dto.NewTask{Command: "-y"}, dto.API, "")
	assert.NoError(t, err)
	task, err := svc.Add(&dto.NewTask{Command: "-y"}, dto.WATCHFOLDER, "")
	assert.NoError(t, err)
	_, err = svc.Cancel(task.UUID)
	assert.NoError(t, err)

	assert.InDelta(t, 1, createdAPI(), 0)
	assert.InDelta(t, 1, createdWatchfolder(), 0)
	assert.InDelta(t, 1, canceledWatchfolder(), 0)
}

func TestSourceLabelIsBounded(t *testing.T) {
	assert.Equal(t, metrics.SourceWatchfolder, metrics.Source("watchfolder"))
	assert.Equal(t, metrics.SourceAPI, metrics.Source("api"))
	assert.Equal(t, metrics.SourceAPI, metrics.Source(""))
	assert.Equal(t, metrics.SourceAPI, metrics.Source("something else"))
}
