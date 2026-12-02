package repository

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/testsuite/testserver"
	"gorm.io/gorm"
)

func newBackupDB(t *testing.T) *gorm.DB {
	db := testserver.New(t).DB()
	(&Preset{DB: db}).Setup()
	(&Webhook{DB: db}).Setup()
	(&WebhookExecution{DB: db}).Setup()
	(&Watchfolder{DB: db}).Setup()
	(&Task{DB: db}).Setup()
	(&Client{DB: db}).Setup()
	(&APIKey{DB: db}).Setup()
	return db
}

func seedBackupDB(t *testing.T, db *gorm.DB) {
	_, err := (&Client{DB: db}).Save(&model.Client{Identifier: "client-a", LastSeen: time.Now().UnixMilli()})
	assert.NoError(t, err)
	_, err = (&Preset{DB: db}).Save(&model.Preset{UUID: uuid.NewString(), Name: "preset", Command: "-y", Labels: []model.Label{{Value: "a"}, {Value: "b"}}})
	assert.NoError(t, err)
	_, err = (&Task{DB: db}).Add(&model.Task{UUID: uuid.NewString(), Name: "task", Status: dto.Queued, ClientIdentifier: "client-a", Labels: []model.Label{{Value: "a"}}})
	assert.NoError(t, err)
	_, err = (&Watchfolder{DB: db}).Save(&model.Watchfolder{UUID: uuid.NewString(), Name: "watchfolder", Path: "/dev/null", Filter: &dto.WatchfolderFilter{}})
	assert.NoError(t, err)
	_, err = (&Webhook{DB: db}).Add(&model.Webhook{UUID: uuid.NewString(), Event: dto.TaskCreated, URL: "https://example.com"})
	assert.NoError(t, err)
	_, err = (&WebhookExecution{DB: db}).Add(&model.WebhookExecution{UUID: uuid.NewString(), Event: dto.TaskCreated, URL: "https://example.com"})
	assert.NoError(t, err)
	_, err = (&APIKey{DB: db}).Add(&model.APIKey{UUID: uuid.NewString(), Name: "key", Access: dto.APIKeyAccessRead, Prefix: "ffm_1234", KeyHash: "hash"})
	assert.NoError(t, err)
}

// exportBackup streams a backup of the given sections and decodes it
func exportBackup(db *gorm.DB, sections []dto.BackupSection) (*model.Backup, error) {
	var buf bytes.Buffer
	if err := (&Backup{DB: db}).Export(&buf, sections, "test", 1); err != nil {
		return nil, err
	}
	var backup model.Backup
	if err := json.Unmarshal(buf.Bytes(), &backup); err != nil {
		return nil, err
	}
	return &backup, nil
}

// setBatchSizes lowers the batch sizes, so tests cover multiple batches with few records
func setBatchSizes(t *testing.T, size int) {
	export, restore := exportBatchSize, restoreBatchSize
	exportBatchSize, restoreBatchSize = size, size
	t.Cleanup(func() { exportBatchSize, restoreBatchSize = export, restore })
}

// roundTrip encodes and decodes the backup, as it is written to / read from a file
func roundTrip(t *testing.T, backup *model.Backup) *model.Backup {
	b, err := json.Marshal(backup)
	assert.NoError(t, err)
	var decoded model.Backup
	assert.NoError(t, json.Unmarshal(b, &decoded))
	return &decoded
}

func TestBackupExportAll(t *testing.T) {
	db := newBackupDB(t)
	seedBackupDB(t, db)

	backup, err := exportBackup(db, dto.BackupSections)
	assert.NoError(t, err)
	assert.Len(t, backup.Tasks, 1)
	assert.Len(t, backup.Presets, 1)
	assert.Len(t, backup.Watchfolders, 1)
	assert.Len(t, backup.Webhooks, 1)
	assert.Len(t, backup.WebhookExecutions, 1)
	assert.Len(t, backup.APIKeys, 1)

	var raw map[string]any
	b, _ := json.Marshal(backup)
	assert.NoError(t, json.Unmarshal(b, &raw))
	preset := raw["presets"].([]any)[0].(map[string]any)
	assert.Equal(t, []any{"a", "b"}, preset["labels"], "labels are exported as plain values")
	assert.NotContains(t, preset, "id", "ids are database internal")
	client := raw["clients"].([]any)[0].(map[string]any)
	assert.Equal(t, "client-a", client["identifier"])
	assert.NotContains(t, client, "session", "the session belongs to the running process")
}

