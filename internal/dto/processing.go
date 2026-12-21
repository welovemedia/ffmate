package dto

type NewPrePostProcessing struct {
	// Command executed on the FFmate host (supports wildcards; parsed into argv without a shell).
	ScriptPath string `json:"scriptPath,omitempty" example:"/opt/scripts/hook.sh ${INPUT_FILE}"`
	// File path on the FFmate host where FFmate writes the task JSON before running the script (supports wildcards).
	SidecarPath string `json:"sidecarPath,omitempty" example:"/tmp/ffmate/${UUID}.json"`
	// When true, re-reads sidecarPath after the pre-processing script finishes and applies updated command, inputFile, outputFile, metadata, name, priority, and labels before FFmpeg runs.
	ImportSidecar bool `json:"importSidecar,omitempty" default:"false" example:"false"`
}

// NewPostProcessing is the post-processing of a task or preset (a sidecar is never imported after ffmpeg)
type NewPostProcessing struct {
	// Command executed on the FFmate host (supports wildcards; parsed into argv without a shell).
	ScriptPath string `json:"scriptPath,omitempty" example:"/opt/scripts/hook.sh ${OUTPUT_FILE}"`
	// File path on the FFmate host where FFmate writes the task JSON before running the script (supports wildcards).
	SidecarPath string `json:"sidecarPath,omitempty" example:"/tmp/ffmate/${UUID}.json"`
}

// ToPrePostProcessing converts the request type to the stored type (nil stays nil)
func (p *NewPostProcessing) ToPrePostProcessing() *NewPrePostProcessing {
	if p == nil {
		return nil
	}
	return &NewPrePostProcessing{ScriptPath: p.ScriptPath, SidecarPath: p.SidecarPath}
}

type PrePostProcessing struct {
	ScriptPath    *RawResolved `json:"scriptPath,omitempty"`
	SidecarPath   *RawResolved `json:"sidecarPath,omitempty"`
	Error         string       `json:"error,omitempty"`
	StartedAt     int64        `json:"startedAt,omitempty"`
	FinishedAt    int64        `json:"finishedAt,omitempty"`
	ImportSidecar bool         `json:"importSidecar,omitempty"`
}
