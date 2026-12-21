package mcpserver

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func findOperation(t *testing.T, spec *Spec, id string) *Operation {
	t.Helper()
	for i := range spec.Operations {
		if spec.Operations[i].ID == id {
			return &spec.Operations[i]
		}
	}
	t.Fatalf("operation %q not found", id)
	return nil
}

func TestLoadEmbeddedSpec(t *testing.T) {
	spec, err := LoadSpec()
	require.NoError(t, err)

	assert.Equal(t, "/api/v1", spec.BasePath)
	assert.NotEmpty(t, spec.Operations)
	for _, op := range spec.Operations {
		assert.NotEmpty(t, op.Summary, "operation %s has no summary", op.ID)
		assert.Equal(t, "object", op.InputSchema["type"], "operation %s", op.ID)
		// every schema must be valid json
		_, err := json.Marshal(op.InputSchema)
		assert.NoError(t, err, "operation %s", op.ID)
	}

	getPreset := findOperation(t, spec, "getPreset")
	assert.Equal(t, "GET", getPreset.Method)
	assert.Equal(t, "/presets/{uuid}", getPreset.Path)
	assert.Equal(t, []string{"uuid"}, getPreset.PathParams)
	assert.Equal(t, []string{"uuid"}, getPreset.InputSchema["required"])

	listTasks := findOperation(t, spec, "listTasks")
	assert.ElementsMatch(t, []string{"page", "perPage", "status"}, listTasks.QueryParams)
	status := listTasks.InputSchema["properties"].(map[string]any)["status"].(map[string]any)
	assert.Contains(t, status["enum"], "DONE_SUCCESSFUL")

	createTask := findOperation(t, spec, "createTask")
	assert.True(t, createTask.HasBody)
	assert.Equal(t, TaskKindTask, createTask.TaskKind)
	assert.Equal(t, TaskKindBatch, findOperation(t, spec, "createBatch").TaskKind)
	assert.Empty(t, findOperation(t, spec, "getTask").TaskKind)
	body := createTask.InputSchema["properties"].(map[string]any)["body"].(map[string]any)
	assert.Equal(t, "#/$defs/dto.NewTask", body["$ref"])
	defs := createTask.InputSchema["$defs"].(map[string]any)
	// referenced definitions are resolved transitively
	assert.Contains(t, defs, "dto.NewTask")
	assert.Contains(t, defs, "dto.NewPrePostProcessing")
	assert.Contains(t, defs, "dto.NewTaskWebhook")
	assert.Contains(t, defs, "dto.NewPostProcessing")
	// only the events accepted for task webhooks are offered
	assert.Equal(t, []any{"task.created", "task.updated", "task.deleted"}, defs["dto.TaskWebhookEvent"].(map[string]any)["enum"])
	assert.NotContains(t, defs["dto.NewPostProcessing"].(map[string]any)["properties"], "importSidecar")
	assert.Equal(t, []any{"name"}, defs["dto.NewTask"].(map[string]any)["required"])
	raw, _ := json.Marshal(createTask.InputSchema)
	assert.NotContains(t, string(raw), "#/definitions/")
}

func TestParseSpec(t *testing.T) {
	doc := `{
		"basePath": "/api",
		"info": {"description": "test"},
		"definitions": {
			"A": {"type": "object", "properties": {"b": {"$ref": "#/definitions/B"}}},
			"B": {"type": "string", "x-enum-varnames": ["X"]},
			"Unused": {"type": "string"}
		},
		"paths": {
			"/things/{id}": {
				"put": {
					"operationId": "updateThing",
					"summary": "Update a thing",
					"parameters": [
						{"name": "id", "in": "path", "type": "string", "required": true},
						{"name": "dry", "in": "query", "type": "boolean"},
						{"name": "request", "in": "body", "required": true, "description": "the thing", "schema": {"$ref": "#/definitions/A"}}
					]
				},
				"delete": {"operationId": "deleteThing", "x-mcp-ignore": true, "parameters": [{"name": "id", "in": "path", "type": "string"}]}
			}
		}
	}`

	spec, err := ParseSpec([]byte(doc))
	require.NoError(t, err)
	require.Len(t, spec.Operations, 1, "ignored operations must be skipped")

	op := spec.Operations[0]
	assert.Equal(t, "updateThing", op.ID)
	assert.Equal(t, "PUT", op.Method)
	assert.Equal(t, []string{"id"}, op.PathParams)
	assert.Equal(t, []string{"dry"}, op.QueryParams)
	assert.True(t, op.HasBody)
	assert.Equal(t, []string{"body", "id"}, op.InputSchema["required"])
	assert.Equal(t, false, op.InputSchema["additionalProperties"])

	body := op.InputSchema["properties"].(map[string]any)["body"].(map[string]any)
	assert.Equal(t, "#/$defs/A", body["$ref"])
	assert.Equal(t, "the thing", body["description"])

	defs := op.InputSchema["$defs"].(map[string]any)
	assert.Len(t, defs, 2)
	assert.Equal(t, "#/$defs/B", defs["A"].(map[string]any)["properties"].(map[string]any)["b"].(map[string]any)["$ref"])
	assert.NotContains(t, defs["B"], "x-enum-varnames", "swagger vendor extensions must be dropped")
}

func TestParseSpecErrors(t *testing.T) {
	tests := map[string]string{
		"missing operationId":        `{"paths": {"/a": {"get": {}}}}`,
		"duplicate operationId":      `{"paths": {"/a": {"get": {"operationId": "x"}}, "/b": {"get": {"operationId": "x"}}}}`,
		"undocumented path param":    `{"paths": {"/a/{id}": {"get": {"operationId": "x"}}}}`,
		"path param not in path":     `{"paths": {"/a": {"get": {"operationId": "x", "parameters": [{"name": "id", "in": "path"}]}}}}`,
		"unknown definition":         `{"paths": {"/a": {"post": {"operationId": "x", "parameters": [{"name": "r", "in": "body", "schema": {"$ref": "#/definitions/Nope"}}]}}}}`,
		"unsupported param location": `{"paths": {"/a": {"get": {"operationId": "x", "parameters": [{"name": "h", "in": "header"}]}}}}`,
		"invalid task kind":          `{"paths": {"/a": {"post": {"operationId": "x", "x-mcp-task": "nope"}}}}`,
		"task kind no string":        `{"paths": {"/a": {"post": {"operationId": "x", "x-mcp-task": true}}}}`,
		"invalid json":               `{`,
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSpec([]byte(doc))
			assert.Error(t, err)
		})
	}
}
