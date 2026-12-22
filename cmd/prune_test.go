package cmd

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

// runPrune executes 'ffmate prune ...' and returns its output, flags of previous runs are reset
func runPrune(args ...string) (string, error) {
	for _, name := range []string{"all", "dry-run", "older-than"} {
		flag := pruneCmd.Flags().Lookup(name)
		_ = flag.Value.Set(flag.DefValue)
		flag.Changed = false
	}
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	defer rootCmd.SetOut(nil)
	rootCmd.SetArgs(append([]string{"prune"}, args...))
	err := rootCmd.Execute()
	return out.String(), err
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "db.sqlite")
	seed := filepath.Join(dir, "seed.json")
	writeJSON(t, seed, &model.Backup{
		Version: "seed",
		Tasks: []model.Task{
			{UUID: "queued", Status: dto.Queued, ClientIdentifier: "client-a"},
			{UUID: "done", Status: dto.DoneSuccessful, ClientIdentifier: "client-a"},
		},
	})
	require.NoError(t, runBackup("restore", seed, "--database", database))

	out, err := runPrune("tasks", "--all", "--dry-run", "--database", database)
	require.NoError(t, err)
	assert.Equal(t, "tasks: 1 would be removed\n", out)

	out, err = runPrune("all", "--database", database)
	require.NoError(t, err)
	assert.Equal(t, "tasks: 0 removed\nwebhook-logs: 0 removed\npresets: 0 removed\nwatchfolders: 0 removed\nwebhooks: 0 removed\n", out, "nothing deleted")

	out, err = runPrune("tasks,webhook-logs", "tasks", "--all", "--database", database)
	require.NoError(t, err)
	assert.Equal(t, "tasks: 1 removed\nwebhook-logs: 0 removed\n", out)

	exported := filepath.Join(dir, "export.json")
	require.NoError(t, runBackup("export", exported, "--database", database))
	backup, _ := readBackupFile(t, exported)
	require.Len(t, backup.Tasks, 1)
	assert.Equal(t, "queued", backup.Tasks[0].UUID)

	_, err = runPrune("nope", "--database", database)
	assert.ErrorContains(t, err, `unknown kind "nope"`)
	_, err = runPrune("tasks", "--older-than", "soon", "--database", database)
	assert.ErrorContains(t, err, "invalid age")
	_, err = runPrune("tasks", "--database", filepath.Join(dir, "missing.sqlite"))
	assert.ErrorContains(t, err, "database not found")
}

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{"30d": 30 * 24 * time.Hour, "72h": 72 * time.Hour, "90m": 90 * time.Minute, "0d": 0} {
		got, err := parseAge(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "d", "-1d", "-5h", "3w", "106752d", "999999d"} {
		_, err := parseAge(in)
		assert.Error(t, err, in)
	}
}
