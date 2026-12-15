package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	runtimedebug "runtime/debug"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/welovemedia/ffmate/v2/internal"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/yosev/debugo"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/config"

	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
	_ "goyave.dev/goyave/v5/database/dialect/postgres"
)

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "start the server",
	Run:   server,
}

func init() {
	rootCmd.AddCommand(serverCmd)

	serverCmd.Flags().AddFlagSet(serverFlags())

	_ = viper.BindPFlag("ffmpeg", serverCmd.Flags().Lookup("ffmpeg"))
	_ = viper.BindPFlag("host", serverCmd.Flags().Lookup("host"))
	_ = viper.BindPFlag("port", serverCmd.Flags().Lookup("port"))
	_ = viper.BindPFlag("database", serverCmd.Flags().Lookup("database"))
	_ = viper.BindPFlag("maxConcurrentTasks", serverCmd.Flags().Lookup("max-concurrent-tasks"))
	_ = viper.BindPFlag("sendTelemetry", serverCmd.Flags().Lookup("send-telemetry"))
	_ = viper.BindPFlag("noUI", serverCmd.Flags().Lookup("no-ui"))
	_ = viper.BindPFlag("identifier", serverCmd.Flags().Lookup("identifier"))
	_ = viper.BindPFlag("labels", serverCmd.Flags().Lookup("labels"))
	_ = viper.BindPFlag("basicAuth", serverCmd.Flags().Lookup("basic-auth"))
	_ = viper.BindPFlag("service", serverCmd.Flags().Lookup("service"))
}

// serverFlags returns a new set of the server command flags
func serverFlags() *pflag.FlagSet {
	flags := pflag.NewFlagSet("server", pflag.ContinueOnError)
	flags.String("ffmpeg", "", "path to ffmpeg binary")
	flags.String("host", "0.0.0.0", "the host to bind to")
	flags.Uint("port", 3000, "the port to listen to")
	flags.String("database", defaultDatabase(), "the path to the database")
	flags.Uint("max-concurrent-tasks", 3, "define maximum concurrent running tasks")
	flags.Bool("send-telemetry", true, "enable sending anonymous telemetry data")
	flags.Bool("no-ui", false, "do not open the ui in the browser")
	flags.String("identifier", "", "a unique client identifier (default to hostname)")
	flags.StringSlice("labels", []string{}, "comma-separated labels for this instance")
	flags.String("basic-auth", "", "enable basic auth in form of username:password")
	flags.String("log-file", "", "append the logs to this file instead of stderr")
	// set by the service manager integration, see internal/daemon
	flags.Bool("service", false, "run as a service")
	_ = flags.MarkHidden("service")
	return flags
}

func server(cmd *cobra.Command, _ []string) {
	if path, _ := cmd.Flags().GetString("log-file"); path != "" {
		if err := redirectOutput(path); err != nil {
			debug.Log.Error("failed to open log file: %v", err)
			os.Exit(1)
		}
	}

	// resolve database paths if needed
	dbPath, err := resolveDatabase(viper.GetString("database"))
	if err != nil {
		debug.Log.Error("%v", err)
		os.Exit(1)
	}
	viper.Set("database", dbPath)

	setupConfig()

	// init goyave with config
	internal.Init(goyave.Options{
		Config: setupGoyaveConfig(),
	})
}

// redirectOutput appends all output, including the one of a crash, to the given file
func redirectOutput(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	os.Stdout = file
	os.Stderr = file
	debugo.SetOutput(file)
	debugo.SetUseColors(false)
	return runtimedebug.SetCrashOutput(file, runtimedebug.CrashOptions{})
}

// defaultDatabase returns the default (sqlite) database path of the current os
func defaultDatabase() string {
	if runtime.GOOS == "windows" {
		return "%APPDATA%\\ffmate\\db.sql"
	}
	return "~/.ffmate/db.sqlite"
}

// isSQLite reports whether the database is a sqlite file (as opposed to postgres or an in-memory database)
func isSQLite(database string) bool {
	return !strings.HasPrefix(database, "postgresql://") && !strings.Contains(database, ":memory:")
}

// resolveDatabase expands the home / appdata prefix of a sqlite database path and creates its folder
func resolveDatabase(dbPath string) (string, error) {
	if !isSQLite(dbPath) {
		return dbPath, nil
	}
	if strings.HasPrefix(dbPath, "~") {
		dbPath = filepath.Join(os.Getenv("HOME"), dbPath[1:])
	}
	if strings.HasPrefix(dbPath, "%APPDATA%") {
		dbPath = strings.ReplaceAll(dbPath, "%APPDATA%", os.Getenv("APPDATA"))
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), os.ModePerm); err != nil {
		return "", fmt.Errorf("failed to create database folder (path: %s): %w", filepath.Dir(dbPath), err)
	}
	return dbPath, nil
}

