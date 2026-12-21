package dto

import "time"

type APIKeyAccess string

const (
	APIKeyAccessRead  APIKeyAccess = "read"
	APIKeyAccessWrite APIKeyAccess = "write"
)

type NewAPIKey struct {
	// Human-readable name for the API key (max 255 characters).
	Name string `json:"name" validate:"required" minLength:"1" maxLength:"255" example:"CI transcoding bot"`
	// Access level: 'read' allows GET endpoints only; 'write' allows full API access except API key management.
	Access APIKeyAccess `json:"access" validate:"required"`
}

type APIKey struct {
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	UUID      string       `json:"uuid"`
	Name      string       `json:"name"`
	Access    APIKeyAccess `json:"access"`
	Prefix    string       `json:"prefix"`
}

// CreatedAPIKey is returned once on creation (and rotation) and is the only time the plain key is exposed
type CreatedAPIKey struct {
	APIKey
	Key string `json:"key"`
}
