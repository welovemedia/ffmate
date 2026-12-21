package repository

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/testsuite/testserver"
)

func TestIndexesAreCreated(t *testing.T) {
	db := newBackupDB(t)
	m := db.Migrator()

	for _, index := range []string{"idx_tasks_uuid", "idx_tasks_batch", "idx_tasks_deleted_created", "idx_tasks_status", "idx_tasks_client_identifier"} {
		assert.True(t, m.HasIndex(&model.Task{}, index), index)
	}
	assert.False(t, m.HasIndex(&model.Task{}, "idx_tasks_deleted_at"), "replaced by idx_tasks_deleted_created")

	assert.True(t, m.HasIndex(&model.Preset{}, "UUID"), "presets.uuid")
	assert.True(t, m.HasIndex(&model.Watchfolder{}, "UUID"), "watchfolder.uuid")
	assert.True(t, m.HasIndex(&model.Webhook{}, "UUID"), "webhooks.uuid")
	assert.True(t, m.HasIndex(&model.WebhookExecution{}, "UUID"), "webhook executions.uuid")
}

func TestIndexMigrationDropsOldDeletedAtIndex(t *testing.T) {
	db := testserver.New(t).DB()
	(&Client{DB: db}).Setup()

	// a database created by an older version only has the single column index on deleted_at
	assert.NoError(t, db.AutoMigrate(&model.Task{}))
	assert.NoError(t, db.Exec("DROP INDEX IF EXISTS idx_tasks_deleted_created").Error)
	assert.NoError(t, db.Exec("CREATE INDEX idx_tasks_deleted_at ON tasks(deleted_at)").Error)
	assert.True(t, db.Migrator().HasIndex(&model.Task{}, "idx_tasks_deleted_at"))

	(&Task{DB: db}).Setup()
	assert.False(t, db.Migrator().HasIndex(&model.Task{}, "idx_tasks_deleted_at"))
	assert.True(t, db.Migrator().HasIndex(&model.Task{}, "idx_tasks_deleted_created"))
}
