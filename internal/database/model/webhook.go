package model

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

type Webhook struct {
	CreatedAt time.Time        `json:"createdAt"`
	UpdatedAt time.Time        `json:"updatedAt"`
	DeletedAt gorm.DeletedAt   `gorm:"index" json:"-"`
	UUID      string           `gorm:"index" json:"uuid"`
	Event     dto.WebhookEvent `json:"event"`
	URL       string           `json:"url"`
	ID        uint             `gorm:"primarykey" json:"-"`
}

func (m *Webhook) ToDTO() *dto.Webhook {
	return &dto.Webhook{
		Event: m.Event,
		URL:   m.URL,

		UUID: m.UUID,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}
}
