package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/welovemedia/ffmate/v2/internal/daemon"
)

// serviceStartTimeout is how long install and restart wait for the server to respond
const serviceStartTimeout = 20 * time.Second

var serviceCmd = &cobra.Command{
	Use:   "service",
	Short: "run ffmate as a background service",
	Long: "Run ffmate as a background service of the current user: a launchd LaunchAgent on macOS,\n" +
		"a systemd user unit on Linux, a scheduled task on Windows. No administrator rights are needed.",
}

var serviceInstallCmd = &cobra.Command{
	Use:   "install [-- server flags]",
	Short: "install and start the service",
	Long: "Install and start the service. It is started again at login (on Linux at boot) and if it fails.\n" +
		"The service runs \"ffmate server --no-ui\" with the server flags given after \"--\" and the current PATH.\n" +
		"Installing again replaces the previous installation, including its flags.",
	Example: "  ffmate service install\n" +
		"  ffmate service install -- --port=8080 --max-concurrent-tasks=5",
	RunE: serviceInstall,
}

var serviceUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "stop and remove the service",
	Long:  "Stop and remove the service. The database and the logs are kept.",
	Args:  cobra.NoArgs,
	RunE:  serviceUninstall,
}

var serviceRestartCmd = &cobra.Command{
	Use:   "restart",
	Short: "restart the service, e.g. after an update",
	Args:  cobra.NoArgs,
	RunE:  serviceRestart,
}

var serviceStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "show whether the service is installed and running",
	Args:  cobra.NoArgs,
	RunE:  serviceStatus,
}

var serviceCheckCmd = &cobra.Command{
	Use:   "check [-- server flags]",
	Short: "check the prerequisites of the service",
	RunE:  serviceCheck,
}

func init() {
	rootCmd.AddCommand(serviceCmd)
	serviceCmd.AddCommand(serviceInstallCmd, serviceUninstallCmd, serviceRestartCmd, serviceStatusCmd, serviceCheckCmd)

	serviceStatusCmd.Flags().Bool("json", false, "print the status as json")
	serviceCheckCmd.Flags().Bool("json", false, "print the checks as json")

	serviceCmd.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		cmd.SilenceUsage = true
		// errors are printed by Execute
		cmd.SilenceErrors = true
		cmd.Root().SilenceErrors = true
		if os.Getenv("SUDO_USER") != "" {
			return errors.New("the service belongs to the current user: run this command without sudo")
		}
		return nil
	}
}

func serviceInstall(cmd *cobra.Command, args []string) error {
	flags, err := parseServerArgs(args)
	if err != nil {
		return err
	}
	exe, err := daemon.Executable()
	if err != nil {
		return err
	}
	checks := serviceChecks(flags, exe)
	for _, c := range checks {
		if c.Result == daemon.CheckWarn && c.Name != checkInstallation {
			cmd.PrintErrf("warning: %s: %s\n", c.Name, c.Detail)
		}
	}
	if err := failedChecks(checks); err != nil {
		return err
	}
	if err := daemon.Install(cmd.Context(), daemon.Spec{Executable: exe, ServerArgs: args}); err != nil {
		return err
	}
	return reportStarted(cmd, "installed and started")
}

func serviceUninstall(cmd *cobra.Command, _ []string) error {
	if err := daemon.Uninstall(cmd.Context()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "service uninstalled")
	return err
}

func serviceRestart(cmd *cobra.Command, _ []string) error {
	if err := daemon.Restart(cmd.Context()); err != nil {
		return err
	}
	return reportStarted(cmd, "restarted")
}

func serviceStatus(cmd *cobra.Command, _ []string) error {
	st, err := getServiceStatus()
	if err != nil {
		return err
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		st.Command = redactCommand(st.Command)
		return printJSON(cmd.OutOrStdout(), st)
	}
	return printServiceStatus(cmd.OutOrStdout(), st)
}

