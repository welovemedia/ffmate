package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	promptTranscode = "transcode-media"
	promptDiagnose  = "diagnose-task"
)

func (r *resources) registerPrompts(server *mcp.Server) error {
	commands, err := guideFiles.ReadFile("guides/commands.md")
	if err != nil {
		return err
	}

	server.AddPrompt(&mcp.Prompt{
		Name:        promptTranscode,
		Title:       "Transcode media",
		Description: "Transcode a file on the FFmate host: pick or write an FFmpeg command, create the task and follow it.",
		Arguments: []*mcp.PromptArgument{
			{Name: "input_file", Title: "Input file", Description: "Path of the file on the FFmate host", Required: true},
			{Name: "preset", Title: "Preset", Description: "UUID of a preset to use (optional)"},
			{Name: "goal", Title: "Goal", Description: "What the result should be, e.g. \"H.264 MP4, 1080p, for the web\" (optional)"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		args := req.Params.Arguments
		var b strings.Builder
		fmt.Fprintf(&b, "Transcode %q with FFmate.\n", args["input_file"])
		if goal := strings.TrimSpace(args["goal"]); goal != "" {
			fmt.Fprintf(&b, "Goal: %s\n", goal)
		}
		if preset := strings.TrimSpace(args["preset"]); preset != "" {
			fmt.Fprintf(&b, "Use the preset %s (check it with getPreset first).\n", preset)
		} else {
			b.WriteString("Look for a suitable preset with listPresets; write a command only if none fits.\n")
		}
		b.WriteString(`
Steps:
1. Call listClients to see the workers (OS, FFmpeg, labels). The input path must exist on the worker that runs the task.
2. Create the task with createTask: name, inputFile, outputFile, and either preset or command (FFmpeg arguments only, with ${INPUT_FILE} and ${OUTPUT_FILE}, and -y).
3. Follow it with getTask (or the returned MCP task) until it is DONE_SUCCESSFUL, DONE_ERROR or DONE_CANCELED.
4. If it fails, read the end of its error (FFmpeg's output), fix the command and create a new task.
Ask before running pre- or post-processing scripts: they run on the FFmate host.`)

		return &mcp.GetPromptResult{
			Description: "Transcode " + args["input_file"],
			Messages: []*mcp.PromptMessage{
				{Role: "user", Content: &mcp.TextContent{Text: b.String()}},
				{Role: "user", Content: &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: guideScheme + "commands", MIMEType: "text/markdown", Text: string(commands)}}},
				{Role: "user", Content: &mcp.ResourceLink{URI: guideScheme + "wildcards", Name: "wildcards", Title: "FFmate wildcards", MIMEType: "text/markdown"}},
			},
		}, nil
	})

	server.AddPrompt(&mcp.Prompt{
		Name:        promptDiagnose,
		Title:       "Diagnose a task",
		Description: "Find out why an FFmate task failed or does not start, and propose a fix.",
		Arguments: []*mcp.PromptArgument{
			{Name: "task_uuid", Title: "Task", Description: "UUID of the task", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		uuid := strings.TrimSpace(req.Params.Arguments["task_uuid"])
		text := fmt.Sprintf(`Diagnose the FFmate task %s.

1. Read the task (getTask, or the resource below): status, command (raw and resolved), inputFile, outputFile, labels, retries, and the error of the task and of its pre-/post-processing.
2. DONE_ERROR: the error ends with FFmpeg's output; find the cause there (missing input, unknown codec or option, existing output without -y, permissions).
3. QUEUED for long: compare the task's labels with the workers' labels from listClients, and check that a worker is online and has free capacity.
4. Check the FFmpeg version and OS of the worker (listClients) when an option or codec is not supported.
Then explain the cause and propose a corrected task; create it (or restart the task with restartTask) only after confirmation.`, uuid)

		return &mcp.GetPromptResult{
			Description: "Diagnose task " + uuid,
			Messages: []*mcp.PromptMessage{
				{Role: "user", Content: &mcp.TextContent{Text: text}},
				{Role: "user", Content: &mcp.ResourceLink{URI: strings.Replace(taskTemplate, "{uuid}", uuid, 1), Name: "task", Title: "Task " + uuid, MIMEType: "application/json"}},
			},
		}, nil
	})
	return nil
}