func TestBackupExportPartial(t *testing.T) {
	db := newBackupDB(t)
	seedBackupDB(t, db)

	backup, err := exportBackup(db, []dto.BackupSection{dto.BackupPresets})
	assert.NoError(t, err)

	var raw map[string]any
	b, _ := json.Marshal(backup)
	assert.NoError(t, json.Unmarshal(b, &raw))
	assert.Contains(t, raw, "presets")
	for _, section := range []string{"tasks", "watchfolders", "webhooks", "webhookExecutions", "apiKeys", "clients"} {
		assert.NotContains(t, raw, section)
	}
}

func TestBackupExportExcludesDeleted(t *testing.T) {
	db := newBackupDB(t)
	seedBackupDB(t, db)
	assert.NoError(t, db.Where("1 = 1").Delete(&model.Webhook{}).Error)

	backup, err := exportBackup(db, []dto.BackupSection{dto.BackupWebhooks})
	assert.NoError(t, err)
	assert.NotNil(t, backup.Webhooks)
	assert.Empty(t, backup.Webhooks)
}

func TestBackupRestoreIntoEmptyDatabase(t *testing.T) {
	source := newBackupDB(t)
	seedBackupDB(t, source)
	backup, err := exportBackup(source, dto.BackupSections)
	assert.NoError(t, err)

	target := newBackupDB(t)
	result, err := (&Backup{DB: target}).Restore(roundTrip(t, backup))
	assert.NoError(t, err)
	assert.Equal(t, dto.BackupRestoreResult{Tasks: 1, Presets: 1, Watchfolders: 1, Webhooks: 1, WebhookExecutions: 1, APIKeys: 1, Clients: 1}, *result)

	restored, err := exportBackup(target, dto.BackupSections)
	assert.NoError(t, err)

	// timestamps and labels are restored as they are
	assert.Equal(t, backup.Tasks[0].CreatedAt, restored.Tasks[0].CreatedAt)
	assert.Equal(t, backup.Tasks[0].UpdatedAt, restored.Tasks[0].UpdatedAt)
	assert.Equal(t, backup.Presets[0].CreatedAt.UnixMilli(), restored.Presets[0].CreatedAt.UnixMilli())
	assert.Equal(t, backup.Presets[0].UpdatedAt.UnixMilli(), restored.Presets[0].UpdatedAt.UnixMilli())
	assert.Equal(t, []model.Label{{Value: "a"}, {Value: "b"}}, restored.Presets[0].Labels)
	assert.Equal(t, backup.APIKeys[0].KeyHash, restored.APIKeys[0].KeyHash)
	assert.Equal(t, backup.Watchfolders[0].UUID, restored.Watchfolders[0].UUID)
}

func TestBackupRestoreOverwritesDuplicates(t *testing.T) {
	db := newBackupDB(t)
	seedBackupDB(t, db)
	r := &Backup{DB: db}
	backup, err := exportBackup(r.DB, dto.BackupSections)
	assert.NoError(t, err)
	backup = roundTrip(t, backup)

	// change the backup, delete the webhook in the database
	backup.Presets[0].Name = "restored"
	backup.Presets[0].Labels = []model.Label{{Value: "c"}}
	backup.Tasks[0].Labels = nil
	assert.NoError(t, db.Where("1 = 1").Delete(&model.Webhook{}).Error)

	_, err = r.Restore(backup)
	assert.NoError(t, err)

	restored, err := exportBackup(r.DB, dto.BackupSections)
	assert.NoError(t, err)
	assert.Len(t, restored.Presets, 1, "duplicates are overwritten, not added")
	assert.Equal(t, "restored", restored.Presets[0].Name)
	assert.Equal(t, "c", restored.Presets[0].Labels[0].Value)
	assert.Len(t, restored.Presets[0].Labels, 1)
	assert.Empty(t, restored.Tasks[0].Labels)
	assert.Len(t, restored.Webhooks, 1, "soft deleted records are restored")
	assert.Len(t, restored.Tasks, 1)
}

