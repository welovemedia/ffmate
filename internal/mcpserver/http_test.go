package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const toolsCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"c","version":"1.0"},"io.modelcontextprotocol/clientCapabilities":{}},"name":"getVersion","arguments":{}}}`

func newHTTPServer(t *testing.T, ffmateURL string, opts HTTPOptions) *httptest.Server {
	t.Helper()
	server, err := New(Options{Server: ffmateURL, Version: "test"})
	require.NoError(t, err)
	handler, err := NewHTTPHandler(server, opts)
	require.NoError(t, err)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func postToolsCall(ctx context.Context, url string, header map[string]string) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(toolsCall))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", "getVersion")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return http.DefaultClient.Do(req)
}

func TestHTTPRejectsCrossOriginRequests(t *testing.T) {
	ffmate, last := newFFmate(t, http.StatusOK, `{"version":"1"}`)
	srv := newHTTPServer(t, ffmate.URL, HTTPOptions{AllowedOrigins: []string{"https://trusted.example"}})

	res, err := postToolsCall(context.Background(), srv.URL, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusForbidden, res.StatusCode, "untrusted origin")
	assert.Empty(t, last().URI, "the tool has not been called")

	res, err = postToolsCall(context.Background(), srv.URL, map[string]string{"Origin": "https://trusted.example", "Sec-Fetch-Site": "cross-site"})
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode, "allowed origin")

	res, err = postToolsCall(context.Background(), srv.URL, nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode, "non-browser clients send no origin")
	assert.Contains(t, res.Header.Get("Content-Type"), "application/json", "plain json responses")
	_ = res.Body.Close()
}

func TestNewHTTPHandlerRejectsInvalidOrigin(t *testing.T) {
	server, err := New(Options{Server: "http://127.0.0.1:1", Version: "test"})
	require.NoError(t, err)
	_, err = NewHTTPHandler(server, HTTPOptions{AllowedOrigins: []string{"not an origin"}})
	assert.Error(t, err)
}

func TestHTTPCancelsDownstreamRequestOnDisconnect(t *testing.T) {
	var canceled atomic.Bool
	started := make(chan struct{})
	ffmate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			canceled.Store(true)
		case <-time.After(10 * time.Second):
			_, _ = w.Write([]byte(`{"version":"slow"}`))
		}
	}))
	t.Cleanup(ffmate.Close)
	srv := newHTTPServer(t, ffmate.URL, HTTPOptions{})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	res, err := postToolsCall(ctx, srv.URL, nil)
	if err == nil {
		_ = res.Body.Close()
	}
	assert.Error(t, err)
	assert.Eventually(t, canceled.Load, 5*time.Second, 10*time.Millisecond, "the request to ffmate is canceled with the mcp request")
}
