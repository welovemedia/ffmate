package mcpserver

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTPOptions configure the streamable http transport
type HTTPOptions struct {
	// AllowedOrigins are browser origins (eg. https://app.example.com) allowed to send cross-origin requests
	AllowedOrigins []string
}

// logger reports internal errors of the sdk (dropped responses, json-rpc errors) on stderr
var logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

// NewHTTPHandler serves the mcp server over the streamable http transport.
//
// Cross-origin requests (Origin / Sec-Fetch-Site headers of browsers) are rejected with 403 unless their origin is
// allowed, which protects against DNS rebinding. Closing the request cancels the tool call, including the request
// to the ffmate instance.
func NewHTTPHandler(server *mcp.Server, opts HTTPOptions) (http.Handler, error) {
	protection := http.NewCrossOriginProtection()
	for _, origin := range opts.AllowedOrigins {
		if err := protection.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("invalid allowed origin %q: %w", origin, err)
		}
	}

	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			// the mcp server keeps no state (credentials are taken from every request, tasks live in ffmate), so the
			// transport is stateless as well: no sessions to keep in memory, and required for protocol 2026-07-28
			Stateless: true,
			// tool calls are short request / response proxies: plain json instead of an sse stream
			JSONResponse:                 true,
			PropagateRequestCancellation: true,
			Logger:                       logger,
		},
	)
	return protection.Handler(handler), nil
}
