package metrics

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/testsuite/testserver"
)

func TestOldestQueuedUsesLastQueueTime(t *testing.T) {
	db := testserver.New(t).DB()
	(&repository.Client{DB: db}).Setup()
	(&repository.Task{DB: db}).Setup()

	now := time.Now()
	ms := func(ago time.Duration) int64 { return now.Add(-ago).UnixMilli() }
	add := func(status dto.TaskStatus, created, updated int64) {
		task := &model.Task{UUID: uuid.NewString(), Status: status, CreatedAt: created, UpdatedAt: updated}
		assert.NoError(t, db.Create(task).Error)
		// bypass autoUpdateTime to store the given (also zero) value
		assert.NoError(t, db.Model(task).UpdateColumn("updated_at", updated).Error)
	}

	// created 2h ago, requeued (retry / restart) 1min ago: waiting for 1min, not 2h
	add(dto.Queued, ms(2*time.Hour), ms(time.Minute))
	// finished tasks are ignored
	add(dto.DoneSuccessful, ms(5*time.Hour), ms(5*time.Hour))

	snap, err := queryClusterState(db)
	assert.NoError(t, err)
	assert.InDelta(t, 60, snap.oldestQueued, 5, "a requeued task waits since it was requeued")

	// without updated_at the creation time is used
	add(dto.Queued, ms(10*time.Minute), 0)
	snap, err = queryClusterState(db)
	assert.NoError(t, err)
	assert.InDelta(t, 600, snap.oldestQueued, 5, "created_at is the fallback")
	assert.InDelta(t, 2, snap.tasks[dto.Queued], 0)
}
