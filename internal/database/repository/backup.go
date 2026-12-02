package repository

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// batch sizes of export / restore, small enough to stay below the bind variable limits of sqlite and postgres
var (
	exportBatchSize  = 500
	restoreBatchSize = 500
)

type Backup struct {
	DB *gorm.DB
}

// Export streams all (non deleted) records of the given sections as a backup (see model.Backup) to w.
// Records are read in batches of exportBatchSize, so the memory usage does not grow with the amount of records.
// All sections are read within a single (on postgres: repeatable read) transaction, so the backup is consistent.
func (r *Backup) Export(w io.Writer, sections []dto.BackupSection, version string, createdAt int64) error {
	bw := bufio.NewWriter(w)
	jw := &jsonWriter{w: bw}

	err := r.DB.Transaction(func(tx *gorm.DB) error {
		jw.raw(`{"version":`)
		jw.value(version)
		jw.raw(`,"createdAt":`)
		jw.value(createdAt)

		for _, section := range sections {
			var err error
			switch section {
			case dto.BackupTasks:
				err = exportSection[model.Task](tx, jw, section, true)
				if err == nil {
					// tasks reference their client, so the referenced clients are exported along with the tasks
					referenced := tx.Model(&model.Task{}).Distinct("client_identifier").Where("deleted_at IS NULL")
					err = exportSection[model.Client](tx.Where("identifier IN (?)", referenced), jw, dto.BackupClients, true)
				}
			case dto.BackupPresets:
				err = exportSection[model.Preset](tx, jw, section, true)
			case dto.BackupWatchfolders:
				err = exportSection[model.Watchfolder](tx, jw, section, true)
			case dto.BackupWebhooks:
				err = exportSection[model.Webhook](tx, jw, section, false)
			case dto.BackupWebhookExecutions:
				err = exportSection[model.WebhookExecution](tx, jw, section, false)
			case dto.BackupAPIKeys:
				err = exportSection[model.APIKey](tx, jw, section, false)
			default:
				err = fmt.Errorf("unknown backup section '%s'", section)
			}
			if err != nil {
				return err
			}
		}

		jw.raw("}\n")
		return jw.err
	}, snapshotOptions(r.DB)...)
	if err != nil {
		return err
	}
	return bw.Flush()
}

// snapshotOptions returns the transaction options for a consistent read across multiple statements.
// Postgres defaults to read committed (every statement sees the latest data), sqlite transactions are serializable.
func snapshotOptions(db *gorm.DB) []*sql.TxOptions {
	if db.Name() == "postgres" {
		return []*sql.TxOptions{{Isolation: sql.LevelRepeatableRead, ReadOnly: true}}
	}
	return nil
}

// exportSection writes all records of type T matching tx (ordered by primary key) as section to w
func exportSection[T any](tx *gorm.DB, w *jsonWriter, section dto.BackupSection, withLabels bool) error {
	if withLabels {
		tx = tx.Preload("Labels")
	}

	w.raw(",")
	w.value(section)
	w.raw(":[")

	var batch []T
	first := true
	err := tx.FindInBatches(&batch, exportBatchSize, func(_ *gorm.DB, _ int) error {
		for i := range batch {
			if !first {
				w.raw(",")
			}
			first = false
			w.value(&batch[i])
		}
		return w.err
	}).Error
	if err != nil {
		return err
	}

	w.raw("]")
	return w.err
}

// jsonWriter writes json to w and keeps the first error, so writes can be chained without checking each one
type jsonWriter struct {
	w   io.Writer
	err error
}

func (j *jsonWriter) raw(s string) {
	if j.err == nil {
		_, j.err = io.WriteString(j.w, s)
	}
}

func (j *jsonWriter) value(v any) {
	if j.err != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		j.err = err
		return
	}
	_, j.err = j.w.Write(b)
}