func serviceCheck(cmd *cobra.Command, args []string) error {
	flags, err := parseServerArgs(args)
	if err != nil {
		return err
	}
	exe, err := daemon.Executable()
	if err != nil {
		return err
	}
	checks := serviceChecks(flags, exe)
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		err = printJSON(cmd.OutOrStdout(), checks)
	} else {
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		for _, c := range checks {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", c.Result, c.Name, c.Detail)
		}
		err = w.Flush()
	}
	if err != nil {
		return err
	}
	return failedChecks(checks)
}

// reportStarted waits until the server responds and prints the status. The service managers report a
// service as started even if it exits right away, e.g. because the database is not reachable.
func reportStarted(cmd *cobra.Command, action string) error {
	st, err := getServiceStatus()
	if err != nil {
		return err
	}
	healthy := waitHealthy(cmd.Context(), st.URL)
	if st, err = getServiceStatus(); err != nil {
		return err
	}
	if healthy {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "service %s\n", action)
	}
	if err := printServiceStatus(cmd.OutOrStdout(), st); err != nil {
		return err
	}
	if !healthy {
		return fmt.Errorf("service %s, but the server does not respond at %s: see the logs (%s)", action, st.URL, st.Logs)
	}
	return nil
}

func waitHealthy(ctx context.Context, baseURL string) bool {
	ctx, cancel := context.WithTimeout(ctx, serviceStartTimeout)
	defer cancel()
	for {
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil); err == nil {
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return true
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// newServiceFlags returns all flags accepted by the server command
func newServiceFlags() *pflag.FlagSet {
	flags := serverFlags()
	flags.StringP("debug", "d", "", "")
	flags.Usage = func() {}
	return flags
}

// parseServerArgs validates the server flags of the service, as a service with invalid flags would be
// restarted over and over again
func parseServerArgs(args []string) (*pflag.FlagSet, error) {
	flags := newServiceFlags()
	if err := flags.Parse(args); err != nil {
		return nil, fmt.Errorf("invalid server flags: %w", err)
	}
	if flags.NArg() > 0 {
		return nil, fmt.Errorf("invalid server flags: unexpected argument %q", flags.Arg(0))
	}
	if auth, _ := flags.GetString("basic-auth"); auth != "" && !strings.Contains(auth, ":") {
		return nil, errors.New("invalid server flags: --basic-auth must have the form username:password")
	}

	// the service does not run in the current folder
	database, _ := flags.GetString("database")
	if isSQLite(database) && !strings.HasPrefix(database, "~") && !strings.HasPrefix(database, "%APPDATA%") && !filepath.IsAbs(database) {
		return nil, fmt.Errorf("invalid server flags: --database must be an absolute path: %s", database)
	}
	if logFile, _ := flags.GetString("log-file"); logFile != "" && !filepath.IsAbs(logFile) {
		return nil, fmt.Errorf("invalid server flags: --log-file must be an absolute path: %s", logFile)
	}
	if ffmpeg, _ := flags.GetString("ffmpeg"); filepath.Base(ffmpeg) != ffmpeg && ffmpeg != "" && !filepath.IsAbs(ffmpeg) {
		return nil, fmt.Errorf("invalid server flags: --ffmpeg must be an absolute path or a name in PATH: %s", ffmpeg)
	}
	return flags, nil
}

// checkInstallation is the name of the check comparing the installed service with the running binary
const checkInstallation = "installation"

func serviceChecks(flags *pflag.FlagSet, exe string) []daemon.Check {
	checks := []daemon.Check{daemon.CheckManager(), checkDatabase(flags), checkFFmpeg(flags)}

	st, err := getServiceStatus()
	if err != nil {
		return append(checks, daemon.Check{Name: checkInstallation, Result: daemon.CheckFail, Detail: err.Error()})
	}
	checks = append(checks, checkPort(flags, st))

	installation := daemon.Check{Name: checkInstallation, Result: daemon.CheckOK, Detail: "not installed"}
	if st.Installed {
		installation.Detail = "installed"
		if len(st.Command) == 0 || !daemon.SameFile(st.Command[0], exe) {
			installation.Result = daemon.CheckWarn
			installation.Detail = "installed for another binary (run service install again to use this one)"
		}
	}
	return append(checks, installation)
}

func checkDatabase(flags *pflag.FlagSet) daemon.Check {
	database, _ := flags.GetString("database")
	check := daemon.Check{Name: "database", Result: daemon.CheckOK}
	if !isSQLite(database) {
		check.Detail = redactURL(database)
		return check
	}
	path, err := resolveDatabase(database)
	if err == nil {
		var file *os.File
		if file, err = os.CreateTemp(filepath.Dir(path), ".ffmate-check-*"); err == nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}
	check.Detail = path
	if err != nil {
		check.Result = daemon.CheckFail
		check.Detail = err.Error()
	}
	return check
}

func checkFFmpeg(flags *pflag.FlagSet) daemon.Check {
	name, _ := flags.GetString("ffmpeg")
	if name == "" {
		name = "ffmpeg"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		// the server starts without ffmpeg and picks it up once it is installed
		return daemon.Check{Name: "ffmpeg", Result: daemon.CheckWarn, Detail: err.Error()}
	}
	return daemon.Check{Name: "ffmpeg", Result: daemon.CheckOK, Detail: path}
}

func checkPort(flags *pflag.FlagSet, st *daemon.Status) daemon.Check {
	host, _ := flags.GetString("host")
	port, _ := flags.GetUint("port")
	address := net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))
	check := daemon.Check{Name: "port", Result: daemon.CheckOK, Detail: address}
	if st.Running && st.URL == serverURL(flags) {
		check.Detail += " used by the service"
		return check
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		check.Result = daemon.CheckFail
		check.Detail = err.Error()
		return check
	}
	_ = listener.Close()
	return check
}

