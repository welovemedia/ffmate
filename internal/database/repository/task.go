package repository

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"goyave.dev/goyave/v5/database"
)

type Task struct {
	DB *gorm.DB
}

func (r *Task) Setup() *Task {
	_ = r.DB.AutoMigrate(&model.Task{})
	// replaced by idx_tasks_deleted_created (deleted_at, created_at), which also serves the sorted task list
	if r.DB.Migrator().HasIndex(&model.Task{}, "idx_tasks_deleted_at") {
		_ = r.DB.Migrator().DropIndex(&model.Task{}, "idx_tasks_deleted_at")
	}
	return r
}

func (r *Task) First(uuid string) (*model.Task, error) {
	var task model.Task
	result := r.DB.Preload("Client.Labels").Preload("Labels").Where("uuid = ?", uuid).First(&task)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, result.Error
	}
	return &task, nil
}

func (r *Task) Delete(w *model.Task) error {
	return r.DB.Delete(w).Error
}

// DeleteInactive (soft) deletes the task only if it is not currently being processed.
// The status check is part of the DELETE statement, so a task claimed concurrently (e.g. by another
// cluster instance) is never deleted while running. Returns false if the task is active.
func (r *Task) DeleteInactive(w *model.Task) (bool, error) {
	result := r.DB.Where("status NOT IN ?", activeStatuses).Delete(w)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func (r *Task) List(page int, perPage int, status dto.TaskStatus) (*[]model.Task, int64, error) {
	var tasks = &[]model.Task{}
	tx := r.DB.Preload("Client.Labels").Preload("Labels").Order("created_at DESC")
	if status != dto.All {
		tx = tx.Where("status = ?", status)
	}
	d := database.NewPaginator(tx, page+1, perPage, tasks)
	err := d.Find()
	return d.Records, d.Total, err
}

func (r *Task) ListByBatch(uuid string, page int, perPage int) (*[]model.Task, int64, error) {
	var tasks = &[]model.Task{}
	tx := r.DB.Preload("Client.Labels").Preload("Labels").Order("created_at DESC").Where("batch = ?", uuid)
	d := database.NewPaginator(tx, page+1, perPage, tasks)
	err := d.Find()
	return d.Records, d.Total, err
}

func (r *Task) Add(newTask *model.Task) (*model.Task, error) {
	err := r.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Labels").Create(newTask).Error; err != nil {
			return err
		}

		if err := upsertLabels(tx, newTask.Labels); err != nil {
			return err
		}

		return tx.Model(newTask).Association("Labels").Replace(newTask.Labels)
	})
	if err != nil {
		return newTask, err
	}
	return r.First(newTask.UUID)
}

func (r *Task) Update(task *model.Task) (*model.Task, error) {
	task.Client = nil // will be re-linked during save
	err := r.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Labels").Session(&gorm.Session{FullSaveAssociations: true}).Save(task).Error; err != nil {
			return err
		}

		if err := upsertLabels(tx, task.Labels); err != nil {
			return err
		}

		return tx.Model(task).Association("Labels").Replace(task.Labels)
	})
	if err != nil {
		return task, err
	}
	return r.First(task.UUID)
}

// UpdateUnlessCanceled writes all fields (and labels) of a task that is being processed, unless the
// stored task has been canceled or deleted in the meantime. The status check is part of the UPDATE
// statement, so a concurrent cancel (also from another cluster instance) is never overwritten.
// Returns (nil, nil) if nothing was written.
func (r *Task) UpdateUnlessCanceled(task *model.Task) (*model.Task, error) {
	written := false
	err := r.DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.Task{}).
			Where("uuid = ? AND status <> ?", task.UUID, dto.DoneCanceled).
			Select("*").
			Omit("id", "created_at", "deleted_at", "Labels", "Client").
			Updates(task)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		written = true

		if err := upsertLabels(tx, task.Labels); err != nil {
			return err
		}
		return tx.Model(task).Association("Labels").Replace(task.Labels)
	})
	if err != nil || !written {
		return nil, err
	}
	return r.First(task.UUID)
}

// UpdateFields writes only the given columns of an existing (non-deleted) task.
// Unlike Update it never inserts: if the task no longer exists, (nil, nil) is returned.
// Tasks currently having one of the unlessStatus statuses are not updated either (nil, nil is returned).
func (r *Task) UpdateFields(uuid string, fields map[string]any, unlessStatus ...dto.TaskStatus) (*model.Task, error) {
	tx := r.DB.Model(&model.Task{}).Where("uuid = ?", uuid)
	if len(unlessStatus) > 0 {
		tx = tx.Where("status NOT IN ?", unlessStatus)
	}
	result := tx.Updates(fields)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return r.First(uuid)
}

