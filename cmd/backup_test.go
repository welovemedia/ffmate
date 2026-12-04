package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

// runBackup executes 'ffmate backup ...', flags of previous runs are reset
func runBackup(args ...string) error {
	include := backupExportCmd.Flags().Lookup("include")
	_ = include.Value.(pflag.SliceValue).Replace([]string{})
	include.Changed = false

	viper.Set("app.name", "ffmate")
	viper.Set("app.version", "test-1.0.0")
	rootCmd.SetArgs(append([]string{"backup"}, args...))
	return rootCmd.Execute()
}

func writeJSON(t *testing.T, path string, v any) {
	b, err := json.Marshal(v)
	assert.NoError(t, err)
	assert.NoError(t, os.WriteFile(path, b, 0o600))
}

func readBackupFile(t *testing.T, path string) (*model.Backup, map[string]any) {
	b, err := os.ReadFile(path)
	assert.NoError(t, err)
	var backup model.Backup
	assert.NoError(t, json.Unmarshal(b, &backup))
	var raw map[string]any
	assert.NoError(t, json.Unmarshal(b, &raw))
	return &backup, raw
}

func TestBackupExportRestore(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.sqlite")
	target := filepath.Join(dir, "target.sqlite")

	// seed the source database by restoring a hand written backup
	seed := filepath.Join(dir, "seed.json")
	writeJSON(t, seed, &model.Backup{
		Version: "seed",
		Presets: []model.Preset{{UUID: "preset-1", Name: "preset", Labels: []model.Label{{Value: "a"}}}},
		Tasks:   []model.Task{{UUID: "task-1", Name: "task", Status: dto.Queued, ClientIdentifier: "client-a", CreatedAt: 1, UpdatedAt: 2}},
		Webhooks: []model.Webhook{
			{UUID: "webhook-1", Event: dto.TaskCreated, URL: "https://example.com"},
		},
	})
	assert.NoError(t, runBackup("restore", seed, "--database", source))

	// export everything and restore it into a new database
	export := filepath.Join(dir, "backup.json")
	assert.NoError(t, runBackup("export", export, "--database", source))
	backup, raw := readBackupFile(t, export)
	assert.Equal(t, "test-1.0.0", backup.Version)
	assert.NotZero(t, backup.CreatedAt)
	for _, section := range dto.BackupSections {
		assert.Contains(t, raw, string(section))
	}

	assert.NoError(t, runBackup("restore", export, "--database", target))

	roundTrip := filepath.Join(dir, "roundtrip.json")
	assert.NoError(t, runBackup("export", roundTrip, "--database", target))
	restored, _ := readBackupFile(t, roundTrip)
	assert.Equal(t, backup.Presets, restored.Presets)
	assert.Equal(t, backup.Tasks, restored.Tasks)
	assert.Equal(t, backup.Webhooks, restored.Webhooks)

	// partial export
	partial := filepath.Join(dir, "partial.json")
	assert.NoError(t, runBackup("export", partial, "--database", source, "--include", "presets,webhooks"))
	_, raw = readBackupFile(t, partial)
	assert.Contains(t, raw, "presets")
	assert.Contains(t, raw, "webhooks")
	assert.NotContains(t, raw, "tasks")
	assert.NotContains(t, raw, "apiKeys")

	// no temporary files are left behind
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		assert.NotContains(t, entry.Name(), ".tmp")
	}
}

func TestBackupErrors(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "db.sqlite")
	missing := filepath.Join(dir, "missing.sqlite")
	invalid := filepath.Join(dir, "invalid.json")
	writeJSON(t, invalid, map[string]any{"presets": []any{}})

	assert.Error(t, runBackup("export"), "path is mandatory")
	assert.Error(t, runBackup("restore"), "path is mandatory")
	assert.Error(t, runBackup("export", filepath.Join(dir, "b.json"), "--database", missing), "missing database")
	assert.NoFileExists(t, missing, "export does not create a database")
	assert.Error(t, runBackup("export", filepath.Join(dir, "b.json"), "--database", database, "--include", "settings"), "unknown section")
	assert.Error(t, runBackup("export", filepath.Join(dir, "b.json"), "--database", database, "--include", "clients"), "clients cannot be selected")
	assert.Error(t, runBackup("restore", filepath.Join(dir, "missing.json"), "--database", database), "missing backup file")
	assert.Error(t, runBackup("restore", invalid, "--database", database), "backup without version")
}

func TestBackupExportRejectsDatabasePath(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "db.sqlite")
	seed := filepath.Join(dir, "seed.json")
	writeJSON(t, seed, &model.Backup{Version: "seed", Presets: []model.Preset{{UUID: "preset-1", Name: "preset"}}})
	assert.NoError(t, runBackup("restore", seed, "--database", database))

	symlink := filepath.Join(dir, "link.sqlite")
	assert.NoError(t, os.Symlink(database, symlink))
	hardlink := filepath.Join(dir, "hardlink.sqlite")
	assert.NoError(t, os.Link(database, hardlink))
	t.Chdir(dir)

	for name, output := range map[string]string{
		"same path":     database,
		"relative path": "./db.sqlite",
		"unclean path":  filepath.Join(dir, "sub", "..", "db.sqlite"),
		"symlink":       symlink,
		"hard link":     hardlink,
		"wal file":      database + "-wal",
		"shm file":      database + "-shm",
		"journal file":  database + "-journal",
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorContains(t, runBackup("export", output, "--database", database), "must not be the database")
		})
	}

	// the database is untouched and still readable
	header := make([]byte, 16)
	file, err := os.Open(database)
	assert.NoError(t, err)
	_, err = file.Read(header)
	assert.NoError(t, err)
	_ = file.Close()
	assert.Equal(t, "SQLite format 3\x00", string(header))

	backup := filepath.Join(dir, "backup.json")
	assert.NoError(t, runBackup("export", backup, "--database", database))
	restored, _ := readBackupFile(t, backup)
	assert.Len(t, restored.Presets, 1)

	// other files next to the database are fine
	assert.NoError(t, runBackup("export", database+".json", "--database", database))
}
