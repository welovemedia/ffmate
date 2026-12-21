package mcpserver

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxCompletions is the maximum number of values of a completion result
const maxCompletions = 100

// complete suggests preset and task uuids for the arguments of the prompts and resource templates.
// Failures (eg. missing credentials) are not reported: they yield no suggestions.
func (r *resources) complete(ctx context.Context, req *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
	result := &mcp.CompleteResult{Completion: mcp.CompletionResultDetails{Values: []string{}}}
	if req.Params == nil || req.Params.Ref == nil {
		return result, nil
	}
	ref, arg := req.Params.Ref, req.Params.Argument

	var list string
	switch {
	case ref.Type == "ref/prompt" && ref.Name == promptTranscode && arg.Name == "preset",
		ref.Type == "ref/resource" && ref.URI == presetTemplate && arg.Name == "uuid":
		list = "listPresets"
	case ref.Type == "ref/prompt" && ref.Name == promptDiagnose && arg.Name == "task_uuid",
		ref.Type == "ref/resource" && ref.URI == taskTemplate && arg.Name == "uuid":
		list = "listTasks"
	default:
		return result, nil
	}
	op := r.operations[list]
	if op == nil {
		return result, nil
	}

	res, err := r.client.Do(ctx, op, map[string]any{"page": 0, "perPage": maxCompletions}, requestHeader(req.Extra))
	if err != nil || !res.OK() {
		return result, nil
	}
	var entities []struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(res.Body, &entities); err != nil {
		return result, nil
	}

	matches := rankMatches(arg.Value, len(entities), func(i int) (string, string) { return entities[i].UUID, entities[i].Name })
	result.Completion.Total = len(matches)
	if len(matches) > maxCompletions {
		matches = matches[:maxCompletions]
		result.Completion.HasMore = true
	}
	result.Completion.Values = matches
	return result, nil
}

// rankMatches returns the uuids of the entities whose uuid or name matches value (case-insensitive): those
// starting with it first, then those containing it, each in the order ffmate returned them
func rankMatches(value string, n int, entity func(i int) (uuid string, name string)) []string {
	value = strings.ToLower(strings.TrimSpace(value))
	type match struct {
		uuid string
		rank int
	}
	var matches []match
	for i := range n {
		uuid, name := entity(i)
		if uuid == "" {
			continue
		}
		u, nm := strings.ToLower(uuid), strings.ToLower(name)
		switch {
		case strings.HasPrefix(u, value) || strings.HasPrefix(nm, value):
			matches = append(matches, match{uuid, 0})
		case strings.Contains(u, value) || strings.Contains(nm, value):
			matches = append(matches, match{uuid, 1})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].rank < matches[j].rank })
	values := make([]string, len(matches))
	for i, m := range matches {
		values[i] = m.uuid
	}
	return values
}
