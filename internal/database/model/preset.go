package model

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

type Preset struct {
	CreatedAt      time.Time                 `json:"createdAt"`
	UpdatedAt      time.Time                 `json:"updatedAt"`
	Webhooks       *dto.DirectWebhooks       `gorm:"type:jsonb" json:"webhooks"`
	PostProcessing *dto.NewPrePostProcessing `gorm:"type:jsonb" json:"postProcessing"`
	PreProcessing  *dto.NewPrePostProcessing `gorm:"type:jsonb" json:"preProcessing"`
	DeletedAt      gorm.DeletedAt            `gorm:"index" json:"-"`
	Name           string                    `json:"name"`
	OutputFile     string                    `json:"outputFile"`
	Command        string                    `json:"command"`
	Labels         []Label                   `gorm:"many2many:preset_labels;" json:"labels"`
	UUID           string                    `gorm:"index" json:"uuid"`
	Description    string                    `json:"description"`
	Retries        int                       `json:"retries"`
	Priority       uint                      `json:"priority"`
	ID             uint                      `gorm:"primarykey" json:"-"`
}

func (m *Preset) ToDTO() *dto.Preset {
	var labels = make([]string, len(m.Labels))
	for i, label := range m.Labels {
		labels[i] = label.Value
	}

	return &dto.Preset{
		UUID: m.UUID,

		Command:     m.Command,
		Name:        m.Name,
		Description: m.Description,

		OutputFile: m.OutputFile,

		Priority: m.Priority,

		Webhooks: m.Webhooks,

		Labels:  labels,
		Retries: m.Retries,

		PreProcessing:  m.PreProcessing,
		PostProcessing: m.PostProcessing,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}
}

func (Preset) TableName() string {
	return "presets"
}
