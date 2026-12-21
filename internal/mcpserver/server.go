package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/docs"
)

const instructions = `This server exposes the REST API of an ffmate instance (%s) as tools.
ffmate is %s: it queues and runs ffmpeg tasks and manages presets, watchfolders, webhooks and settings.
Tasks run asynchronously: create them with createTask or createBatch, then use getTask or getBatch to follow their progress.`

// Options configure the mcp server
type Options struct {
	// Server is the url of the ffmate instance (eg. http://localhost:3000)
	Server string
	// BasicAuth holds the credentials used against the ffmate instance when the mcp request carries none:
	// either username:password or an api key
	BasicAuth string
	// Version is reported to mcp clients
	Version string
}

// LoadSpec parses the swagger document that is embedded into this binary
func LoadSpec() (*Spec, error) {
	return ParseSpec([]byte(docs.SwaggerInfo.ReadDoc()))
}

// New creates an mcp server that offers one tool per operation of the embedded ffmate api spec
func New(opts Options) (*mcp.Server, error) {
	spec, err := LoadSpec()
	if err != nil {
		return nil, err
	}

	client, err := NewClient(opts.Server, spec.BasePath, opts.BasicAuth)
	if err != nil {
		return nil, err
	}

	tasks, err := newTasks(spec, client)
	if err != nil {
		return nil, err
	}

	serverOpts := &mcp.ServerOptions{Instructions: fmt.Sprintf(instructions, opts.Server, spec.Description)}
	if tasks != nil {
		// tools are added by the sdk, the (deprecated) logging capability of its defaults is not used by this server
		serverOpts.Capabilities = &mcp.ServerCapabilities{}
		serverOpts.Capabilities.AddExtension(tasksExtension, nil)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "ffmate", Title: "ffmate", Version: opts.Version}, serverOpts)

	for i := range spec.Operations {
		op := &spec.Operations[i]
		server.AddTool(newTool(op), newHandler(op, client))
	}

	if tasks != nil {
		if err := tasks.register(server); err != nil {
			return nil, err
		}
		debug.MCP.Debug("enabled the tasks extension for %d tools", len(tasks.operations))
	}

	debug.MCP.Debug("registered %d tools for ffmate instance %s", len(spec.Operations), opts.Server)
	return server, nil
}

func newTool(op *Operation) *mcp.Tool {
	// the summary is used as title, the description should therefore add details
	description := op.Description
	if description == "" {
		description = op.Summary
	}

	// all hints are explicit: an omitted destructiveHint or openWorldHint defaults to true
	destructive, openWorld := op.Hints.Destructive, op.Hints.OpenWorld
	annotations := &mcp.ToolAnnotations{
		Title:           op.Summary,
		ReadOnlyHint:    op.Hints.ReadOnly,
		DestructiveHint: &destructive,
		IdempotentHint:  op.Hints.Idempotent,
		OpenWorldHint:   &openWorld,
	}

	return &mcp.Tool{
		Name:        op.ID,
		Title:       op.Summary,
		Description: description,
		InputSchema: op.InputSchema,
		// results carry the response of ffmate as structured content
		OutputSchema: op.OutputSchema,
		Annotations:  annotations,
	}
}

func newHandler(op *Operation, client *Client) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := map[string]any{}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
		}

		var incoming http.Header
		if req.Extra != nil {
			incoming = req.Extra.Header
		}

		debug.MCP.Debug("calling tool %s (%s %s)", op.ID, op.Method, op.Path)
		return client.Call(ctx, op, args, incoming), nil
	}
}