func TestBackupRestorePartialLeavesOtherSections(t *testing.T) {
	db := newBackupDB(t)
	seedBackupDB(t, db)
	r := &Backup{DB: db}

	result, err := r.Restore(&model.Backup{Version: "1", Presets: []model.Preset{{UUID: uuid.NewString(), Name: "new"}}})
	assert.NoError(t, err)
	assert.Equal(t, dto.BackupRestoreResult{Presets: 1}, *result)

	restored, err := exportBackup(r.DB, dto.BackupSections)
	assert.NoError(t, err)
	assert.Len(t, restored.Presets, 2)
	assert.Len(t, restored.Tasks, 1)
	assert.Len(t, restored.Webhooks, 1)
}

func TestBackupRestoreTasksOfUnknownClient(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}

	queued := model.Task{UUID: uuid.NewString(), Status: dto.Queued, ClientIdentifier: "gone"}
	running := model.Task{UUID: uuid.NewString(), Status: dto.Running, ClientIdentifier: "gone", Progress: 50}
	_, err := r.Restore(&model.Backup{Version: "1", Tasks: []model.Task{queued, running}})
	assert.NoError(t, err)

	// a placeholder client is created to satisfy the foreign key
	var clients []model.Client
	assert.NoError(t, db.Find(&clients).Error)
	assert.Len(t, clients, 1)
	assert.Equal(t, "gone", clients[0].Identifier)
	assert.Zero(t, clients[0].LastSeen)

	restored, err := exportBackup(r.DB, []dto.BackupSection{dto.BackupTasks})
	assert.NoError(t, err)
	assert.Equal(t, dto.Queued, restored.Tasks[0].Status, "inactive tasks are kept as they are")
	assert.Equal(t, dto.DoneError, restored.Tasks[1].Status, "active tasks are failed")
	assert.Equal(t, "client not available after restore", restored.Tasks[1].Error)
	assert.InDelta(t, 100, restored.Tasks[1].Progress, 0)
}

func TestBackupRestoreRollsBackOnError(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}

	_, err := r.Restore(&model.Backup{
		Version: "1",
		Presets: []model.Preset{{UUID: uuid.NewString(), Name: "valid"}},
		Tasks:   []model.Task{{Name: "without uuid"}},
	})
	assert.Error(t, err)

	restored, err := exportBackup(r.DB, dto.BackupSections)
	assert.NoError(t, err)
	assert.Empty(t, restored.Presets, "nothing is restored if a record fails")
}

func TestBackupRestoreClients(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}
	now := time.Now().UnixMilli()
	_, err := (&Client{DB: db}).Save(&model.Client{Identifier: "existing", Version: "current", LastSeen: now})
	assert.NoError(t, err)

	result, err := r.Restore(&model.Backup{Version: "1", Clients: []model.Client{
		{Identifier: "existing", Version: "old", LastSeen: now},
		{Identifier: "recent", Session: "s", LastSeen: now, Labels: []model.Label{{Value: "a"}}},
		{Identifier: "old", LastSeen: 1000},
	}})
	assert.NoError(t, err)
	assert.Equal(t, 2, result.Clients, "only missing clients are created")

	var clients []model.Client
	assert.NoError(t, db.Preload("Labels").Order("identifier").Find(&clients).Error)
	assert.Len(t, clients, 3)
	byID := map[string]model.Client{}
	for _, c := range clients {
		byID[c.Identifier] = c
	}

	assert.Equal(t, "current", byID["existing"].Version, "existing clients are not overwritten")
	assert.Equal(t, now, byID["existing"].LastSeen)

	offline := time.Now().Add(-ClientOfflineAfter).UnixMilli()
	assert.Less(t, byID["recent"].LastSeen, offline, "restored clients are offline")
	assert.Empty(t, byID["recent"].Session)
	assert.Equal(t, "a", byID["recent"].Labels[0].Value)
	assert.Equal(t, int64(1000), byID["old"].LastSeen, "clients that are offline already keep their last seen")
}