// Restore writes all records of the backup within a single transaction.
// Records are matched by their uuid: existing records (including soft deleted ones) are overwritten, others are created.
// Records are written in batches of restoreBatchSize, so the amount of statements does not grow per record.
func (r *Backup) Restore(backup *model.Backup) (*dto.BackupRestoreResult, error) {
	result := &dto.BackupRestoreResult{}
	err := r.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		if result.Clients, err = restoreClients(tx, backup.Clients); err != nil {
			return fmt.Errorf("failed to restore clients: %w", err)
		}
		if result.Presets, err = restoreRecords(tx, backup.Presets, presetAccess); err != nil {
			return fmt.Errorf("failed to restore presets: %w", err)
		}
		if result.Webhooks, err = restoreRecords(tx, backup.Webhooks, webhookAccess); err != nil {
			return fmt.Errorf("failed to restore webhooks: %w", err)
		}
		if result.WebhookExecutions, err = restoreRecords(tx, backup.WebhookExecutions, webhookExecutionAccess); err != nil {
			return fmt.Errorf("failed to restore webhook executions: %w", err)
		}
		if result.Watchfolders, err = restoreRecords(tx, backup.Watchfolders, watchfolderAccess); err != nil {
			return fmt.Errorf("failed to restore watchfolders: %w", err)
		}
		if result.APIKeys, err = restoreRecords(tx, backup.APIKeys, apiKeyAccess); err != nil {
			return fmt.Errorf("failed to restore api keys: %w", err)
		}
		if err = restoreTaskClients(tx, backup.Tasks); err != nil {
			return fmt.Errorf("failed to restore tasks: %w", err)
		}
		if result.Tasks, err = restoreRecords(tx, backup.Tasks, taskAccess); err != nil {
			return fmt.Errorf("failed to restore tasks: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// restoreClients creates all clients of the backup that do not exist yet and returns the amount of created clients.
// Existing clients are kept as they are, their info is maintained by the instance itself at runtime.
// Restored clients are offline, as no instance belongs to them at the time of the restore.
func restoreClients(tx *gorm.DB, clients []model.Client) (int, error) {
	if len(clients) == 0 {
		return 0, nil
	}

	var existing []string
	if err := tx.Model(&model.Client{}).Pluck("identifier", &existing).Error; err != nil {
		return 0, err
	}

	offline := time.Now().Add(-ClientOfflineAfter).UnixMilli() - 1
	restored := 0
	for i := range clients {
		client := &clients[i]
		if client.Identifier == "" {
			return 0, errors.New("client without identifier")
		}
		if slices.Contains(existing, client.Identifier) {
			continue
		}

		client.Session = ""
		client.LastSeen = min(client.LastSeen, offline)
		if err := tx.Omit(clause.Associations).Create(client).Error; err != nil {
			return 0, err
		}
		if err := restoreLabels(tx, client, client.Labels); err != nil {
			return 0, err
		}
		existing = append(existing, client.Identifier)
		restored++
	}
	return restored, nil
}

// restoreTaskClients prepares the tasks of a backup for the clients in the database (after clients were restored):
//   - tasks reference their client by a foreign key, so a placeholder client (offline, never seen) is created
//     for clients that are not part of the database, it is replaced by the real client info as soon as an
//     instance with that identifier starts
//   - active tasks can only finish if their client is online, all others are failed
func restoreTaskClients(tx *gorm.DB, tasks []model.Task) error {
	if len(tasks) == 0 {
		return nil
	}

	var clients []model.Client
	if err := tx.Select("identifier", "last_seen").Find(&clients).Error; err != nil {
		return err
	}
	online := time.Now().Add(-ClientOfflineAfter).UnixMilli()
	isOnline := make(map[string]bool, len(clients))
	for _, client := range clients {
		isOnline[client.Identifier] = client.LastSeen >= online
	}

	var missing []model.Client
	for i := range tasks {
		task := &tasks[i]
		if task.ClientIdentifier == "" {
			continue
		}
		online, exists := isOnline[task.ClientIdentifier]
		if !exists {
			missing = append(missing, model.Client{Identifier: task.ClientIdentifier})
			isOnline[task.ClientIdentifier] = false
		}
		if !online && slices.Contains(activeStatuses, task.Status) {
			task.Status = dto.DoneError
			task.Error = "client not available after restore"
			task.FinishedAt = time.Now().UnixMilli()
			task.Remaining = -1
			task.Progress = 100
		}
	}

	if len(missing) == 0 {
		return nil
	}
	return tx.Omit(clause.Associations).Create(&missing).Error
}

// restoreAccess provides access to the fields of a record that are required to restore it
type restoreAccess[T any] struct {
	uuid  func(*T) string
	id    func(*T) uint
	setID func(*T, uint)
	// labels returns the labels of a record, nil for records without labels
	labels func(*T) []model.Label
	// labelTable is the many2many join table of the labels and labelColumn its column referencing the record
	labelTable  string
	labelColumn string
}

var (
	taskAccess = restoreAccess[model.Task]{
		uuid:        func(m *model.Task) string { return m.UUID },
		id:          func(m *model.Task) uint { return m.ID },
		setID:       func(m *model.Task, id uint) { m.ID = id },
		labels:      func(m *model.Task) []model.Label { return m.Labels },
		labelTable:  "task_labels",
		labelColumn: "task_id",
	}
	presetAccess = restoreAccess[model.Preset]{
		uuid:        func(m *model.Preset) string { return m.UUID },
		id:          func(m *model.Preset) uint { return m.ID },
		setID:       func(m *model.Preset, id uint) { m.ID = id },
		labels:      func(m *model.Preset) []model.Label { return m.Labels },
		labelTable:  "preset_labels",
		labelColumn: "preset_id",
	}
	watchfolderAccess = restoreAccess[model.Watchfolder]{
		uuid:        func(m *model.Watchfolder) string { return m.UUID },
		id:          func(m *model.Watchfolder) uint { return m.ID },
		setID:       func(m *model.Watchfolder, id uint) { m.ID = id },
		labels:      func(m *model.Watchfolder) []model.Label { return m.Labels },
		labelTable:  "watchfolder_labels",
		labelColumn: "watchfolder_id",
	}
	webhookAccess = restoreAccess[model.Webhook]{
		uuid:  func(m *model.Webhook) string { return m.UUID },
		id:    func(m *model.Webhook) uint { return m.ID },
		setID: func(m *model.Webhook, id uint) { m.ID = id },
	}
	webhookExecutionAccess = restoreAccess[model.WebhookExecution]{
		uuid:  func(m *model.WebhookExecution) string { return m.UUID },
		id:    func(m *model.WebhookExecution) uint { return m.ID },
		setID: func(m *model.WebhookExecution, id uint) { m.ID = id },
	}
	apiKeyAccess = restoreAccess[model.APIKey]{
		uuid:  func(m *model.APIKey) string { return m.UUID },
		id:    func(m *model.APIKey) uint { return m.ID },
		setID: func(m *model.APIKey, id uint) { m.ID = id },
	}
)

var errMissingUUID = errors.New("record without uuid")

// restoreRecords upserts the given records by their uuid in batches and returns the amount of restored records.
// If the backup contains a uuid multiple times, the last record wins.
func restoreRecords[T any](tx *gorm.DB, records []T, access restoreAccess[T]) (int, error) {
	restored := 0
	for start := 0; start < len(records); start += restoreBatchSize {
		n, err := restoreBatch(tx, records[start:min(start+restoreBatchSize, len(records))], access)
		if err != nil {
			return 0, err
		}
		restored += n
	}
	return restored, nil
}

// restoreBatch upserts a batch of records with a constant amount of statements:
// Ids are database internal and not part of a backup. Existing records (matched by uuid, including soft deleted ones)
// are deleted and inserted again with their id, all others are inserted with a new id. Timestamps are restored as they are.
func restoreBatch[T any](tx *gorm.DB, batch []T, access restoreAccess[T]) (int, error) {
	// unique uuids of the batch (in order), the last record of a uuid wins
	index := make(map[string]int, len(batch))
	uuids := make([]string, 0, len(batch))
	for i := range batch {
		uuid := access.uuid(&batch[i])
		if uuid == "" {
			return 0, errMissingUUID
		}
		if _, ok := index[uuid]; !ok {
			uuids = append(uuids, uuid)
		}
		index[uuid] = i
	}

	var existing []struct {
		UUID string
		ID   uint
	}
	if err := tx.Unscoped().Model(new(T)).Select("id", "uuid").Where("uuid IN ?", uuids).Order("id").Find(&existing).Error; err != nil {
		return 0, err
	}
	idByUUID := make(map[string]uint, len(existing))
	for _, e := range existing {
		if _, ok := idByUUID[e.UUID]; !ok {
			idByUUID[e.UUID] = e.ID
		}
	}

	var replaced, created []T
	var replacedIDs []uint
	for _, uuid := range uuids {
		record := batch[index[uuid]]
		if id, ok := idByUUID[uuid]; ok {
			access.setID(&record, id)
			replaced = append(replaced, record)
			replacedIDs = append(replacedIDs, id)
		} else {
			access.setID(&record, 0)
			created = append(created, record)
		}
	}

	if len(replaced) > 0 {
		if access.labelTable != "" {
			if err := tx.Exec("DELETE FROM "+access.labelTable+" WHERE "+access.labelColumn+" IN ?", replacedIDs).Error; err != nil {
				return 0, err
			}
		}
		if err := tx.Unscoped().Where("id IN ?", replacedIDs).Delete(new(T)).Error; err != nil {
			return 0, err
		}
		if err := tx.Omit(clause.Associations).Create(&replaced).Error; err != nil {
			return 0, err
		}
	}
	if len(created) > 0 {
		if err := tx.Omit(clause.Associations).Create(&created).Error; err != nil {
			return 0, err
		}
	}

	if access.labels != nil {
		if err := restoreBatchLabels(tx, append(replaced, created...), access); err != nil {
			return 0, err
		}
	}
	return len(uuids), nil
}

// restoreBatchLabels creates the labels of the given (inserted) records and links them
func restoreBatchLabels[T any](tx *gorm.DB, records []T, access restoreAccess[T]) error {
	var labels []model.Label
	for i := range records {
		for _, label := range access.labels(&records[i]) {
			if !slices.ContainsFunc(labels, func(l model.Label) bool { return l.Value == label.Value }) {
				labels = append(labels, model.Label{Value: label.Value})
			}
		}
	}
	if len(labels) == 0 {
		return nil
	}
	if err := upsertLabels(tx, labels); err != nil {
		return err
	}
	labelIDs := make(map[string]uint, len(labels))
	for _, label := range labels {
		labelIDs[label.Value] = label.ID
	}

	var rows []map[string]any
	for i := range records {
		linked := map[uint]bool{}
		for _, label := range access.labels(&records[i]) {
			labelID := labelIDs[label.Value]
			if linked[labelID] {
				continue
			}
			linked[labelID] = true
			rows = append(rows, map[string]any{access.labelColumn: access.id(&records[i]), "label_id": labelID})
		}
	}
	return tx.Table(access.labelTable).CreateInBatches(rows, restoreBatchSize).Error
}

// restoreLabels replaces the labels of the given record (one by one, for small tables only)
func restoreLabels(tx *gorm.DB, record any, labels []model.Label) error {
	if len(labels) == 0 {
		return tx.Model(record).Association("Labels").Clear()
	}
	if err := upsertLabels(tx, labels); err != nil {
		return err
	}
	return tx.Model(record).Association("Labels").Replace(labels)
}