func setupConfig() {
	isCluster := strings.HasPrefix(viper.GetString("database"), "postgresql://")

	// docker
	_, err := os.Stat("/.dockerenv")
	cfg.Set("ffmate.isDocker", err == nil)

	// client identifier
	client := viper.GetString("identifier")
	if client == "" {
		client, err = os.Hostname()
		if err != nil {
			debug.Log.Error("failed to determine hostname: %v", err)
			os.Exit(1)
		}
	}

	labels := viper.GetStringSlice("labels")
	for i := range labels {
		labels[i] = strings.TrimSpace(labels[i])
	}

	cfg.Set("ffmate.ffmpeg", viper.GetString("ffmpeg"))
	cfg.Set("ffmate.debug", viper.GetString("debug"))
	cfg.Set("ffmate.maxConcurrentTasks", viper.GetInt("maxConcurrentTasks"))
	cfg.Set("ffmate.database", viper.GetString("database"))
	cfg.Set("ffmate.isService", viper.GetBool("service"))
	cfg.Set("ffmate.isUI", !viper.GetBool("noUI"))
	cfg.Set("ffmate.isCluster", isCluster)
	cfg.Set("ffmate.isAuth", false)
	cfg.Set("ffmate.isFFmpeg", false)
	cfg.Set("ffmate.identifier", client)
	cfg.Set("ffmate.labels", labels)
	cfg.Set("ffmate.session", uuid.NewString())
	cfg.Set("ffmate.telemetry.send", viper.GetBool("sendTelemetry"))
	cfg.Set("ffmate.telemetry.url", "https://telemetry.ffmate.io")

	debugo.SetNamespace(viper.GetString("debug"))
}

// create a temporary json config and pass it to goyave
func setupGoyaveConfig() *config.Config {
	c := map[string]any{
		"app": map[string]any{
			"name":    viper.GetString("app.name"),
			"version": viper.GetString("app.version"),
			"debug":   false,
		},
		"server": map[string]any{
			"host": viper.GetString("host"),
			"port": int(viper.GetUint("port")),
		},
		"database": map[string]any{},
		"auth": map[string]any{
			"basic": map[string]any{
				"username": "",
				"password": "",
			},
		},
	}

	// handle basic auth
	if viper.GetString("basicAuth") != "" {
		credentials := strings.SplitN(viper.GetString("basicAuth"), ":", 2)
		if len(credentials) == 2 {
			c["auth"].(map[string]any)["basic"].(map[string]any)["username"] = credentials[0]
			c["auth"].(map[string]any)["basic"].(map[string]any)["password"] = credentials[1]
			cfg.Set("ffmate.isAuth", true)
		} else {
			debug.Log.Error("invalid basic-auth configuration")
			os.Exit(1)
		}
	}

	// configure database
	if strings.HasPrefix(viper.GetString("database"), "postgresql://") {
		// parse postgresl uri to url
		url, err := url.Parse(viper.GetString("database"))
		if err != nil {
			debug.Log.Error("failed to parse database uri: %v", err)
			os.Exit(1)
		}

		c["database"].(map[string]any)["connection"] = "postgres"
		c["database"].(map[string]any)["host"] = url.Hostname()
		c["database"].(map[string]any)["name"] = strings.Trim(url.Path, "/")
		c["database"].(map[string]any)["port"] = 5432
		if url.Port() != "" {
			if port, err := strconv.Atoi(url.Port()); err == nil {
				c["database"].(map[string]any)["port"] = port
			} else {
				debug.Log.Error("failed to convert database port to int: %v", err)
				os.Exit(1)
			}
		}
		c["database"].(map[string]any)["username"] = url.User.Username()
		if password, ok := url.User.Password(); ok {
			c["database"].(map[string]any)["password"] = password
		}
		c["database"].(map[string]any)["options"] = strings.ReplaceAll(url.RawQuery, "&", " ")
	} else {
		c["database"].(map[string]any)["connection"] = "sqlite3"
		c["database"].(map[string]any)["name"] = viper.GetString("database")
		if strings.Contains(viper.GetString("database"), ":memory:") {
			// every sqlite connection to :memory: gets its own, empty database:
			// use exactly one connection that is never recycled, so all requests share the same data
			c["database"].(map[string]any)["maxOpenConnections"] = 1
			c["database"].(map[string]any)["maxIdleConnections"] = 1
			c["database"].(map[string]any)["maxLifetime"] = 0
		}
	}

	// marshal config to json
	b, err := json.Marshal(c)
	if err != nil {
		debug.Log.Error("failed to marshal the config: %v", err)
		os.Exit(1)
	}

	// init config from json string
	cfg, err := config.LoadJSON(string(b))
	if err != nil {
		debug.Log.Error("failed to load the config: %v", err)
		os.Exit(1)
	}

	return cfg
}
