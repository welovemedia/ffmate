package controller

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service"
	websocketSvc "github.com/welovemedia/ffmate/v2/internal/service/websocket"
	"github.com/welovemedia/ffmate/v2/testsuite"
)

func dialWebsocket(t *testing.T, ts *httptest.Server) *websocket.Conn {
	u, _ := url.Parse(ts.URL)
	u.Scheme = "ws"
	u.Path = "/api/v1/ws"
	conn, resp, err := websocket.DefaultDialer.Dial(u.String(), nil)
	require.NoError(t, err, "failed to connect to websocket")
	defer resp.Body.Close() // nolint:errcheck
	require.Equal(t, 101, resp.StatusCode, "expected websocket upgrade success")
	return conn
}

// readSubject reads messages until count messages with the given subject arrived or the deadline passes.
func readSubject(conn *websocket.Conn, subject string, count int, deadline time.Duration) int {
	_ = conn.SetReadDeadline(time.Now().Add(deadline))
	received := 0
	for received < count {
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var msg struct {
			Subject string `json:"subject"`
		}
		if json.Unmarshal(data, &msg) == nil && msg.Subject == subject {
			received++
		}
	}
	return received
}

func waitForConnections(t *testing.T, expected float64) {
	t.Helper()
	assert.Eventually(t, func() bool {
		return testutil.ToFloat64(metrics.WebsocketConnections) == expected
	}, 5*time.Second, 10*time.Millisecond, "websocket connections gauge")
}

func TestWebsocketBroadcast(t *testing.T) {
	server := testsuite.InitServer(t)
	ts := httptest.NewServer(server.Router())
	defer ts.Close()

	before := testutil.ToFloat64(metrics.WebsocketConnections)
	conn := dialWebsocket(t, ts)
	defer conn.Close() // nolint:errcheck
	waitForConnections(t, before+1)

	svc := server.Service(service.Websocket).(*websocketSvc.Service)
	svc.Broadcast(websocketSvc.TaskCreated, "moo")
	assert.Equal(t, 1, readSubject(conn, websocketSvc.TaskCreated, 1, 5*time.Second))
}

func TestWebsocketDisconnectIsCounted(t *testing.T) {
	server := testsuite.InitServer(t)
	ts := httptest.NewServer(server.Router())
	defer ts.Close()

	before := testutil.ToFloat64(metrics.WebsocketConnections)
	disconnects := testutil.ToFloat64(metrics.WebsocketDisconnects)
	for range 3 {
		conn := dialWebsocket(t, ts)
		_ = conn.Close()
	}
	waitForConnections(t, before)
	assert.Eventually(t, func() bool {
		return testutil.ToFloat64(metrics.WebsocketDisconnects) == disconnects+3
	}, 5*time.Second, 10*time.Millisecond, "websocket disconnects counter")
}

func TestWebsocketStalledClientDoesNotBlockOthers(t *testing.T) {
	server := testsuite.InitServer(t)
	ts := httptest.NewServer(server.Router())
	defer ts.Close()

	before := testutil.ToFloat64(metrics.WebsocketConnections)
	stalled := dialWebsocket(t, ts) // never reads
	defer stalled.Close()           // nolint:errcheck
	reader := dialWebsocket(t, ts)
	defer reader.Close() // nolint:errcheck
	waitForConnections(t, before+2)

	// enough data to fill the socket buffers of the stalled client many times over
	svc := server.Service(service.Websocket).(*websocketSvc.Service)
	payload := strings.Repeat("x", 128*1024)
	const messages = 200
	done := make(chan int)
	go func() { done <- readSubject(reader, websocketSvc.PresetCreated, messages, 20*time.Second) }()
	for range messages {
		svc.Broadcast(websocketSvc.PresetCreated, payload)
		time.Sleep(time.Millisecond)
	}
	assert.Equal(t, messages, <-done, "reading client receives every message")
}