// UpdateFieldsUnlessFinal writes the given fields unless the task reached its final state: a failed task that
// will still be retried (retried < retries) is not final. It returns nil if nothing has been written.
func (r *Task) UpdateFieldsUnlessFinal(uuid string, fields map[string]any) (*model.Task, error) {
	result := r.DB.Model(&model.Task{}).
		Where("uuid = ?", uuid).
		Where("status NOT IN ?", []dto.TaskStatus{dto.DoneSuccessful, dto.DoneCanceled}).
		Where("(status <> ? OR retried < retries)", dto.DoneError).
		Updates(fields)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return r.First(uuid)
}

func (r *Task) Count() (int64, error) {
	var count int64
	db := r.DB.Model(&model.Task{}).Count(&count)
	return count, db.Error
}

// activeStatuses are the statuses of tasks that are currently being processed by a client
var activeStatuses = []dto.TaskStatus{dto.PreProcessing, dto.Running, dto.PostProcessing}

// FailRunningTasksForStartingClient fails all active tasks of the given client (crashed and restarted client)
func (r *Task) FailRunningTasksForStartingClient(identifier string) ([]model.Task, error) {
	// the client's last_seen has already been refreshed by this (re)starting instance, only the task's last update counts
	return r.failActiveTasks(false, "client_identifier = ?", identifier)
}

// ClientOfflineAfter is the duration after which a client that has not been seen is considered offline
const ClientOfflineAfter = 60 * time.Second

// FailRunningTasksForOfflineClients fails all active tasks of clients that have not been seen for >= ClientOfflineAfter
func (r *Task) FailRunningTasksForOfflineClients() ([]model.Task, error) {
	threshold := time.Now().Add(-ClientOfflineAfter).UnixMilli()
	return r.failActiveTasks(true, "client_identifier IN (SELECT identifier FROM client WHERE last_seen < ?)", threshold)
}

// failActiveTasks sets all active tasks matching the given client condition to DONE_ERROR and returns them (with labels).
// The rows are locked (FOR UPDATE SKIP LOCKED, ignored by sqlite) and the status is re-checked on update,
// so concurrent cluster instances never fail (and notify about) the same task twice.
// finished_at is set to the last sign of life of the task (its last update, or the client's last heartbeat
// if useClientLastSeen is set), not to the cleanup time, so the downtime of a crashed instance is not counted.
// UPDATE ... RETURNING is avoided here, as the sqlite driver fails with
// "bad parameter or other API misuse: not an error (21)" on it
func (r *Task) failActiveTasks(useClientLastSeen bool, clientCondition string, args ...any) ([]model.Task, error) {
	var tasks []model.Task
	err := r.DB.Transaction(func(tx *gorm.DB) error {
		var active []model.Task
		if err := tx.Model(&model.Task{}).
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Select("id", "client_identifier", "started_at", "updated_at").
			Where("status IN ?", activeStatuses).
			Where(clientCondition, args...).
			Find(&active).Error; err != nil {
			return err
		}
		if len(active) == 0 {
			return nil
		}

		lastSeen := map[string]int64{}
		if useClientLastSeen {
			var clients []model.Client
			if err := tx.Model(&model.Client{}).Select("identifier", "last_seen").Find(&clients).Error; err != nil {
				return err
			}
			for _, c := range clients {
				lastSeen[c.Identifier] = c.LastSeen
			}
		}

		now := time.Now().UnixMilli()
		ids := make([]uint, len(active))
		for i, t := range active {
			ids[i] = t.ID
			if err := tx.Model(&model.Task{}).Where("id = ? AND status IN ?", t.ID, activeStatuses).Updates(map[string]any{
				"status":      dto.DoneError,
				"error":       "client disconnected during execution",
				"finished_at": lastSignOfLife(t, lastSeen[t.ClientIdentifier], now),
				"remaining":   -1,
				"progress":    100,
			}).Error; err != nil {
				return err
			}
		}

		return tx.Preload("Labels").Where("id IN ?", ids).Find(&tasks).Error
	})

	return tasks, err
}

// lastSignOfLife returns the latest of the task's last update and the client's last heartbeat,
// bounded by the task's start and now
func lastSignOfLife(t model.Task, clientLastSeen int64, now int64) int64 {
	last := max(t.UpdatedAt, clientLastSeen)
	if last > now || last == 0 {
		last = now
	}
	if t.StartedAt > 0 && last < t.StartedAt {
		last = t.StartedAt
	}
	return last
}

// BatchTimes returns the creation time of the first task and the finish time of the last task of a batch
func (r *Task) BatchTimes(uuid string) (createdAt int64, finishedAt int64, err error) {
	var row struct {
		CreatedAt  int64
		FinishedAt int64
	}
	err = r.DB.Model(&model.Task{}).
		Select("MIN(created_at) AS created_at, MAX(finished_at) AS finished_at").
		Where("batch = ?", uuid).
		Scan(&row).Error
	return row.CreatedAt, row.FinishedAt, err
}

