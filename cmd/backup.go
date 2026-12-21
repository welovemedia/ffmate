package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/yosev/debugo"
	"gorm.io/gorm"
	"goyave.dev/goyave/v5"

	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
	_ "goyave.dev/goyave/v5/database/dialect/postgres"
)

// stdio is the path argument to export to stdout / restore from stdin
const stdio = "-"

var backupCmd = &cobra.Command{
	Use:   "backup",
	Short: "export or restore a backup of the database",
	Long: "Export or restore a backup of the database (sqlite or postgres).\n" +
		"A backup contains tasks, presets, watchfolders, webhooks, webhook executions and api keys.\n" +
		"Clients referenced by the exported tasks are exported along with the tasks.",
}

var backupExportCmd = &cobra.Command{
	Use:   "export <path>",
	Short: "export a backup to the given path ('-' for stdout)",
	Example: "  ffmate backup export backup.json\n" +
		"  ffmate backup export backup.json --include presets,watchfolders,webhooks\n" +
		"  ffmate backup export - | gzip > backup.json.gz",
	Args: cobra.ExactArgs(1),
	RunE: backupExport,
}

var backupRestoreCmd = &cobra.Command{
	Use:   "restore <path>",
	Short: "restore a backup from the given path ('-' for stdin)",
	Long: "Restore all sections contained in a backup. Existing records with the same uuid are overwritten,\n" +
		"sections not contained in the backup are left untouched. The restore runs in a single transaction.\n" +
		"Clients are only created if they do not exist yet and are restored as offline.\n" +
		"Stop all ffmate instances using the database before restoring.",
	Example: "  ffmate backup restore backup.json\n" +
		"  gunzip -c backup.json.gz | ffmate backup restore -",
	Args: cobra.ExactArgs(1),
	RunE: backupRestore,
}

func init() {
	rootCmd.AddCommand(backupCmd)
	backupCmd.AddCommand(backupExportCmd)
	backupCmd.AddCommand(backupRestoreCmd)

	// not bound to viper, as the key 'database' is bound to the server command flag already
	backupCmd.PersistentFlags().String("database", defaultDatabase(), "the path to the database")

	sections := make([]string, len(dto.BackupSections))
	for i, section := range dto.BackupSections {
		sections[i] = string(section)
	}
	backupExportCmd.Flags().StringSlice("include", []string{}, fmt.Sprintf("comma-separated sections to export %v (default all)", sections))
}

func backupExport(cmd *cobra.Command, args []string) error {
	include, _ := cmd.Flags().GetStringSlice("include")
	sections, err := dto.ParseBackupSections(include)
	if err != nil {
		return err
	}

	output := args[0]
	checkOutput := func(database string) error { return checkOutputPath(output, database) }
	err = withBackupRepository(cmd, true, checkOutput, func(r *repository.Backup) error {
		return writeBackup(output, func(w io.Writer) error {
			return r.Export(w, sections, viper.GetString("app.version"), time.Now().UnixMilli())
		})
	})
	if err != nil {
		return err
	}

	debug.Log.Info("exported backup (sections: %v)", sections)
	return nil
}

func backupRestore(cmd *cobra.Command, args []string) error {
	backup, err := readBackup(args[0])
	if err != nil {
		return err
	}

	var result *dto.BackupRestoreResult
	err = withBackupRepository(cmd, false, nil, func(r *repository.Backup) error {
		result, err = r.Restore(backup)
		return err
	})
	if err != nil {
		return err
	}

	debug.Log.Info("restored backup (version: %s, %+v)", backup.Version, *result)
	return nil
}

// withBackupRepository connects to the database given by the --database flag, migrates it and calls fn.
// If mustExist is set, a sqlite database must exist already (instead of creating an empty one).
// check (optional) is called with the resolved database before connecting to it.
func withBackupRepository(cmd *cobra.Command, mustExist bool, check func(database string) error, fn func(r *repository.Backup) error) error {
	return withDatabase(cmd, mustExist, check, func(db *gorm.DB) error { return fn(&repository.Backup{DB: db}) })
}

