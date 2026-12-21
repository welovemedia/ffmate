package repository

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

func uuidsOf[T any](t *testing.T, db *gorm.DB, uuid func(T) string) []string {
	t.Helper()
	var rows []T
	require.NoError(t, db.Unscoped().Order("id").Find(&rows).Error)
	out := []string{}
	for _, r := range rows {
		out = append(out, uuid(r))
	}
	return out
}

func taskUUIDs(t *testing.T, db *gorm.DB) []string {
	return uuidsOf(t, db, func(m model.Task) string { return m.UUID })
}

// seedTasks creates one task per case; "deleted-*" tasks are deleted through the repository
func seedTasks(t *testing.T, db *gorm.DB) {
	t.Helper()
	tasks := []model.Task{
		{UUID: "queued", Status: dto.Queued},
		{UUID: "running", Status: dto.Running},
		{UUID: "successful", Status: dto.DoneSuccessful},
		{UUID: "canceled", Status: dto.DoneCanceled},
		{UUID: "failed", Status: dto.DoneError, Retries: 1, Retried: 1},
		{UUID: "retrying", Status: dto.DoneError, Retries: 2, Retried: 1},
		{UUID: "deleted-successful", Status: dto.DoneSuccessful},
		{UUID: "deleted-queued", Status: dto.Queued},
	}
	for i := range tasks {
		tasks[i].Labels = []model.Label{{Value: "label-" + tasks[i].UUID}}
		require.NoError(t, db.Create(&tasks[i]).Error)
	}
	require.NoError(t, db.Where("uuid LIKE ?", "deleted-%").Delete(&model.Task{}).Error)
}

func TestPruneDeletedTasks(t *testing.T) {
	db := newBackupDB(t)
	seedTasks(t, db)
	r := &Prune{DB: db}

	n, err := r.Tasks(PruneOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.Len(t, taskUUIDs(t, db), 8, "a dry run removes nothing")

	n, err = r.Tasks(PruneOptions{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.Equal(t, []string{"queued", "running", "successful", "canceled", "failed", "retrying"}, taskUUIDs(t, db))

	// the labels of removed tasks are no longer linked
	var links int64
	require.NoError(t, db.Table("task_labels").Count(&links).Error)
	assert.Equal(t, int64(6), links)
}

func TestPruneAllTasks(t *testing.T) {
	db := newBackupDB(t)
	seedTasks(t, db)
	r := &Prune{DB: db}

	n, err := r.Tasks(PruneOptions{All: true})
	require.NoError(t, err)
	assert.Equal(t, int64(5), n)
	assert.Equal(t, []string{"queued", "running", "retrying"}, taskUUIDs(t, db), "queued, active and retrying tasks are kept")
}

func TestPruneOlderThan(t *testing.T) {
	db := newBackupDB(t)
	seedTasks(t, db)
	r := &Prune{DB: db}

	// a task finished long ago, one deleted long ago
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, db.Model(&model.Task{}).Where("uuid = ?", "successful").UpdateColumn("updated_at", old.UnixMilli()).Error)
	require.NoError(t, db.Unscoped().Model(&model.Task{}).Where("uuid = ?", "deleted-queued").UpdateColumn("deleted_at", old).Error)

	n, err := r.Tasks(PruneOptions{Before: time.Now().Add(-24 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.NotContains(t, taskUUIDs(t, db), "deleted-queued")
	assert.Contains(t, taskUUIDs(t, db), "deleted-successful", "deleted recently")

	n, err = r.Tasks(PruneOptions{All: true, Before: time.Now().Add(-24 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.NotContains(t, taskUUIDs(t, db), "successful")
	assert.Contains(t, taskUUIDs(t, db), "canceled", "finished recently")
}

func TestPruneManyTasks(t *testing.T) {
	db := newBackupDB(t)
	tasks := make([]model.Task, pruneBatchSize*2+10)
	for i := range tasks {
		tasks[i] = model.Task{UUID: fmt.Sprintf("t-%d", i), Status: dto.DoneSuccessful}
	}
	require.NoError(t, db.CreateInBatches(&tasks, 200).Error)

	n, err := (&Prune{DB: db}).Tasks(PruneOptions{All: true})
	require.NoError(t, err)
	assert.Equal(t, int64(len(tasks)), n)
	assert.Empty(t, taskUUIDs(t, db))
}

func TestPruneWebhookExecutionsAndConfiguration(t *testing.T) {
	db := newBackupDB(t)
	r := &Prune{DB: db}

	old := time.Now().Add(-48 * time.Hour)
	executions := []model.WebhookExecution{{UUID: "old"}, {UUID: "new"}, {UUID: "deleted"}}
	require.NoError(t, db.Create(&executions).Error)
	require.NoError(t, db.Model(&model.WebhookExecution{}).Where("uuid = ?", "old").UpdateColumn("created_at", old).Error)
	require.NoError(t, db.Where("uuid = ?", "deleted").Delete(&model.WebhookExecution{}).Error)
	executionUUIDs := func() []string {
		return uuidsOf(t, db, func(m model.WebhookExecution) string { return m.UUID })
	}

	n, err := r.WebhookExecutions(PruneOptions{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.Equal(t, []string{"old", "new"}, executionUUIDs())

	n, err = r.WebhookExecutions(PruneOptions{All: true, Before: time.Now().Add(-24 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.Equal(t, []string{"new"}, executionUUIDs())

	n, err = r.WebhookExecutions(PruneOptions{All: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.Empty(t, executionUUIDs())

	// configuration: only deleted records, even with All
	require.NoError(t, db.Create(&[]model.Preset{{UUID: "p-keep", Labels: []model.Label{{Value: "x"}}}, {UUID: "p-gone", Labels: []model.Label{{Value: "y"}}}}).Error)
	require.NoError(t, db.Create(&[]model.Watchfolder{{UUID: "w-keep"}, {UUID: "w-gone"}}).Error)
	require.NoError(t, db.Create(&[]model.Webhook{{UUID: "h-keep"}, {UUID: "h-gone"}}).Error)
	require.NoError(t, db.Where("uuid = ?", "p-gone").Delete(&model.Preset{}).Error)
	require.NoError(t, db.Where("uuid = ?", "w-gone").Delete(&model.Watchfolder{}).Error)
	require.NoError(t, db.Where("uuid = ?", "h-gone").Delete(&model.Webhook{}).Error)

	for _, prune := range []func(PruneOptions) (int64, error){r.Presets, r.Watchfolders, r.Webhooks} {
		n, err := prune(PruneOptions{All: true})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
	}
	assert.Equal(t, []string{"p-keep"}, uuidsOf(t, db, func(m model.Preset) string { return m.UUID }))
	assert.Equal(t, []string{"w-keep"}, uuidsOf(t, db, func(m model.Watchfolder) string { return m.UUID }))
	assert.Equal(t, []string{"h-keep"}, uuidsOf(t, db, func(m model.Webhook) string { return m.UUID }))
	var links int64
	require.NoError(t, db.Table("preset_labels").Count(&links).Error)
	assert.Equal(t, int64(1), links)
}
