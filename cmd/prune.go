package cmd

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"gorm.io/gorm"
)

// pruneKinds are the kinds of records that can be pruned, in the order they are pruned
var pruneKinds = []string{"tasks", "webhook-logs", "presets", "watchfolders", "webhooks"}

var pruneCmd = &cobra.Command{
	Use:   "prune <" + strings.Join(pruneKinds, "|") + "|all>...",
	Short: "permanently remove deleted records (and optionally finished tasks and webhook logs) from the database",
	Long: "Records deleted through the API or the Web UI are only marked as deleted and stay in the database.\n" +
		"prune removes them permanently. With --all, finished tasks (DONE_SUCCESSFUL, DONE_CANCELED, and DONE_ERROR\n" +
		"without retries left) and all webhook logs are removed as well. Queued and active tasks are never removed;\n" +
		"presets, watchfolders and webhooks are only removed if they have been deleted.\n" +
		"'all' prunes every kind. ffmate instances using the database can keep running; open Web UIs show the\n" +
		"change after a reload.",
	Example: "  ffmate prune all\n" +
		"  ffmate prune tasks webhook-logs --all --older-than 30d\n" +
		"  ffmate prune tasks --all --dry-run",
	Args:      cobra.MinimumNArgs(1),
	ValidArgs: append(slices.Clone(pruneKinds), "all"),
	RunE:      prune,
}

func init() {
	rootCmd.AddCommand(pruneCmd)
	// not bound to viper, as the key 'database' is bound to the server command flag already
	pruneCmd.Flags().String("database", defaultDatabase(), "the path to the database")
	pruneCmd.Flags().Bool("all", false, "also remove finished tasks and all webhook logs, not only deleted records")
	pruneCmd.Flags().String("older-than", "", "only remove records deleted (with --all: finished or sent) longer ago than this, e.g. 72h or 30d")
	pruneCmd.Flags().Bool("dry-run", false, "only count the records that would be removed")
}

func prune(cmd *cobra.Command, args []string) error {
	kinds, err := parsePruneKinds(args)
	if err != nil {
		return err
	}
	opts := repository.PruneOptions{}
	opts.All, _ = cmd.Flags().GetBool("all")
	opts.DryRun, _ = cmd.Flags().GetBool("dry-run")
	olderThan, _ := cmd.Flags().GetString("older-than")
	if olderThan != "" {
		age, err := parseAge(olderThan)
		if err != nil {
			return err
		}
		opts.Before = time.Now().Add(-age)
	}

	return withDatabase(cmd, true, nil, func(db *gorm.DB) error {
		r := &repository.Prune{DB: db}
		pruners := map[string]func(repository.PruneOptions) (int64, error){
			"tasks":        r.Tasks,
			"webhook-logs": r.WebhookExecutions,
			"presets":      r.Presets,
			"watchfolders": r.Watchfolders,
			"webhooks":     r.Webhooks,
		}
		verb := "removed"
		if opts.DryRun {
			verb = "would be removed"
		}
		for _, kind := range kinds {
			n, err := pruners[kind](opts)
			if err != nil {
				return fmt.Errorf("failed to prune %s (%d removed): %w", kind, n, err)
			}
			cmd.Printf("%s: %d %s\n", kind, n, verb)
		}
		return nil
	})
}

// parsePruneKinds validates the kinds and returns them in pruning order, without duplicates
func parsePruneKinds(args []string) ([]string, error) {
	selected := map[string]bool{}
	for _, arg := range args {
		for _, kind := range strings.Split(arg, ",") {
			kind = strings.ToLower(strings.TrimSpace(kind))
			switch {
			case kind == "all":
				for _, k := range pruneKinds {
					selected[k] = true
				}
			case slices.Contains(pruneKinds, kind):
				selected[kind] = true
			default:
				return nil, fmt.Errorf("unknown kind %q (expected %s or all)", kind, strings.Join(pruneKinds, ", "))
			}
		}
	}
	var kinds []string
	for _, k := range pruneKinds {
		if selected[k] {
			kinds = append(kinds, k)
		}
	}
	return kinds, nil
}

// parseAge parses a duration (72h, 90m) or a number of days (30d)
func parseAge(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		const maxAgeDays = math.MaxInt64 / int64(24*time.Hour)
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 || int64(n) > maxAgeDays {
			return 0, fmt.Errorf("invalid age %q (expected e.g. 30d or 72h)", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid age %q (expected e.g. 30d or 72h)", s)
	}
	return d, nil
}
