package repository

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

// pruneBatchSize is the number of records removed per statement
const pruneBatchSize = 500

// PruneOptions select the records to remove
type PruneOptions struct {
	// Before only selects records deleted (or, with All, finished / created) before this time; zero selects all
	Before time.Time
	// All selects records that are not deleted as well: finished tasks and all webhook executions.
	// Presets, watchfolders and webhooks are configuration: only deleted ones are ever pruned.
	All bool
	// DryRun only counts the records
	DryRun bool
}

// Prune permanently removes records: those deleted through the api (which are only marked as deleted) and,
// optionally, finished tasks and webhook executions
type Prune struct {
	DB *gorm.DB
}

// Tasks removes deleted tasks and, with [PruneOptions.All], finished ones (a failed task that will still be
// retried is not finished). Active and queued tasks are never removed.
func (r *Prune) Tasks(opts PruneOptions) (int64, error) {
	query := func(tx *gorm.DB) *gorm.DB {
		tx = tx.Unscoped().Model(&model.Task{})
		deleted := r.DB.Where("deleted_at IS NOT NULL")
		if !opts.Before.IsZero() {
			deleted = deleted.Where("deleted_at < ?", opts.Before)
		}
		if !opts.All {
			return tx.Where(deleted)
		}
		finished := r.DB.Where("status IN ?", []dto.TaskStatus{dto.DoneSuccessful, dto.DoneCanceled}).
			Or("status = ? AND retried >= retries", dto.DoneError)
		finished = r.DB.Where("deleted_at IS NULL").Where(finished)
		if !opts.Before.IsZero() {
			finished = finished.Where("updated_at < ?", opts.Before.UnixMilli())
		}
		return tx.Where(deleted).Or(finished)
	}
	return r.remove(query, opts.DryRun, &model.Task{}, "task_labels", "task_id")
}

// WebhookExecutions removes deleted webhook executions (the logs of webhook deliveries) and, with
// [PruneOptions.All], all of them
func (r *Prune) WebhookExecutions(opts PruneOptions) (int64, error) {
	query := func(tx *gorm.DB) *gorm.DB {
		tx = tx.Unscoped().Model(&model.WebhookExecution{})
		if !opts.All {
			tx = tx.Where("deleted_at IS NOT NULL")
			if !opts.Before.IsZero() {
				tx = tx.Where("deleted_at < ?", opts.Before)
			}
			return tx
		}
		if !opts.Before.IsZero() {
			// deleted ones by the time of their deletion, the others by the time of the delivery
			tx = tx.Where(r.DB.Where("deleted_at IS NOT NULL AND deleted_at < ?", opts.Before).
				Or("deleted_at IS NULL AND created_at < ?", opts.Before))
		}
		return tx
	}
	return r.remove(query, opts.DryRun, &model.WebhookExecution{}, "", "")
}

// Presets removes deleted presets
func (r *Prune) Presets(opts PruneOptions) (int64, error) {
	return r.remove(r.deleted(&model.Preset{}, opts), opts.DryRun, &model.Preset{}, "preset_labels", "preset_id")
}

// Watchfolders removes deleted watchfolders
func (r *Prune) Watchfolders(opts PruneOptions) (int64, error) {
	return r.remove(r.deleted(&model.Watchfolder{}, opts), opts.DryRun, &model.Watchfolder{}, "watchfolder_labels", "watchfolder_id")
}

// Webhooks removes deleted webhooks
func (r *Prune) Webhooks(opts PruneOptions) (int64, error) {
	return r.remove(r.deleted(&model.Webhook{}, opts), opts.DryRun, &model.Webhook{}, "", "")
}

func (r *Prune) deleted(m any, opts PruneOptions) func(tx *gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		tx = tx.Unscoped().Model(m).Where("deleted_at IS NOT NULL")
		if !opts.Before.IsZero() {
			tx = tx.Where("deleted_at < ?", opts.Before)
		}
		return tx
	}
}

// remove deletes the records selected by query in batches, together with their rows in the join table
// (labels) if any. Each batch is a transaction of its own, so a large prune does not lock the database for long.
func (r *Prune) remove(query func(tx *gorm.DB) *gorm.DB, dryRun bool, m any, joinTable string, joinColumn string) (int64, error) {
	if dryRun {
		var count int64
		err := query(r.DB.Session(&gorm.Session{NewDB: true})).Count(&count).Error
		return count, err
	}

	var removed int64
	for {
		var ids []uint
		if err := query(r.DB.Session(&gorm.Session{NewDB: true})).Order("id").Limit(pruneBatchSize).Pluck("id", &ids).Error; err != nil {
			return removed, err
		}
		if len(ids) == 0 {
			return removed, nil
		}
		var batch int64
		err := r.DB.Transaction(func(tx *gorm.DB) error {
			if joinTable != "" {
				if err := tx.Exec("DELETE FROM "+joinTable+" WHERE "+joinColumn+" IN ?", ids).Error; err != nil {
					return err
				}
			}
			result := tx.Unscoped().Where("id IN ?", ids).Delete(m)
			batch = result.RowsAffected
			return result.Error
		})
		if err != nil {
			return removed, err
		}
		removed += batch
		// nothing removed (eg. removed concurrently): stop instead of selecting the same records again
		if len(ids) < pruneBatchSize || batch == 0 {
			return removed, nil
		}
	}
}
