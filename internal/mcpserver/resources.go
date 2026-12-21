package mcpserver

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed guides/*.md
var guideFiles embed.FS

const (
	guideScheme = "ffmate://docs/"
	// guideTTL is how long clients may cache a guide: they change only with an update of ffmate
	guideTTL = 24 * time.Hour

	presetTemplate = "ffmate://presets/{uuid}"
	taskTemplate   = "ffmate://tasks/{uuid}"
)

// guide is a static reference document, embedded into the binary
type guide struct {
	uri         string
	file        string
	name        string
	title       string
	description string
	priority    float64
}

var guides = []guide{
	{
		uri: guideScheme + "commands", file: "guides/commands.md", name: "commands", title: "FFmate commands",
		description: "How to write FFmpeg commands for FFmate: arguments, chaining with &&, paths, presets, scripts, retries, priority and labels.",
		priority:    1,
	},
	{
		uri: guideScheme + "wildcards", file: "guides/wildcards.md", name: "wildcards", title: "FFmate wildcards",
		description: "All ${...} wildcards for commands, paths and scripts, including ${METADATA_<path>}.",
		priority:    0.8,
	},
}

// liveResource is an ffmate entity (or a list of them), read with a GET operation of the spec
type liveResource struct {
	uri         string // a uri, or a uri template with {uuid}
	operation   string
	name        string
	title       string
	description string
}

var liveResources = []liveResource{
	{uri: "ffmate://presets", operation: "listPresets", name: "presets", title: "Presets", description: "The presets of FFmate (first 100)."},
	{uri: "ffmate://watchfolders", operation: "listWatchfolders", name: "watchfolders", title: "Watchfolders", description: "The watchfolders of FFmate (first 100)."},
	{uri: presetTemplate, operation: "getPreset", name: "preset", title: "Preset", description: "A preset of FFmate."},
	{uri: taskTemplate, operation: "getTask", name: "task", title: "Task", description: "A task of FFmate, with its resolved command, status, progress and error."},
}

// resources serves the guides and live ffmate entities as mcp resources, the prompts and the completion of their
// arguments
type resources struct {
	client     *Client
	operations map[string]*Operation
}

func newResources(spec *Spec, client *Client) *resources {
	r := &resources{client: client, operations: map[string]*Operation{}}
	for i := range spec.Operations {
		r.operations[spec.Operations[i].ID] = &spec.Operations[i]
	}
	return r
}

func (r *resources) register(server *mcp.Server) error {
	for _, g := range guides {
		text, err := guideFiles.ReadFile(g.file)
		if err != nil {
			return fmt.Errorf("failed to read guide %s: %w", g.file, err)
		}
		server.AddResource(&mcp.Resource{
			URI:         g.uri,
			Name:        g.name,
			Title:       g.title,
			Description: g.description,
			MIMEType:    "text/markdown",
			Size:        int64(len(text)),
			Annotations: &mcp.Annotations{Audience: []mcp.Role{"assistant"}, Priority: g.priority},
		}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/markdown", Text: string(text)}}}, nil
		})
	}

	for _, res := range liveResources {
		op := r.operations[res.operation]
		if op == nil {
			// the operation is not offered (x-mcp-ignore)
			continue
		}
		handler := r.readHandler(op, res.uri)
		if strings.Contains(res.uri, "{uuid}") {
			server.AddResourceTemplate(&mcp.ResourceTemplate{
				URITemplate: res.uri,
				Name:        res.name,
				Title:       res.title,
				Description: res.description,
				MIMEType:    "application/json",
			}, handler)
			continue
		}
		server.AddResource(&mcp.Resource{
			URI:         res.uri,
			Name:        res.name,
			Title:       res.title,
			Description: res.description,
			MIMEType:    "application/json",
		}, handler)
	}
	return nil
}

// readHandler reads a live resource from ffmate with the credentials of the mcp request
func (r *resources) readHandler(op *Operation, uri string) mcp.ResourceHandler {
	prefix, _, isTemplate := strings.Cut(uri, "{uuid}")
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		args := map[string]any{}
		if isTemplate {
			uuid := strings.TrimPrefix(req.Params.URI, prefix)
			if uuid == "" || strings.ContainsAny(uuid, "/?#") {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			args["uuid"] = uuid
		}

		res, err := r.client.Do(ctx, op, args, requestHeader(req.Extra))
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		switch {
		case res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotFound:
			// ffmate answers unknown uuids with 400
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		case !res.OK():
			return nil, responseError(res)
		}

		v, ok := parseJSON(res.Body)
		if !ok {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "unexpected response of ffmate"}
		}
		v = trimErrors(v)
		if trimmed, _, _, ok := trimList(v, maxResultSize); ok {
			v = trimmed
		}
		text, err := json.Marshal(v)
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(text)}}}, nil
	}
}

func requestHeader(extra *mcp.RequestExtra) http.Header {
	if extra == nil {
		return nil
	}
	return extra.Header
}

// setCacheable sets the caching hints of the results that carry them: lists (tools, resources, prompts) and the
// server info are the same for all clients, guides change only with ffmate, live resources depend on the
// credentials and change any time
func setCacheable(_ context.Context, req mcp.Request, c *mcp.Cacheable) {
	if read, ok := req.(*mcp.ReadResourceRequest); ok {
		if strings.HasPrefix(read.Params.URI, guideScheme) {
			c.TTLMs = int(guideTTL.Milliseconds())
			c.CacheScope = "public"
			return
		}
		c.TTLMs = 0
		c.CacheScope = "private"
		return
	}
	c.TTLMs = int(cacheTTL.Milliseconds())
	c.CacheScope = "public"
}
