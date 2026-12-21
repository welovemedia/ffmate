package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kardianos/service"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/welovemedia/ffmate/v2/internal"
)

const serviceName = "ffmate"

var serviceCmd = &cobra.Command{
	Use:   "service",
	Short: "run ffmate as a service (daemon) that starts with the system",
	Long: "Install ffmate as a service of the operating system: systemd on Linux, launchd on macOS and the\n" +
		"service manager on Windows. The service runs 'ffmate server' with the parameters given to install.\n" +
		"Installing a system service needs root / administrator rights; use --user for a service of the\n" +
		"current user (Linux and macOS).",
}

var serviceInstallCmd = &cobra.Command{
	Use:   "install [flags] [-- server flags]",
	Short: "install the service; the flags after -- are passed to 'ffmate server'",
	Long: "Install the service. Everything after -- is passed to 'ffmate server' when the service starts, see\n" +
		"'ffmate server --help'. --no-ui is always added, and --database is set to an absolute path\n" +
		"(by default the database of the user installing the service).\n" +
		"To change the parameters, uninstall the service and install it again.",
	Example: "  sudo ffmate service install -- --port 3000 --labels gpu --max-concurrent-tasks 2\n" +
		"  ffmate service install --user -- --database ~/ffmate.sqlite\n" +
		"  ffmate service install --start -- --database \"postgresql://user:pass@db:5432/ffmate\"",
	RunE: serviceInstall,
}

func init() {
	rootCmd.AddCommand(serviceCmd)
	serviceCmd.PersistentFlags().Bool("user", false, "a service of the current user instead of the system (Linux and macOS)")

	serviceCmd.AddCommand(serviceInstallCmd)
	serviceInstallCmd.Flags().Bool("start", false, "start the service after installing it")

	for _, action := range []struct {
		name  string
		short string
		run   func(s service.Service) error
	}{
		{"uninstall", "stop and remove the service", func(s service.Service) error {
			_ = s.Stop()
			return s.Uninstall()
		}},
		{"start", "start the service", func(s service.Service) error { return s.Start() }},
		{"stop", "stop the service", func(s service.Service) error { return s.Stop() }},
		{"restart", "restart the service", func(s service.Service) error { return s.Restart() }},
	} {
		serviceCmd.AddCommand(&cobra.Command{
			Use:   action.name,
			Short: action.short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				cmd.SilenceUsage = true
				s, err := newService(cmd, nil)
				if err != nil {
					return err
				}
				if err := action.run(s); err != nil {
					return fmt.Errorf("failed to %s the service: %w", action.name, err)
				}
				cmd.Printf("service %s: done\n", action.name)
				return nil
			},
		})
	}

	serviceCmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "show whether the service is installed and running",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			s, err := newService(cmd, nil)
			if err != nil {
				return err
			}
			status, err := s.Status()
			if errors.Is(err, service.ErrNotInstalled) {
				cmd.Println("not installed")
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to get the status of the service: %w", err)
			}
			cmd.Println(statusText(status))
			return nil
		},
	})
}

func statusText(status service.Status) string {
	switch status {
	case service.StatusRunning:
		return "running"
	case service.StatusStopped:
		return "stopped"
	}
	return "unknown"
}

func serviceInstall(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	serverArgs, err := serviceServerArgs(args)
	if err != nil {
		return err
	}
	s, err := newService(cmd, serverArgs)
	if err != nil {
		return err
	}
	if err := s.Install(); err != nil {
		return fmt.Errorf("failed to install the service (root / administrator rights are needed for a system service, or use --user): %w", err)
	}
	cmd.Printf("service installed: ffmate %s\n", strings.Join(serverArgs, " "))

	if start, _ := cmd.Flags().GetBool("start"); start {
		if err := s.Start(); err != nil {
			return fmt.Errorf("failed to start the service: %w", err)
		}
		cmd.Println("service started")
	}
	return nil
}

