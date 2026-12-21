package model

import (
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

type Watchfolder struct {
	Filter       *dto.WatchfolderFilter `json:"filter"`
	DeletedAt    gorm.DeletedAt         `gorm:"index" json:"-"`
	Error        string                 `json:"error"`
	Preset       string                 `json:"preset"`
	UUID         string                 `gorm:"index" json:"uuid"`
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	Path         string                 `json:"path"`
	Interval     int                    `json:"interval"`
	GrowthChecks int                    `json:"growthChecks"`
	ID           uint                   `gorm:"primarykey" json:"-"`
	UpdatedAt    int64                  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
	LastRun      int64                  `json:"lastRun"`
	CreatedAt    int64                  `gorm:"autoCreateTime:milli" json:"createdAt"`
	LastCheck    int64                  `json:"lastCheck"`
	Labels       []Label                `gorm:"many2many:watchfolder_labels;" json:"labels"`
	Suspended    bool                   `json:"suspended"`
}

func (m *Watchfolder) ToDTO() *dto.Watchfolder {
	var labels = make([]string, len(m.Labels))
	for i, label := range m.Labels {
		labels[i] = label.Value
	}

	return &dto.Watchfolder{
		UUID: m.UUID,

		Name:        m.Name,
		Description: m.Description,

		Path:         m.Path,
		Interval:     m.Interval,
		GrowthChecks: m.GrowthChecks,

		Preset: m.Preset,
		Labels: labels,

		Filter: m.Filter,

		Suspended: m.Suspended,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,

		Error:     m.Error,
		LastCheck: m.LastCheck,
	}
}

func (Watchfolder) TableName() string {
	return "watchfolder"
}