func failedChecks(checks []daemon.Check) error {
	var failed []string
	for _, c := range checks {
		if c.Result == daemon.CheckFail {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("prerequisites not met:\n  %s", strings.Join(failed, "\n  "))
}

// serverURL returns the local url of a server started with the given flags
func serverURL(flags *pflag.FlagSet) string {
	host, _ := flags.GetString("host")
	port, _ := flags.GetUint("port")
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))
}

// getServiceStatus returns the status of the service, completed by the flags it was installed with
func getServiceStatus() (*daemon.Status, error) {
	st, err := daemon.GetStatus()
	if err != nil || len(st.Command) < 2 {
		return st, err
	}
	flags := newServiceFlags()
	if err := flags.Parse(st.Command[2:]); err == nil {
		st.URL = serverURL(flags)
		if logFile, _ := flags.GetString("log-file"); logFile != "" {
			st.Logs = logFile
		}
	}
	return st, nil
}

func printServiceStatus(out io.Writer, st *daemon.Status) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(name string, value string) {
		if value != "" {
			_, _ = fmt.Fprintf(w, "%s\t%s\n", name, value)
		}
	}
	running := strconv.FormatBool(st.Running)
	if st.PID != 0 {
		running += fmt.Sprintf(" (pid %d)", st.PID)
	}
	row("manager", fmt.Sprintf("%s (%s)", st.Manager, st.Name))
	row("installed", strconv.FormatBool(st.Installed))
	row("running", running)
	row("url", st.URL)
	row("command", strings.Join(redactCommand(st.Command), " "))
	row("definition", st.Definition)
	row("logs", st.Logs)
	row("detail", st.Detail)
	return w.Flush()
}

// redactCommand hides the credentials of the server flags
func redactCommand(command []string) []string {
	redacted := make([]string, len(command))
	for i, arg := range command {
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case name == "--basic-auth" && hasValue:
			arg = name + "=***"
		case i > 0 && command[i-1] == "--basic-auth":
			arg = "***"
		case name == "--database" && hasValue:
			arg = name + "=" + redactURL(value)
		default:
			arg = redactURL(arg)
		}
		redacted[i] = arg
	}
	return redacted
}

// redactURL hides the password of a postgres url, any other value is returned as is
func redactURL(value string) string {
	if !strings.HasPrefix(value, "postgresql://") {
		return value
	}
	u, err := url.Parse(value)
	if err != nil {
		return "postgresql://***"
	}
	return u.Redacted()
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