func TestBackupRestoreActiveTasks(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}
	_, err := (&Client{DB: db}).Save(&model.Client{Identifier: "online", LastSeen: time.Now().UnixMilli()})
	assert.NoError(t, err)

	_, err = r.Restore(&model.Backup{
		Version: "1",
		Clients: []model.Client{{Identifier: "restored", LastSeen: time.Now().UnixMilli()}},
		Tasks: []model.Task{
			{UUID: "t1", Status: dto.Running, ClientIdentifier: "online"},
			{UUID: "t2", Status: dto.Running, ClientIdentifier: "restored"},
		},
	})
	assert.NoError(t, err)

	restored, err := exportBackup(r.DB, []dto.BackupSection{dto.BackupTasks})
	assert.NoError(t, err)
	assert.Equal(t, dto.Running, restored.Tasks[0].Status, "tasks of online clients are kept")
	assert.Equal(t, dto.DoneError, restored.Tasks[1].Status, "tasks of restored (offline) clients are failed")
}

func TestBackupBatches(t *testing.T) {
	setBatchSizes(t, 3)
	db := newBackupDB(t)
	r := &Backup{DB: db}

	// 10 existing tasks (4 batches), 5 of them soft deleted
	var existing []model.Task
	for i := range 10 {
		existing = append(existing, model.Task{UUID: fmt.Sprintf("task-%02d", i), Name: "old", Labels: []model.Label{{Value: "old"}}})
	}
	_, err := r.Restore(&model.Backup{Version: "1", Tasks: existing})
	assert.NoError(t, err)
	assert.NoError(t, db.Where("uuid IN ?", []string{"task-00", "task-02", "task-04", "task-06", "task-08"}).Delete(&model.Task{}).Error)

	var ids []uint
	assert.NoError(t, db.Unscoped().Model(&model.Task{}).Order("uuid").Pluck("id", &ids).Error)

	// overwrite all existing tasks, add 10 new ones and a duplicate uuid (the last record wins)
	var tasks []model.Task
	for i := range 20 {
		tasks = append(tasks, model.Task{UUID: fmt.Sprintf("task-%02d", i), Name: "new", CreatedAt: int64(i + 1), UpdatedAt: int64(i + 1), Labels: []model.Label{{Value: "new"}, {Value: "new"}, {Value: fmt.Sprintf("l%d", i%4)}}})
	}
	tasks = append(tasks, model.Task{UUID: "task-01", Name: "duplicate", Labels: []model.Label{{Value: "dup"}}})
	result, err := r.Restore(&model.Backup{Version: "1", Tasks: tasks})
	assert.NoError(t, err)
	assert.Equal(t, 21, result.Tasks, "every record is counted per batch")

	restored, err := exportBackup(db, []dto.BackupSection{dto.BackupTasks})
	assert.NoError(t, err)
	assert.Len(t, restored.Tasks, 20, "existing records are overwritten (and undeleted), not added")

	var restoredIDs []uint
	assert.NoError(t, db.Unscoped().Model(&model.Task{}).Where("uuid < ?", "task-10").Order("uuid").Pluck("id", &restoredIDs).Error)
	assert.Equal(t, ids, restoredIDs, "existing records keep their id")

	byUUID := map[string]model.Task{}
	for _, task := range restored.Tasks {
		byUUID[task.UUID] = task
	}
	assert.Equal(t, "duplicate", byUUID["task-01"].Name)
	assert.Equal(t, []model.Label{{Value: "dup"}}, byUUID["task-01"].Labels)
	for i := range 20 {
		if i == 1 {
			continue
		}
		task := byUUID[fmt.Sprintf("task-%02d", i)]
		assert.Equal(t, "new", task.Name)
		assert.Equal(t, int64(i+1), task.CreatedAt)
		assert.Equal(t, int64(i+1), task.UpdatedAt)
		assert.ElementsMatch(t, []model.Label{{Value: "new"}, {Value: fmt.Sprintf("l%d", i%4)}}, task.Labels, "labels are replaced, duplicate labels are linked once")
	}

	var joinRows int64
	assert.NoError(t, db.Table("task_labels").Count(&joinRows).Error)
	assert.Equal(t, int64(19*2+1), joinRows, "labels of overwritten records are unlinked")
}