// CountUnfinishedByBatch counts the tasks of a batch that have not reached their final state.
// A failed task that will be retried (retried < retries) is not final.
func (r *Task) CountUnfinishedByBatch(uuid string) (int64, error) {
	var count int64
	db := r.DB.Model(&model.Task{}).
		Where("batch = ?", uuid).
		Where("status NOT IN (?) OR (status = ? AND retried < retries)", []dto.TaskStatus{dto.DoneSuccessful, dto.DoneError, dto.DoneCanceled}, dto.DoneError).
		Count(&count)
	return count, db.Error
}

/**
 * Processing related methods
 */

func (r *Task) NextQueued(amount int, clientLabels dto.Labels) (*[]model.Task, error) {
	var tasks []model.Task

	err := r.DB.Transaction(func(tx *gorm.DB) error {
		whereSQL, whereArgs := buildLabelFilterSQL(clientLabels)

		sub := tx.Model(&model.Task{}).
			Select("tasks.id").
			Where("tasks.status = ?", dto.Queued).
			Where(whereSQL, whereArgs...).
			Order("tasks.priority DESC, tasks.created_at ASC").
			Limit(amount).
			// lock the selected rows so concurrent instances (cluster) skip them instead of claiming the same tasks
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})

		if err := tx.Preload("Labels").
			Where("tasks.id IN (?)", sub).
			Order("tasks.priority DESC, tasks.created_at ASC").
			Find(&tasks).Error; err != nil {
			return err
		}

		if len(tasks) == 0 {
			return gorm.ErrRecordNotFound
		}

		ids := make([]uint, len(tasks))
		for i, t := range tasks {
			ids[i] = t.ID
		}

		if err := tx.Model(&model.Task{}).
			Where("id IN ? AND status = ?", ids, dto.Queued). // never claim a task that is no longer queued
			Update("status", dto.Running).Error; err != nil {
			return err
		}

		return nil
	})

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}

	return &tasks, err
}

// buildLabelFilterSQL generates the SQL WHERE clause and args for filtering
// queued tasks by client labels, respecting wildcard labels stored in the DB.
//
// Uses EXISTS/NOT EXISTS against task_labels/labels instead of a LEFT JOIN so
// the outer query never produces duplicate rows per task (a JOIN + DISTINCT
// combined with ORDER BY on non-selected columns is rejected by postgres).
//
// Rules:
// - If clientLabels is empty → only unlabeled tasks are eligible
// - If task has no labels → always eligible
// - If both have labels → must match at least one pattern (clientLabel LIKE REPLACE(l.value, '*', '%'))
func buildLabelFilterSQL(clientLabels dto.Labels) (string, []any) {
	noLabels := "NOT EXISTS (SELECT 1 FROM task_labels tl WHERE tl.task_id = tasks.id)"

	if len(clientLabels) == 0 {
		return noLabels, nil
	}

	// Build "clientLabel LIKE REPLACE(l.value, '*', '%')" for each
	labelConds := make([]string, len(clientLabels))
	args := make([]any, len(clientLabels))

	for i, lbl := range clientLabels {
		labelConds[i] = "? LIKE REPLACE(l.value, '*', '%')"
		args[i] = lbl
	}

	matchesLabel := fmt.Sprintf(`EXISTS (
		SELECT 1 FROM task_labels tl
		JOIN labels l ON l.id = tl.label_id
		WHERE tl.task_id = tasks.id AND (%s)
	)`, strings.Join(labelConds, " OR "))

	sql := fmt.Sprintf("(%s OR %s)", noLabels, matchesLabel)

	return sql, args
}

/**
 * Stats (telemetry) related methods
 */

func (r *Task) CountAllBySource(source string) (int64, error) {
	var count int64
	db := r.DB.Model(&model.Task{}).Where("source = ?", source).Count(&count)
	return count, db.Error
}

func (r *Task) CountByStatus(status dto.TaskStatus) (int64, error) {
	var count int64
	db := r.DB.Model(&model.Task{}).Where("status = ?", status).Count(&count)
	return count, db.Error
}
func (r *Task) CountDeletedByStatus(status dto.TaskStatus) (int64, error) {
	var count int64
	db := r.DB.Unscoped().Model(&model.Task{}).Where("status = ? AND deleted_at IS NOT NULL", status).Count(&count)
	return count, db.Error
}

func (r *Task) CountDeleted() (int64, error) {
	var count int64
	db := r.DB.Unscoped().Model(&model.Task{}).Where("deleted_at IS NOT NULL").Count(&count)
	return count, db.Error
}
