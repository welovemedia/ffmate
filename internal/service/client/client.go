package client

import (
	"runtime"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"github.com/welovemedia/ffmate/v2/internal/service/websocket"
)

type Repository interface {
	List(page int, perPage int) (*[]model.Client, int64, error)
	Save(client *model.Client) (*model.Client, error)
	First() (*model.Client, error)
	Self(identifier string) (*model.Client, error)
	MarkStopped(identifier string, session string, at int64) error
}

type Service struct {
	repository       Repository
	websocketService *websocket.Service
	version          string

	// client is the client info of this instance, set by UpdateClientInfo
	client *model.Client
	// stopped is set on a clean shutdown; no heartbeat is written after it
	stopped atomic.Bool
}

func NewService(repository *repository.Client, version string, websocketService *websocket.Service) *Service {
	s := &Service{
		repository:       repository,
		version:          version,
		websocketService: websocketService,
	}

	// periodically update client info
	s.UpdateClientInfo(true)

	return s
}

func (s *Service) List(page int, perPage int) (*[]model.Client, int64, error) {
	return s.repository.List(page, perPage)
}

// hydrate newClient and safe to database
func (s *Service) save(newClient *model.Client) (*model.Client, error) {
	c := &model.Client{
		Identifier: newClient.Identifier,
		Session:    newClient.Session,
		Cluster:    newClient.Cluster,
		Labels:     newClient.Labels,

		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		Version:            s.version,
		FFMpeg:             ffmpegPath(),
		MaxConcurrentTasks: cfg.GetInt("ffmate.maxConcurrentTasks"),
		LastSeen:           time.Now().UnixMilli(),
	}

	nc, err := s.repository.Save(c)
	if err != nil {
		debug.Task.Error("failed to save client in database: %v", err)
	}
	if nc != nil {
		s.websocketService.Broadcast(websocket.ClientUpdated, nc.ToDTO())
	}

	return c, err
}

// ffmpegPath returns the resolved ffmpeg path, or an empty string if ffmpeg has not been found
func ffmpegPath() string {
	if !cfg.GetBool("ffmate.isFFmpeg") {
		return ""
	}
	return cfg.GetString("ffmate.ffmpeg")
}

func (s *Service) first() (*model.Client, error) {
	return s.repository.First()
}

// UpdateClientInfo saves client initially and start update loop
func (s *Service) UpdateClientInfo(startLoop bool) {
	var labels = make([]model.Label, len(cfg.GetStringSlice("ffmate.labels")))
	for i, label := range cfg.GetStringSlice("ffmate.labels") {
		labels[i] = model.Label{Value: label}
	}

	client := &model.Client{
		Identifier: cfg.GetString("ffmate.identifier"),
		Session:    cfg.GetString("ffmate.session"),
		Cluster:    uuid.NewString(),
		Labels:     labels,
	}
	debug.Client.Debug("initiated client as '%s'", client.Identifier)

	first, err := s.first()
	if err == nil && first != nil {
		client.Cluster = first.Cluster
	}
	// used by the ffmate_info metric and telemetry
	cfg.Set("ffmate.cluster", client.Cluster)

	// save client initially
	s.client = client
	s.saveClient(client)

	// re-save client periodically
	if startLoop {
		go func() {
			for {
				time.Sleep(15 * time.Second)
				s.saveClient(client)
			}
		}()
	}
}

// save the client to the database
func (s *Service) saveClient(c *model.Client) {
	if s.stopped.Load() {
		return
	}
	var err error
	_, err = s.save(c)
	if err != nil {
		debug.Log.Error("failed to save client: %v", err)
		return
	}
	debug.Client.Debug("client info updated")
}

// Refresh re-saves the client info immediately (e.g. after ffmpeg has been found)
func (s *Service) Refresh() {
	if s.client != nil {
		s.saveClient(s.client)
	}
}

// Stop marks this instance as cleanly stopped, so it is not reported as offline (crashed) afterwards.
// It is called on shutdown; no heartbeat is written after it.
func (s *Service) Stop() {
	s.stopped.Store(true)
	if err := s.repository.MarkStopped(cfg.GetString("ffmate.identifier"), cfg.GetString("ffmate.session"), time.Now().UnixMilli()); err != nil {
		debug.Client.Error("failed to mark client as stopped: %v", err)
	}
}

func (s *Service) Name() string {
	return service.Client
}
