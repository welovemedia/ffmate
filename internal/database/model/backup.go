package model

// Backup holds the exported (non deleted) records of the database.
// A nil section was not part of the export and is skipped on restore,
// an empty (non nil) section was exported but contained no records.
type Backup struct {
	Version           string             `json:"version"`
	Tasks             []Task             `json:"tasks,omitzero"`
	Presets           []Preset           `json:"presets,omitzero"`
	Watchfolders      []Watchfolder      `json:"watchfolders,omitzero"`
	Webhooks          []Webhook          `json:"webhooks,omitzero"`
	WebhookExecutions []WebhookExecution `json:"webhookExecutions,omitzero"`
	APIKeys           []APIKey           `json:"apiKeys,omitzero"`
	Clients           []Client           `json:"clients,omitzero"`
	CreatedAt         int64              `json:"createdAt"`
}
