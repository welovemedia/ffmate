package dto

import "time"

type NewPreset struct {
	// Direct webhooks for this preset (preset.* events fire for the preset; task.* events are inherited by tasks created from it).
	Webhooks *PresetDirectWebhooks `json:"webhooks"`
	// Default pre-processing script/sidecar inherited by tasks created from this preset.
	PreProcessing *NewPrePostProcessing `json:"preProcessing"`
	// Default post-processing script/sidecar inherited by tasks created from this preset.
	PostProcessing *NewPostProcessing `json:"postProcessing"`
	// FFmpeg arguments without a leading 'ffmpeg' binary name. Supports wildcards and '&&' chaining.
	Command string `json:"command" validate:"required" minLength:"1" example:"-y -i ${INPUT_FILE} -vf scale=-2:1080 -c:v libx264 -crf 23 -c:a aac ${OUTPUT_FILE}"`
	// Default output file path template on the FFmate host (supports wildcards).
	OutputFile string `json:"outputFile" example:"/media/out/${INPUT_FILE_BASENAME}_1080p.mp4"`
	// Display name for the preset.
	Name string `json:"name" validate:"required" minLength:"1" example:"H.264 1080p Web"`
	// Optional human-readable description of the preset.
	Description string `json:"description" example:"Transcodes input to 1080p H.264 MP4 with AAC audio"`
	// Default worker routing labels inherited by tasks (max 5 labels, each 1-32 characters, supports '*' wildcard).
	Labels Labels `json:"labels" validate:"max=5" minLength:"1" maxLength:"32" example:"gpu"`
	// Default automatic retry count for tasks created from this preset.
	Retries int `json:"retries" minimum:"0" default:"0" example:"1"`
	// Optional identifier from FFmate's global preset catalog; leave empty for custom presets.
	GlobalPresetName string `json:"globalPresetName" example:""`
	// Default scheduling priority for tasks created from this preset (higher runs first).
	Priority uint `json:"priority" minimum:"0" default:"0" example:"0"`
}

type Preset struct {
	CreatedAt      time.Time             `json:"createdAt"`
	UpdatedAt      time.Time             `json:"updatedAt"`
	PreProcessing  *NewPrePostProcessing `json:"preProcessing,omitempty"`
	PostProcessing *NewPrePostProcessing `json:"postProcessing,omitempty"`
	Webhooks       *DirectWebhooks       `json:"webhooks,omitempty"`
	UUID           string                `json:"uuid"`
	Command        string                `json:"command"`
	Name           string                `json:"name"`
	Description    string                `json:"description,omitempty"`
	Retries        int                   `json:"retries"`
	OutputFile     string                `json:"outputFile"`
	Priority       uint                  `json:"priority"`
	Labels         Labels                `json:"labels,omitempty"`
}
