package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxResponseSize caps the response body of the ffmate instance, larger responses are rejected (not cut off)
const maxResponseSize = 10 << 20

// forwardedHeaders are copied from the incoming mcp (http) request to the request against the ffmate instance
var forwardedHeaders = []string{"Authorization", apiKeyHeader}

// apiKeyHeader must match middleware.HeaderAPIKey (not imported to keep the mcp server free of server dependencies)
const apiKeyHeader = "X-API-Key"

// Client calls the REST API of a remote ffmate instance
type Client struct {
	http        *http.Client
	baseURL     string
	credentials string
}

// NewClient creates a client for the ffmate instance at server (eg. http://localhost:3000).
// credentials are optional and only used when the incoming mcp request carries none. They are either
// basic auth credentials (username:password) or an api key (sent as X-API-Key header, api keys never contain a colon).
func NewClient(server string, basePath string, credentials string) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid server url %q (expected eg. http://localhost:3000)", server)
	}
	return &Client{
		http:        &http.Client{Timeout: 60 * time.Second},
		baseURL:     strings.TrimRight(u.String(), "/") + "/" + strings.Trim(basePath, "/"),
		credentials: credentials,
	}, nil
}

// Response is the answer of the ffmate instance
type Response struct {
	Header     http.Header
	Body       []byte
	StatusCode int
}

// OK reports whether ffmate answered with a non-error status
func (r *Response) OK() bool {
	return r.StatusCode < http.StatusBadRequest
}

// Error describes a non-2xx response
func (r *Response) Error() string {
	text := strings.TrimSpace(string(r.Body))
	if text == "" {
		text = http.StatusText(r.StatusCode)
	}
	return fmt.Sprintf("ffmate responded with status %d: %s", r.StatusCode, text)
}

// Do executes the operation with the given arguments against the ffmate instance.
// An error is only returned if no response has been received, non-2xx responses must be checked with [Response.OK].
func (c *Client) Do(ctx context.Context, op *Operation, args map[string]any, incoming http.Header) (*Response, error) {
	req, err := c.newRequest(ctx, op, args)
	if err != nil {
		return nil, err
	}

	if !forwardHeaders(req, incoming) {
		c.setCredentials(req)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach ffmate: %w", err)
	}
	defer res.Body.Close() // nolint:errcheck

	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read ffmate response: %w", err)
	}
	if len(body) > maxResponseSize {
		return nil, fmt.Errorf("the response of ffmate is larger than %d MiB; request less, eg. with a smaller perPage", maxResponseSize>>20)
	}
	return &Response{StatusCode: res.StatusCode, Header: res.Header, Body: body}, nil
}

// Call executes the operation with the given tool arguments and converts the response into a tool result.
// Failures (invalid arguments, unreachable instance, non-2xx responses) are reported as tool errors, so the model can see them.
func (c *Client) Call(ctx context.Context, op *Operation, args map[string]any, incoming http.Header) *mcp.CallToolResult {
	res, err := c.Do(ctx, op, args, incoming)
	if err != nil {
		return toolError(err.Error())
	}
	if !res.OK() {
		return toolError(tailError(res.Error()))
	}
	return newResult(op, args, res)
}

func (c *Client) newRequest(ctx context.Context, op *Operation, args map[string]any) (*http.Request, error) {
	path := op.Path
	for _, name := range op.PathParams {
		v, ok := args[name]
		if !ok || v == nil {
			return nil, fmt.Errorf("missing required argument %q", name)
		}
		s := stringify(v)
		if s == "" {
			return nil, fmt.Errorf("argument %q must not be empty", name)
		}
		path = strings.ReplaceAll(path, "{"+name+"}", url.PathEscape(s))
	}

	query := url.Values{}
	for _, name := range op.QueryParams {
		if v, ok := args[name]; ok && v != nil {
			query.Set(name, stringify(v))
		}
	}

	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var body io.Reader
	if op.BodyFlattened {
		// the fields of the body are arguments of the tool
		fields := map[string]any{}
		for _, name := range op.BodyFields {
			if v, ok := args[name]; ok {
				fields[name] = v
			}
		}
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		body = bytes.NewReader(b)
	} else if op.HasBody {
		if v, ok := args[bodyArgument]; ok {
			b, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("invalid argument %q: %w", bodyArgument, err)
			}
			body = bytes.NewReader(b)
		}
	}

	req, err := http.NewRequestWithContext(ctx, op.Method, target, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *Client) setCredentials(req *http.Request) {
	if c.credentials == "" {
		return
	}
	if username, password, ok := strings.Cut(c.credentials, ":"); ok {
		req.SetBasicAuth(username, password)
		return
	}
	req.Header.Set(apiKeyHeader, c.credentials)
}

// forwardHeaders copies the credentials of the incoming mcp request and reports whether any were present.
// Accepted are basic auth (Authorization: Basic ...) or an api key (X-API-Key: ... or Authorization: Bearer ...).
// ffmate does not know bearer tokens, so those are passed on as X-API-Key.
func forwardHeaders(req *http.Request, incoming http.Header) bool {
	forwarded := false
	for _, name := range forwardedHeaders {
		v := incoming.Get(name)
		if v == "" {
			continue
		}
		forwarded = true
		if scheme, token, ok := strings.Cut(v, " "); ok && name == "Authorization" && strings.EqualFold(scheme, "Bearer") {
			if req.Header.Get(apiKeyHeader) == "" {
				req.Header.Set(apiKeyHeader, strings.TrimSpace(token))
			}
			continue
		}
		req.Header.Set(name, v)
	}
	return forwarded
}

// stringify formats a json value for use in a path or query string (json numbers are float64)
func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func toolError(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		IsError: true,
	}
}