// serviceServerArgs validates the flags for 'ffmate server' and completes them: the service never opens the ui
// and uses an absolute database path, as its working directory and home differ from the user's
func serviceServerArgs(args []string) ([]string, error) {
	flags := pflag.NewFlagSet("server", pflag.ContinueOnError)
	flags.SetOutput(&strings.Builder{})
	serverCmd.Flags().VisitAll(func(f *pflag.Flag) {
		// a copy, so that parsing does not change the flags of the server command
		flags.Var(&stringValue{value: f.DefValue, typ: f.Value.Type()}, f.Name, f.Usage)
		flags.Lookup(f.Name).NoOptDefVal = f.NoOptDefVal
	})
	if err := flags.Parse(args); err != nil {
		return nil, fmt.Errorf("invalid server flags: %w (see 'ffmate server --help')", err)
	}
	if flags.NArg() > 0 {
		return nil, fmt.Errorf("unexpected arguments %v: the flags for 'ffmate server' come after --", flags.Args())
	}

	serverArgs := append([]string{"server"}, args...)
	if !flags.Changed("no-ui") {
		serverArgs = append(serverArgs, "--no-ui")
	}
	if !flags.Changed("database") {
		serverArgs = append(serverArgs, "--database", defaultDatabase())
	}
	for i, arg := range serverArgs {
		// --database ~/x or --database=~/x
		if value, ok := strings.CutPrefix(arg, "--database="); ok {
			serverArgs[i] = "--database=" + absoluteDatabase(value)
		} else if arg == "--database" && i+1 < len(serverArgs) {
			serverArgs[i+1] = absoluteDatabase(serverArgs[i+1])
		}
	}
	return serverArgs, nil
}

// absoluteDatabase resolves '~' and relative sqlite paths, other databases (postgres) are left untouched
func absoluteDatabase(database string) string {
	if !isSQLite(database) {
		return database
	}
	if rest, ok := strings.CutPrefix(database, "~"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			database = filepath.Join(home, rest)
		}
	}
	if abs, err := filepath.Abs(database); err == nil {
		return abs
	}
	return database
}

// stringValue accepts any value, it is used to check the flag names and their arguments
type stringValue struct {
	value string
	typ   string
}

func (v *stringValue) String() string { return v.value }
func (v *stringValue) Set(s string) error {
	v.value = s
	return nil
}
func (v *stringValue) Type() string { return v.typ }

func newService(cmd *cobra.Command, serverArgs []string) (service.Service, error) {
	user, _ := cmd.Flags().GetBool("user")
	if user && runtime.GOOS == "windows" {
		return nil, errors.New("--user is not supported on Windows")
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to find the ffmate executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}

	options := service.KeyValue{
		"UserService": user,
		// launchd: start at boot / login and restart after a crash
		"RunAtLoad": true,
		"KeepAlive": true,
		// systemd
		"Restart": "on-failure",
		// launchd: write the log to files (systemd keeps it in the journal)
		"LogOutput": runtime.GOOS == "darwin",
		// windows
		"StartType":              "automatic",
		"OnFailure":              "restart",
		"OnFailureDelayDuration": "10s",
	}
	if user && runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			options["LogDirectory"] = filepath.Join(home, "Library", "Logs")
		}
	}

	return service.New(&serviceProgram{}, &service.Config{
		Name:        serviceName,
		DisplayName: "FFmate",
		Description: "FFmate, an automation layer for FFmpeg: queues and runs FFmpeg tasks.",
		Executable:  executable,
		Arguments:   serverArgs,
		// a database on the network (postgres) needs the network
		Dependencies: serviceDependencies(),
		Option:       options,
	})
}

func serviceDependencies() []string {
	if runtime.GOOS == "linux" {
		return []string{"After=network-online.target", "Wants=network-online.target"}
	}
	return nil
}

// serviceProgram runs the server under the Windows service manager, which stops services without a signal
type serviceProgram struct {
	run func()
}

func (p *serviceProgram) Start(service.Service) error {
	if p.run != nil {
		go p.run()
	}
	return nil
}

func (p *serviceProgram) Stop(service.Service) error {
	internal.Stop()
	return nil
}

// runAsWindowsService runs the server under the Windows service manager, if ffmate has been started by it.
// It reports whether it did. On Linux and macOS the service manager stops the server with a signal.
func runAsWindowsService(run func()) bool {
	if runtime.GOOS != "windows" || service.Interactive() {
		return false
	}
	s, err := service.New(&serviceProgram{run: run}, &service.Config{Name: serviceName})
	if err != nil {
		return false
	}
	if err := s.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to run as service: %v\n", err)
		os.Exit(1)
	}
	return true
}
