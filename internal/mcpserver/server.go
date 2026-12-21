package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/docs"
)

// instructions guide models in using the tools. They are static: the url of the ffmate instance is internal
// and not exposed to mcp clients.
const instructions = `FFmate queues and runs FFmpeg tasks and manages presets, watchfolders, webhooks, clients, settings, and API keys.
Details: resources ffmate://docs/commands and ffmate://docs/wildcards.

## Workflow
1. Call ` + "`listClients`" + ` (OS, arch, FFmpeg path, labels, concurrency) and ` + "`getVersion`" + ` to inspect workers or diagnose stalled jobs.
2. Check ` + "`listPresets`" + ` before writing raw commands; pass its UUID in ` + "`preset`" + `.
3. Submit work with ` + "`createTask`" + ` or ` + "`createBatch`" + `. Tasks run asynchronously: with MCP Tasks (io.modelcontextprotocol/tasks), ` + "`createTask`, `createBatch` and `restartTask`" + ` return task handles (tasks/get, tasks/cancel); otherwise poll ` + "`getTask` or `getBatch`" + `.

## FFmpeg Commands
- Pass FFmpeg arguments only in ` + "`command`" + `, never prefixed with ` + "`ffmpeg`" + `. FFmate runs its binary directly (no shell) and appends -progress pipe:2 and -stats_period 1 (unless -stats_period is set).
- Use ${INPUT_FILE} and ${OUTPUT_FILE} (quoted automatically). Add -y to overwrite outputs.
- Chain multi-step jobs (e.g. two-pass) with && (a leading ${FFMPEG} is optional; a failure stops the chain).
- Provide ` + "`command` or `preset`" + ` (if ` + "`preset`" + ` is set, its command wins).

## Host Paths & Wildcards
- All paths (inputFile, outputFile, watchfolder path, scriptPath, sidecarPath) are on the FFmate host, not the client. Missing parent directories of outputFile are created.
- Wildcards (${NAME}, e.g. ${INPUT_FILE_BASENAME}): INPUT_FILE, OUTPUT_FILE (plus _BASE, _BASENAME, _EXTENSION incl. the dot, _DIR); DATE_YEAR, DATE_SHORTYEAR, DATE_MONTH, DATE_DAY, DATE_WEEK; TIME_HOUR, TIME_MINUTE, TIME_SECOND; TIMESTAMP_SECONDS, TIMESTAMP_MILLISECONDS, TIMESTAMP_MICROSECONDS, TIMESTAMP_NANOSECONDS; UUID, SOURCE, FFMPEG, OS_NAME, OS_ARCH, METADATA_<gjson_path>.

## Scheduling, Labels & Safety
- Higher priority runs first (ties FIFO). labels (max 5, 1-32 chars, * glob) match worker labels from ` + "`listClients`" + `; omit them to run on any worker. If a task stays QUEUED, compare its labels with ` + "`listClients`" + ` and check FFmpeg availability.
- preProcessing/postProcessing scriptPath runs on the FFmate host as the FFmate OS user: confirm paths with the user first. importSidecar applies to preProcessing only.
- Cancel active tasks (PRE_PROCESSING, RUNNING, POST_PROCESSING) with ` + "`cancelTask`" + ` before ` + "`deleteTask` or `restartTask`" + `. Watchfolder filter.extensions are case-sensitive (leading dot optional); exclude wins over include. Task webhooks allow task.* events only; preset webhooks allow preset.* and task.*.`

// cacheTTL is how long clients may cache the server info and the lists of tools, resources and prompts
const cacheTTL = 5 * time.Minute

// implementation identifies the server. The icon is referenced, not embedded: the server info is part of every
// response (protocol 2026-07-28).
func implementation(version string) *mcp.Implementation {
	return &mcp.Implementation{
		Name:        "ffmate",
		Title:       "FFmate",
		Description: "FFmpeg job queue and media transcoding automation server",
		Version:     version,
		WebsiteURL:  "https://ffmate.io",
		Icons: []mcp.Icon{{
			Source:   "https://raw.githubusercontent.com/welovemedia/ffmate/main/mcpb/icon.png",
			MIMEType: "image/png",
			Sizes:    []string{"128x128"},
		}},
	}
}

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

	resources := newResources(spec, client)

	// tools, resources and prompts are fixed at startup: no list changes are announced, resources can not be
	// subscribed to, and the (deprecated) logging capability of the sdk's defaults is not offered
	capabilities := &mcp.ServerCapabilities{
		Tools:       &mcp.ToolCapabilities{ListChanged: false},
		Resources:   &mcp.ResourceCapabilities{ListChanged: false, Subscribe: false},
		Prompts:     &mcp.PromptCapabilities{ListChanged: false},
		Completions: &mcp.CompletionCapabilities{},
	}
	if tasks != nil {
		capabilities.AddExtension(tasksExtension, nil)
	}
	serverOpts := &mcp.ServerOptions{
		Instructions:      instructions,
		Capabilities:      capabilities,
		SetCacheable:      setCacheable,
		CompletionHandler: resources.complete,
	}
	server := mcp.NewServer(implementation(opts.Version), serverOpts)

	for i := range spec.Operations {
		op := &spec.Operations[i]
		server.AddTool(newTool(op), newHandler(op, client))
	}

	if err := resources.register(server); err != nil {
		return nil, err
	}
	if err := resources.registerPrompts(server); err != nil {
		return nil, err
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