// withDatabase connects to the database given by the --database flag, migrates it and calls fn.
// If mustExist is set, a sqlite database must exist already (instead of creating an empty one).
// check (optional) is called with the resolved database before connecting to it.
func withDatabase(cmd *cobra.Command, mustExist bool, check func(database string) error, fn func(db *gorm.DB) error) error {
	cmd.SilenceUsage = true
	debugo.SetNamespace(viper.GetString("debug"))

	database, _ := cmd.Flags().GetString("database")
	database, err := resolveDatabase(database)
	if err != nil {
		return err
	}
	if mustExist && isSQLite(database) {
		if _, err := os.Stat(database); err != nil {
			return fmt.Errorf("database not found (path: %s): %w", database, err)
		}
	}
	if check != nil {
		if err := check(database); err != nil {
			return err
		}
	}
	viper.Set("database", database)

	server, err := goyave.New(goyave.Options{Config: setupGoyaveConfig()})
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer func() { _ = server.CloseDB() }()

	migrateDatabase(server.DB())
	return fn(server.DB())
}

// migrateDatabase creates / updates all tables, the same way the server does on startup
func migrateDatabase(db *gorm.DB) {
	(&repository.Preset{DB: db}).Setup()
	(&repository.Webhook{DB: db}).Setup()
	(&repository.WebhookExecution{DB: db}).Setup()
	(&repository.Watchfolder{DB: db}).Setup()
	(&repository.Task{DB: db}).Setup()
	(&repository.Settings{DB: db}).Setup()
	(&repository.Client{DB: db}).Setup()
	(&repository.APIKey{DB: db}).Setup()
}

// sqliteFileSuffixes are the suffixes of the database file itself and of the files sqlite keeps next to it
var sqliteFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

// checkOutputPath rejects an export path that points to the sqlite database (or one of its sidecar files),
// as the export would replace the database with the backup. Symlinks and hard links are detected as well.
func checkOutputPath(output string, database string) error {
	if output == stdio || !isSQLite(database) {
		return nil
	}

	err := fmt.Errorf("the backup path must not be the database or one of its files (path: %s, database: %s)", output, database)
	outputPath := canonicalPath(output)
	databasePath := canonicalPath(database)
	outputInfo, outputErr := os.Stat(output)
	for _, suffix := range sqliteFileSuffixes {
		if outputPath == databasePath+suffix {
			return err
		}
		if outputErr != nil {
			continue
		}
		// hard links and paths differing in case on case insensitive file systems
		if info, statErr := os.Stat(database + suffix); statErr == nil && os.SameFile(outputInfo, info) {
			return err
		}
	}
	return nil
}

// canonicalPath returns the absolute path with all symlinks resolved, for a file that does not exist (yet)
// the symlinks of its folder are resolved
func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(dir, filepath.Base(abs))
	}
	return abs
}

// writeBackup calls write with path (or stdout) as destination. A file is written to a temporary file first
// and renamed afterwards, so a failed export never leaves a partial backup behind.
func writeBackup(path string, write func(w io.Writer) error) error {
	if path == stdio {
		return write(os.Stdout)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create backup file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write backup file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write backup file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("failed to write backup file: %w", err)
	}
	return nil
}

var errInvalidBackup = errors.New("not a valid ffmate backup")

// readBackup reads a backup from path (or stdin)
func readBackup(path string) (*model.Backup, error) {
	var reader io.Reader = os.Stdin
	if path != stdio {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("failed to open backup file: %w", err)
		}
		defer func() { _ = file.Close() }()
		reader = file
	}

	var backup model.Backup
	if err := json.NewDecoder(reader).Decode(&backup); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidBackup, err)
	}
	if backup.Version == "" {
		return nil, fmt.Errorf("%w: missing version", errInvalidBackup)
	}
	return &backup, nil
}
