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

func TestClientStates(t *testing.T) {
	db := testserver.New(t).DB()
	repo := (&repository.Client{DB: db}).Setup()
	(&repository.Task{DB: db}).Setup()

	now := time.Now()
	ms := func(ago time.Duration) int64 { return now.Add(-ago).UnixMilli() }
	add := func(identifier string, lastSeen, stoppedAt int64) {
		assert.NoError(t, db.Create(&model.Client{Identifier: identifier, Session: identifier, LastSeen: lastSeen, StoppedAt: stoppedAt}).Error)
	}
	add("online", ms(time.Second), 0)
	add("crashed", ms(5*time.Minute), 0)
	add("stopped", ms(5*time.Minute), ms(5*time.Minute))
	add("gone", ms(8*24*time.Hour), 0)
	add("renamed", ms(2*time.Minute), 0)

	// a clean shutdown of "renamed" marks it as stopped; another process with the same identifier is not affected
	assert.NoError(t, repo.MarkStopped("renamed", "other-session", ms(0)))
	assert.NoError(t, repo.MarkStopped("renamed", "renamed", ms(2*time.Minute)))

	snap, err := queryClusterState(db)
	assert.NoError(t, err)
	assert.InDelta(t, 1, snap.clientsOnline, 0)
	assert.InDelta(t, 1, snap.clientsOffline, 0, "only the crashed instance is offline")
	assert.InDelta(t, 3, snap.clientsStopped, 0, "cleanly stopped and long gone instances are stopped")
}
