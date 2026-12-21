package dto

type TaskSource string

const (
	API         TaskSource = "api"
	WATCHFOLDER TaskSource = "watchfolder"
)

type TaskStatus string

const (
	Queued         TaskStatus = "QUEUED"
	Running        TaskStatus = "RUNNING"
	PreProcessing  TaskStatus = "PRE_PROCESSING"
	PostProcessing TaskStatus = "POST_PROCESSING"
	DoneSuccessful TaskStatus = "DONE_SUCCESSFUL"
	DoneError      TaskStatus = "DONE_ERROR"
	DoneCanceled   TaskStatus = "DONE_CANCELED"
	All            TaskStatus = "ALL"
)

type NewTask struct {
	// Arbitrary JSON object attached to the task; nested values can be referenced via ${METADATA_<gjson_path>} wildcards.
	Metadata *MetadataMap `json:"metadata"`
	// Direct HTTP POST webhooks scoped to this task (only task.* events are accepted).
	Webhooks *TaskDirectWebhooks `json:"webhooks"`
	// Optional script and/or sidecar JSON executed on the FFmate host before FFmpeg runs.
	PreProcessing *NewPrePostProcessing `json:"preProcessing"`
	// Optional script and/or sidecar JSON executed on the FFmate host after FFmpeg succeeds.
	PostProcessing *NewPostProcessing `json:"postProcessing"`
	// FFmpeg arguments without a leading 'ffmpeg' binary name. Supports wildcards (${INPUT_FILE}, ${OUTPUT_FILE}, ${INPUT_FILE_BASENAME}, ${OUTPUT_FILE_DIR}, ${DATE_*}, ${TIME_*}, ${TIMESTAMP_*}, ${UUID}, ${METADATA_<path>}) and '&&' chaining (optional ${FFMPEG} prefix on chained steps). Required unless preset is set; if preset is set, the preset's command is used.
	Command string `json:"command" example:"-y -i ${INPUT_FILE} -c:v libx264 -crf 23 ${OUTPUT_FILE}"`
	// UUID of a preset to apply. Supplies command and defaults for outputFile, priority, retries, labels, preProcessing, postProcessing, and merges task.* webhooks. Required unless command is set.
	Preset string `json:"preset" example:"550e8400-e29b-41d4-a716-446655440000"`
	// Display name for the task.
	Name string `json:"name" validate:"required" minLength:"1" example:"Transcode clip to H.264"`
	// Worker routing labels matched against FFmate instance labels (max 5 labels, each 1-32 characters, supports '*' wildcard). Omit or leave empty to run on any instance.
	Labels Labels `json:"labels,omitempty" validate:"max=5" minLength:"1" maxLength:"32" example:"gpu,linux-*"`
	// Number of automatic retry attempts on failure (3-second delay between attempts).
	Retries int `json:"retries" minimum:"0" default:"0" example:"2"`
	// Path to the source media file on the FFmate host filesystem. Substituted for ${INPUT_FILE} and derived ${INPUT_FILE_*} wildcards.
	InputFile string `json:"inputFile" example:"/media/in/clip.mov"`
	// Destination file path on the FFmate host filesystem. Supports wildcards; missing parent directories are created automatically.
	OutputFile string `json:"outputFile" example:"/media/out/${INPUT_FILE_BASENAME}.mp4"`
	// Scheduling priority; higher numbers run first, with ties broken FIFO by creation time.
	Priority uint `json:"priority" minimum:"0" default:"0" example:"10"`
}

type Task struct {
	PostProcessing *PrePostProcessing `json:"postProcessing,omitempty"`
	Client         *Client            `json:"client,omitempty"`
	PreProcessing  *PrePostProcessing `json:"preProcessing,omitempty"`
	Command        *RawResolved       `json:"command"`
	InputFile      *RawResolved       `json:"inputFile"`
	OutputFile     *RawResolved       `json:"outputFile"`
	Metadata       *MetadataMap       `json:"metadata,omitempty"`
	Webhooks       *DirectWebhooks    `json:"webhooks,omitempty"`
	Status         TaskStatus         `json:"status"`
	Name           string             `json:"name,omitempty"`
	Batch          string             `json:"batch,omitempty"`
	Labels         Labels             `json:"labels,omitempty"`
	Source         TaskSource         `json:"source,omitempty"`
	Retries        int                `json:"retries"`
	Retried        int                `json:"retried"`
	Error          string             `json:"error,omitempty"`
	UUID           string             `json:"uuid"`
	CreatedAt      int64              `json:"createdAt"`
	Progress       float64            `json:"progress"`
	Priority       uint               `json:"priority"`
	StartedAt      int64              `json:"startedAt,omitempty"`
	FinishedAt     int64              `json:"finishedAt,omitempty"`
	Remaining      float64            `json:"remaining"`
	UpdatedAt      int64              `json:"updatedAt"`
}

type MetadataMap map[string]any
