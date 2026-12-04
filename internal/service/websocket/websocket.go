package websocket

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/lib/pq"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"gorm.io/gorm"
	"goyave.dev/goyave/v5/websocket"
)

type WebsocketSubject = string

const (
	TaskCreated WebsocketSubject = "task:created"
	TaskUpdated WebsocketSubject = "task:updated"
	TaskDeleted WebsocketSubject = "task:deleted"

	PresetCreated WebsocketSubject = "preset:created"
	PresetUpdated WebsocketSubject = "preset:updated"
	PresetDeleted WebsocketSubject = "preset:deleted"

	WatchfolderCreated WebsocketSubject = "watchfolder:created"
	WatchfolderUpdated WebsocketSubject = "watchfolder:updated"
	WatchfolderDeleted WebsocketSubject = "watchfolder:deleted"

	WebhookCreated WebsocketSubject = "webhook:created"
	WebhookUpdated WebsocketSubject = "webhook:updated"
	WebhookDeleted WebsocketSubject = "webhook:deleted"

	WebhookExecutionCreated WebsocketSubject = "webhookExecution:created"

	SettingsUpdated WebsocketSubject = "settings:updated"

	ClientUpdated WebsocketSubject = "client:updated"

	Log WebsocketSubject = "log:created"
)

var (
	connections = make(map[string]*websocket.Conn)
	mu          = sync.Mutex{}
)

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	s := &Service{
		db: db,
	}

	// process broadcast queue
	go s.processBroadcastQueue()

	return s
}

func (s *Service) Add(uuid string, c *websocket.Conn) {
	mu.Lock()
	defer mu.Unlock()
	if _, exists := connections[uuid]; !exists {
		metrics.WebsocketConnections.Inc()
	}
	connections[uuid] = c
	metrics.WebsocketConnects.Inc()
}

func (s *Service) Remove(uuid string) {
	mu.Lock()
	defer mu.Unlock()
	if _, exists := connections[uuid]; exists {
		delete(connections, uuid)
		metrics.WebsocketConnections.Dec()
	}
	metrics.WebsocketDisconnects.Inc()
}

/**
 * Broadcast
 */

type broadcastMessage struct {
	msg     any
	subject WebsocketSubject
}

var broadcastQueue = make(chan broadcastMessage, 1000)

func (s *Service) Broadcast(subject WebsocketSubject, msg any) {
	select {
	case broadcastQueue <- broadcastMessage{msg, subject}:
	default:
		metrics.WebsocketDropped.WithLabelValues("local").Inc()
		debug.Websocket.Debug("dropped local broadcast due to blocked channel (full)")
	}

	if subject != Log && isCluster {
		select {
		case notifyQueue <- &ClusterUpdate{Subject: subject, Payload: msg, Client: session}:
		default:
			metrics.WebsocketDropped.WithLabelValues("cluster").Inc()
			debug.Websocket.Debug("dropped cluster broadcast due to blocked channel (full)")
		}
	}
}

func (s *Service) processBroadcastQueue() {
	for b := range broadcastQueue {
		s.broadcastLocal(b.subject, b.msg)
	}
}

func (s *Service) broadcastLocal(subject WebsocketSubject, msg any) {
	mu.Lock()
	defer mu.Unlock()
	for _, c := range connections {
		_ = c.WriteJSON(map[string]any{"subject": subject, "payload": msg})
		metrics.WebsocketMessages.Inc()
	}
}

/**
 * Cluster broadcasting
 */

type ClusterUpdate struct {
	Subject WebsocketSubject `json:"subject"`
	Payload any              `json:"payload"`
	Client  string           `json:"client"`
}

var notifyQueue = make(chan *ClusterUpdate, 1000)
var isCluster = false
var session = ""

func (s *Service) InitCluster() {
	session = cfg.GetString("ffmate.session")
	isCluster = true
	go s.listenCluster()
	go s.notifyCluster()
}