func TestBackupExportStreamsAllBatches(t *testing.T) {
	setBatchSizes(t, 2)
	db := newBackupDB(t)
	r := &Backup{DB: db}

	var presets []model.Preset
	for i := range 7 {
		presets = append(presets, model.Preset{UUID: fmt.Sprintf("preset-%d", i), Labels: []model.Label{{Value: fmt.Sprintf("l%d", i)}}})
	}
	var tasks []model.Task
	for i := range 5 {
		tasks = append(tasks, model.Task{UUID: fmt.Sprintf("task-%d", i), ClientIdentifier: []string{"a", "b", "c"}[i%3]})
	}
	_, err := r.Restore(&model.Backup{Version: "1", Presets: presets, Tasks: tasks})
	assert.NoError(t, err)

	var buf bytes.Buffer
	assert.NoError(t, r.Export(&buf, []dto.BackupSection{dto.BackupPresets, dto.BackupTasks, dto.BackupWebhooks}, "v1", 42))
	assert.True(t, json.Valid(buf.Bytes()), buf.String())

	var backup model.Backup
	assert.NoError(t, json.Unmarshal(buf.Bytes(), &backup))
	assert.Equal(t, "v1", backup.Version)
	assert.Equal(t, int64(42), backup.CreatedAt)
	assert.Len(t, backup.Presets, 7)
	assert.Len(t, backup.Tasks, 5)
	assert.Len(t, backup.Clients, 3)
	assert.NotNil(t, backup.Webhooks)
	assert.Empty(t, backup.Webhooks)
	for i, preset := range backup.Presets {
		assert.Equal(t, fmt.Sprintf("preset-%d", i), preset.UUID, "records are ordered by id")
		assert.Equal(t, []model.Label{{Value: fmt.Sprintf("l%d", i)}}, preset.Labels)
	}
}

func TestBackupExportReferencedClients(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}

	_, err := r.Restore(&model.Backup{
		Version: "1",
		Clients: []model.Client{{Identifier: "used", Labels: []model.Label{{Value: "a"}}}, {Identifier: "deleted-task"}, {Identifier: "unused"}},
		Tasks: []model.Task{
			{UUID: "t1", ClientIdentifier: "used"},
			{UUID: "t2", ClientIdentifier: "used"},
			{UUID: "t3", ClientIdentifier: "deleted-task"},
		},
	})
	assert.NoError(t, err)
	assert.NoError(t, db.Where("uuid = ?", "t3").Delete(&model.Task{}).Error)

	backup, err := exportBackup(db, []dto.BackupSection{dto.BackupTasks})
	assert.NoError(t, err)
	assert.Len(t, backup.Clients, 1, "only clients of exported tasks are exported")
	assert.Equal(t, "used", backup.Clients[0].Identifier)
	assert.Equal(t, []model.Label{{Value: "a"}}, backup.Clients[0].Labels)

	backup, err = exportBackup(db, []dto.BackupSection{dto.BackupPresets})
	assert.NoError(t, err)
	assert.Nil(t, backup.Clients, "clients are only exported along with tasks")

	_, err = dto.ParseBackupSections([]string{"clients"})
	assert.Error(t, err, "clients cannot be selected")
}

func TestBackupRestoreDuplicateWithinBatch(t *testing.T) {
	db := newBackupDB(t)
	r := &Backup{DB: db}

	result, err := r.Restore(&model.Backup{Version: "1", Presets: []model.Preset{
		{UUID: "p", Name: "first", Labels: []model.Label{{Value: "a"}}},
		{UUID: "p", Name: "last", Labels: []model.Label{{Value: "b"}}},
	}})
	assert.NoError(t, err)
	assert.Equal(t, 1, result.Presets)

	restored, err := exportBackup(db, []dto.BackupSection{dto.BackupPresets})
	assert.NoError(t, err)
	assert.Len(t, restored.Presets, 1)
	assert.Equal(t, "last", restored.Presets[0].Name)
	assert.Equal(t, []model.Label{{Value: "b"}}, restored.Presets[0].Labels)
}
