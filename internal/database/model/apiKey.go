package model

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/dto"
)

type APIKey struct {
	CreatedAt time.Time        `json:"createdAt"`
	UpdatedAt time.Time        `json:"updatedAt"`
	UUID      string           `gorm:"uniqueIndex" json:"uuid"`
	Name      string           `json:"name"`
	Access    dto.APIKeyAccess `json:"access"`
	Prefix    string           `json:"prefix"`
	KeyHash   string           `gorm:"uniqueIndex" json:"keyHash"` // sha256 (hex) of the plain key, the plain key is never stored
	ID        uint             `gorm:"primarykey" json:"-"`
}

func (m *APIKey) ToDTO() *dto.APIKey {
	return &dto.APIKey{
		UUID:   m.UUID,
		Name:   m.Name,
		Access: m.Access,
		Prefix: m.Prefix,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}
}

func (APIKey) TableName() string {
	return "api_keys"
}