func (s *Service) listenCluster() {
	listener := pq.NewListener(cfg.GetString("ffmate.database"), 10*time.Second, time.Minute, func(event pq.ListenerEventType, err error) {
		metrics.ClusterListenerEvents.WithLabelValues(listenerEventName(event)).Inc()
		if err != nil {
			debug.Websocket.Error("listener error:", err)
		}
	})

	// Listen on the same channel used by notifyCluster
	if err := listener.Listen("ffmate"); err != nil {
		debug.Websocket.Error("failed to listen on channel:", err)
		return
	}

	debug.Log.Info("cluster listener started")
	for {
		select {
		case n := <-listener.Notify:
			if n == nil {
				continue
			}

			metrics.ClusterNotifyBytes.WithLabelValues("received").Add(float64(len(n.Extra)))
			compressed, err := base64.StdEncoding.DecodeString(n.Extra)
			if err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("decode").Inc()
				debug.Websocket.Error("failed to decode notification: %v", err)
				continue
			}
			decompressed, err := s.decompressPayload(compressed)
			if err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("decompress").Inc()
				debug.Websocket.Error("failed to decompress notification: %v", err)
				continue
			}

			var payload ClusterUpdate
			if err := json.Unmarshal(decompressed, &payload); err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("parse").Inc()
				debug.Websocket.Error("failed to parse notification: %v", err)
				continue
			}

			if payload.Client != session {
				metrics.ClusterNotifyReceived.Inc()
				debug.Websocket.Debug("> %s from %s (size: %db)", payload.Subject, payload.Client, len(n.Extra))

				// remove self from external clients
				if payload.Subject == string(ClientUpdated) {
					delete(payload.Payload.(map[string]any), "self")
				}

				select {
				case broadcastQueue <- broadcastMessage{payload.Payload, payload.Subject}:
				default:
					metrics.WebsocketDropped.WithLabelValues("local").Inc()
					debug.Websocket.Warn("dropped local broadcast due to blocked channel (full)")
				}
			}

		case <-time.After(90 * time.Second):
			go listener.Ping() // nolint:errcheck
		}
	}
}

func (s *Service) notifyCluster() {
	debug.Log.Info("cluster notifier started")
	go func() {
		for update := range notifyQueue {
			payloadBytes, err := json.Marshal(update)
			// errors must not end this loop (return), otherwise all further cluster notifications are lost
			if err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("marshal").Inc()
				debug.Websocket.Error("failed to marshal message: %v", err)
				continue
			}

			compressed, err := s.compressPayload(payloadBytes)
			if err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("compress").Inc()
				debug.Websocket.Error("failed to compress message: %v", err)
				continue
			}

			encoded := base64.StdEncoding.EncodeToString(compressed)

			sql := `SELECT pg_notify('ffmate', ?)`
			if err := s.db.Exec(sql, encoded).Error; err != nil {
				metrics.ClusterNotifyErrors.WithLabelValues("send").Inc()
				debug.Websocket.Error("failed to send cluster notification: %v", err)
				continue
			}
			metrics.ClusterNotifySent.Inc()
			metrics.ClusterNotifyBytes.WithLabelValues("sent").Add(float64(len(encoded)))

			debug.Websocket.Debug("< %s from %s (size: %db/%d%s)", update.Subject, update.Client, len(encoded), len(compressed)*100/len(payloadBytes), "%")
		}
	}()
}

// listenerEventName maps a LISTEN connection event to its metric label
func listenerEventName(event pq.ListenerEventType) string {
	switch event {
	case pq.ListenerEventConnected:
		return "connected"
	case pq.ListenerEventDisconnected:
		return "disconnected"
	case pq.ListenerEventReconnected:
		return "reconnected"
	case pq.ListenerEventConnectionAttemptFailed:
		return "connection_attempt_failed"
	}
	return "unknown"
}

func (s *Service) compressPayload(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	_ = w.Close()
	return buf.Bytes(), nil
}

func (s *Service) decompressPayload(data []byte) ([]byte, error) {
	r := brotli.NewReader(bytes.NewReader(data))
	return io.ReadAll(r)
}

func (s *Service) Name() string {
	return service.Websocket
}
