package model

import (
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

type Client struct {
	Identifier string `gorm:"primaryKey" json:"identifier"`

	Session string  `json:"-"` // identifies the running process, never part of a backup
	Cluster string  `json:"cluster"`
	Labels  []Label `gorm:"many2many:client_labels;" json:"labels"`

	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	Version            string `json:"version"`
	FFMpeg             string `json:"ffmpeg"`
	MaxConcurrentTasks int    `json:"maxConcurrentTasks"`

	LastSeen int64 `json:"lastSeen"`
	// StoppedAt is set when the instance has been stopped cleanly; 0 while it is running
	StoppedAt int64 `json:"stoppedAt"`
}

func (c *Client) ToDTO() *dto.Client {
	var labels = make([]string, len(c.Labels))
	for i, label := range c.Labels {
		labels[i] = label.Value
	}

	client := &dto.Client{
		Identifier:         c.Identifier,
		Session:            c.Session,
		Cluster:            c.Cluster,
		OS:                 c.OS,
		Arch:               c.Arch,
		Labels:             labels,
		Version:            c.Version,
		FFMpeg:             c.FFMpeg,
		MaxConcurrentTasks: c.MaxConcurrentTasks,
		LastSeen:           c.LastSeen,
		StoppedAt:          c.StoppedAt,
	}

	if c.Session == cfg.GetString("ffmate.session") {
		client.Self = true
	}

	return client
}

func (Client) TableName() string {
	return "client"
}
