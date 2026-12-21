package dto

type NewWatchfolder struct {
	// Optional file-extension filter.
	Filter *WatchfolderFilter `json:"filter"`
	// Display name for the watchfolder.
	Name string `json:"name" validate:"required" minLength:"1" example:"Incoming Raw Footage"`
	// Optional description of the watchfolder.
	Description string `json:"description" example:"Watches camera offload directory and transcodes new clips"`
	// Absolute directory path on the FFmate host scanned recursively. Hidden '.' files and '.lock' files are skipped; FFmate writes '<file>.lock' alongside each queued file to prevent duplicate processing.
	Path string `json:"path" validate:"required" minLength:"1" example:"/media/watch/incoming"`
	// UUID of the preset used to create tasks for discovered files.
	Preset string `json:"preset" validate:"required" minLength:"1" example:"550e8400-e29b-41d4-a716-446655440000"`
	// Worker routing labels determining which FFmate instance scans this watchfolder (max 5 labels, each 1-32 characters, supports '*' wildcard).
	Labels Labels `json:"labels,omitempty" validate:"max=5" minLength:"1" maxLength:"32" example:"ingest-*"`
	// Scan interval in seconds (minimum 1).
	Interval int `json:"interval" validate:"required" minimum:"1" example:"10"`
	// Consecutive scans a file's size must remain unchanged before queuing (0 = process immediately; 1 = first sighting; 2+ = wait for N consecutive stable scans).
	GrowthChecks int `json:"growthChecks" validate:"required" minimum:"0" example:"2"`
	// When true, pauses directory scanning without deleting the watchfolder.
	Suspended bool `json:"suspended" default:"false" example:"false"`
}

type Watchfolder struct {
	Filter       *WatchfolderFilter `json:"filter"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	Path         string             `json:"path"`
	Error        string             `json:"error,omitempty"`
	UUID         string             `json:"uuid"`
	Preset       string             `json:"preset"`
	CreatedAt    int64              `json:"createdAt"`
	Labels       Labels             `json:"labels,omitempty"`
	GrowthChecks int                `json:"growthChecks"`
	UpdatedAt    int64              `json:"updatedAt"`
	Interval     int                `json:"interval"`
	LastCheck    int64              `json:"lastCheck"`
	Suspended    bool               `json:"suspended"`
}

type WatchfolderFilter struct {
	Extensions *WatchfolderFilterExtensions `json:"extensions"`
}

type WatchfolderFilterExtensions struct {
	// File extensions to skip, without leading dot, case-sensitive. Takes precedence over include.
	Exclude []string `json:"exclude" example:"tmp,part"`
	// File extensions to process, without leading dot, case-sensitive. If set, only files with one of these extensions (and not excluded) are processed.
	Include []string `json:"include" example:"mp4,mov,mkv"`
}
