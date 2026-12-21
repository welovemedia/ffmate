package dto

import (
	"time"
)

type WebhookEvent string

const (
	BatchCreated  WebhookEvent = "batch.created"
	BatchFinished WebhookEvent = "batch.finished"

	TaskCreated WebhookEvent = "task.created"
	TaskUpdated WebhookEvent = "task.updated"
	TaskDeleted WebhookEvent = "task.deleted"

	PresetCreated WebhookEvent = "preset.created"
	PresetUpdated WebhookEvent = "preset.updated"
	PresetDeleted WebhookEvent = "preset.deleted"

	WebhookCreated WebhookEvent = "webhook.created"
	WebhookUpdated WebhookEvent = "webhook.updated"
	WebhookDeleted WebhookEvent = "webhook.deleted"

	WatchfolderCreated WebhookEvent = "watchfolder.created"
	WatchfolderUpdated WebhookEvent = "watchfolder.updated"
	WatchfolderDeleted WebhookEvent = "watchfolder.deleted"
)

// TaskWebhookEvents are the events fired for webhooks defined directly on a task
var TaskWebhookEvents = []WebhookEvent{TaskCreated, TaskUpdated, TaskDeleted}

// PresetWebhookEvents are the events fired for webhooks defined on a preset
// (preset.* for the preset itself, task.* are passed on to tasks created from the preset)
var PresetWebhookEvents = append([]WebhookEvent{PresetCreated, PresetUpdated, PresetDeleted}, TaskWebhookEvents...)

// WebhookEvents are all events that can be subscribed to with a global webhook
var WebhookEvents = []WebhookEvent{
	BatchCreated, BatchFinished,
	TaskCreated, TaskUpdated, TaskDeleted,
	PresetCreated, PresetUpdated, PresetDeleted,
	WebhookCreated, WebhookUpdated, WebhookDeleted,
	WatchfolderCreated, WatchfolderUpdated, WatchfolderDeleted,
}

// WebhookEventNames returns the given events as strings (e.g. for validation rules)
func WebhookEventNames(events []WebhookEvent) []string {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = string(e)
	}
	return names
}

type NewWebhook struct {
	// Global webhook event to subscribe to.
	Event WebhookEvent `json:"event" validate:"required"`
	// Target HTTP(S) URL that receives POST webhook deliveries.
	URL string `json:"url" validate:"required" format:"uri" example:"https://example.com/webhooks/ffmate"`
}

// TaskWebhookEvent is an event of a webhook defined directly on a task
type TaskWebhookEvent string

const (
	TaskWebhookCreated TaskWebhookEvent = TaskWebhookEvent(TaskCreated)
	TaskWebhookUpdated TaskWebhookEvent = TaskWebhookEvent(TaskUpdated)
	TaskWebhookDeleted TaskWebhookEvent = TaskWebhookEvent(TaskDeleted)
)

// NewTaskWebhook is a webhook defined directly on a task
type NewTaskWebhook struct {
	// Task event to subscribe to.
	Event TaskWebhookEvent `json:"event" validate:"required"`
	// Target HTTP(S) URL that receives POST webhook deliveries.
	URL string `json:"url" validate:"required" format:"uri" example:"https://example.com/webhooks/ffmate"`
}

// TaskDirectWebhooks are the webhooks defined directly on a task
type TaskDirectWebhooks []NewTaskWebhook

// PresetWebhookEvent is an event of a webhook defined on a preset
type PresetWebhookEvent string

const (
	PresetWebhookPresetCreated PresetWebhookEvent = PresetWebhookEvent(PresetCreated)
	PresetWebhookPresetUpdated PresetWebhookEvent = PresetWebhookEvent(PresetUpdated)
	PresetWebhookPresetDeleted PresetWebhookEvent = PresetWebhookEvent(PresetDeleted)
	PresetWebhookTaskCreated   PresetWebhookEvent = PresetWebhookEvent(TaskCreated)
	PresetWebhookTaskUpdated   PresetWebhookEvent = PresetWebhookEvent(TaskUpdated)
	PresetWebhookTaskDeleted   PresetWebhookEvent = PresetWebhookEvent(TaskDeleted)
)

// NewPresetWebhook is a webhook defined on a preset
type NewPresetWebhook struct {
	// Preset or task event to subscribe to.
	Event PresetWebhookEvent `json:"event" validate:"required"`
	// Target HTTP(S) URL that receives POST webhook deliveries.
	URL string `json:"url" validate:"required" format:"uri" example:"https://example.com/webhooks/ffmate"`
}

// PresetDirectWebhooks are the webhooks defined on a preset
type PresetDirectWebhooks []NewPresetWebhook

// ToDirectWebhooks converts the request type to the stored type (nil stays nil)
func (w *TaskDirectWebhooks) ToDirectWebhooks() *DirectWebhooks {
	if w == nil {
		return nil
	}
	out := make(DirectWebhooks, len(*w))
	for i, wh := range *w {
		out[i] = NewWebhook{Event: WebhookEvent(wh.Event), URL: wh.URL}
	}
	return &out
}

// ToDirectWebhooks converts the request type to the stored type (nil stays nil)
func (w *PresetDirectWebhooks) ToDirectWebhooks() *DirectWebhooks {
	if w == nil {
		return nil
	}
	out := make(DirectWebhooks, len(*w))
	for i, wh := range *w {
		out[i] = NewWebhook{Event: WebhookEvent(wh.Event), URL: wh.URL}
	}
	return &out
}

type Webhook struct {
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	Event     WebhookEvent `json:"event"`
	URL       string       `json:"url"`
	UUID      string       `json:"uuid"`
}

type WebhookExecution struct {
	CreatedAt time.Time        `json:"createdAt"`
	UpdatedAt time.Time        `json:"updatedAt"`
	Request   *WebhookRequest  `json:"request"`
	Response  *WebhookResponse `json:"response"`
	UUID      string           `json:"uuid"`
	Event     WebhookEvent     `json:"event"`
	URL       string           `json:"url"`
}

type WebhookRequest struct {
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

type WebhookResponse struct {
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
	Status  int                 `json:"status"`
}

type DirectWebhooks []NewWebhook
