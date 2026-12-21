package model

import (
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

type Task struct {
	OutputFile       *dto.RawResolved       `gorm:"type:jsonb" json:"outputFile"`
	Client           *Client                `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;foreignKey:ClientIdentifier;references:Identifier" json:"-"`
	PostProcessing   *dto.PrePostProcessing `gorm:"type:jsonb" json:"postProcessing"`
	PreProcessing    *dto.PrePostProcessing `gorm:"type:jsonb" json:"preProcessing"`
	Webhooks         *dto.DirectWebhooks    `gorm:"type:jsonb" json:"webhooks"`
	Metadata         *dto.MetadataMap       `gorm:"serializer:json" json:"metadata"`
	Command          *dto.RawResolved       `gorm:"type:jsonb" json:"command"`
	InputFile        *dto.RawResolved       `gorm:"type:jsonb" json:"inputFile"`
	DeletedAt        gorm.DeletedAt         `gorm:"index:idx_tasks_deleted_created,priority:1" json:"-"`
	Name             string                 `json:"name"`
	Source           dto.TaskSource         `json:"source"`
	Status           dto.TaskStatus         `gorm:"index" json:"status"`
	Error            string                 `json:"error"`
	ClientIdentifier string                 `gorm:"index" json:"clientIdentifier"`
	UUID             string                 `gorm:"index" json:"uuid"`
	Batch            string                 `gorm:"index" json:"batch"`
	Labels           []Label                `gorm:"many2many:task_labels;" json:"labels"`
	Priority         uint                   `json:"priority"`
	Retries          int                    `json:"retries"`
	Retried          int                    `json:"retried"`
	Remaining        float64                `json:"remaining"`
	UpdatedAt        int64                  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
	ID               uint                   `gorm:"primarykey" json:"-"`
	Progress         float64                `json:"progress"`
	CreatedAt        int64                  `gorm:"autoCreateTime:milli;index:idx_tasks_deleted_created,priority:2" json:"createdAt"`
	StartedAt        int64                  `json:"startedAt"`
	FinishedAt       int64                  `json:"finishedAt"`
}

func (m *Task) ToDTO() *dto.Task {
	var labels = make([]string, len(m.Labels))
	for i, label := range m.Labels {
		labels[i] = label.Value
	}

	d := &dto.Task{
		UUID: m.UUID,

		Name:  m.Name,
		Batch: m.Batch,

		Command:    m.Command,
		InputFile:  m.InputFile,
		OutputFile: m.OutputFile,

		Metadata: m.Metadata,

		Status:    m.Status,
		Progress:  m.Progress,
		Remaining: m.Remaining,

		Labels:  labels,
		Retries: m.Retries,
		Retried: m.Retried,

		Error: m.Error,

		Source: m.Source,

		Priority: m.Priority,

		Webhooks: m.Webhooks,

		PreProcessing:  m.PreProcessing,
		PostProcessing: m.PostProcessing,

		StartedAt:  m.StartedAt,
		FinishedAt: m.FinishedAt,

		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}

	if m.Client != nil {
		var clientLabels = make([]string, len(m.Client.Labels))
		for i, label := range m.Client.Labels {
			clientLabels[i] = label.Value
		}

		d.Client = &dto.Client{
			Identifier:         m.Client.Identifier,
			Session:            m.Client.Session,
			Cluster:            m.Client.Cluster,
			OS:                 m.Client.OS,
			Arch:               m.Client.Arch,
			Labels:             clientLabels,
			Version:            m.Client.Version,
			MaxConcurrentTasks: m.Client.MaxConcurrentTasks,
			LastSeen:           m.Client.LastSeen,
		}
	}

	return d
}

func (Task) TableName() string {
	return "tasks"
}
