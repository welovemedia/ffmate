package model

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

type WebhookExecution struct {
	CreatedAt time.Time            `json:"createdAt"`
	UpdatedAt time.Time            `json:"updatedAt"`
	Request   *dto.WebhookRequest  `gorm:"json" json:"request"`
	Response  *dto.WebhookResponse `gorm:"json" json:"response"`
	DeletedAt gorm.DeletedAt       `gorm:"index" json:"-"`
	UUID      string               `gorm:"index" json:"uuid"`
	Event     dto.WebhookEvent     `json:"event"`
	URL       string               `json:"url"`
	ID        uint                 `gorm:"primarykey" json:"-"`
}

func (m *WebhookExecution) ToDTO() *dto.WebhookExecution {
	return &dto.WebhookExecution{
		UUID: m.UUID,

		Event: m.Event,
		URL:   m.URL,

		Request:  m.Request,
		Response: m.Response,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}
}

func (WebhookExecution) TableName() string {
	return "webhookExecution"
}
