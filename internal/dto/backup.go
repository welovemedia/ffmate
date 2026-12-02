package dto

import (
	"fmt"
	"slices"
	"strings"
)

type BackupSection string

const (
	BackupTasks             BackupSection = "tasks"
	BackupPresets           BackupSection = "presets"
	BackupWatchfolders      BackupSection = "watchfolders"
	BackupWebhooks          BackupSection = "webhooks"
	BackupWebhookExecutions BackupSection = "webhookExecutions"
	BackupAPIKeys           BackupSection = "apiKeys"
	// BackupClients cannot be selected, the clients referenced by the exported tasks are part of the tasks section
	BackupClients BackupSection = "clients"
)

// BackupSections are all sections that can be selected for an export
var BackupSections = []BackupSection{
	BackupTasks,
	BackupPresets,
	BackupWatchfolders,
	BackupWebhooks,
	BackupWebhookExecutions,
	BackupAPIKeys,
}

// ParseBackupSections parses (comma separated) section names, all sections are returned if none are given
func ParseBackupSections(values []string) ([]BackupSection, error) {
	var sections []BackupSection
	for _, value := range values {
		for name := range strings.SplitSeq(value, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			section := BackupSection(name)
			if !slices.Contains(BackupSections, section) {
				return nil, fmt.Errorf("unknown backup section '%s'", name)
			}
			if !slices.Contains(sections, section) {
				sections = append(sections, section)
			}
		}
	}
	if len(sections) == 0 {
		return BackupSections, nil
	}
	return sections, nil
}

// BackupRestoreResult holds the amount of restored records per section
type BackupRestoreResult struct {
	Tasks             int `json:"tasks"`
	Presets           int `json:"presets"`
	Watchfolders      int `json:"watchfolders"`
	Webhooks          int `json:"webhooks"`
	WebhookExecutions int `json:"webhookExecutions"`
	APIKeys           int `json:"apiKeys"`
	Clients           int `json:"clients"` // only clients that did not exist yet
}
