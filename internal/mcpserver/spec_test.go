package mcpserver

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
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
	// the fields of the body are arguments of the tool
	assert.True(t, createTask.BodyFlattened)
	assert.Contains(t, createTask.BodyFields, "command")
	assert.Contains(t, createTask.BodyFields, "preset")
	props := createTask.InputSchema["properties"].(map[string]any)
	assert.NotContains(t, props, "body")
	assert.Equal(t, []string{"name"}, createTask.InputSchema["required"])
	defs := createTask.InputSchema["$defs"].(map[string]any)
	// referenced definitions are resolved transitively
	assert.NotContains(t, defs, "dto.NewTask", "the body definition is inlined")
	assert.Contains(t, defs, "dto.NewPrePostProcessing")
	assert.Contains(t, defs, "dto.NewTaskWebhook")
	assert.Contains(t, defs, "dto.NewPostProcessing")
	// only the events accepted for task webhooks are offered
	assert.Equal(t, []any{"task.created", "task.updated", "task.deleted"}, defs["dto.TaskWebhookEvent"].(map[string]any)["enum"])
	assert.NotContains(t, defs["dto.NewPostProcessing"].(map[string]any)["properties"], "importSidecar")
	raw, _ := json.Marshal(createTask.InputSchema)
	assert.NotContains(t, string(raw), "#/definitions/")
	assert.NotContains(t, string(raw), `"example"`, "example is not a json schema keyword, examples is")

	// all bodies of ffmate are flattened
	for _, op := range spec.Operations {
		if op.HasBody {
			assert.True(t, op.BodyFlattened, "operation %s", op.ID)
		}
	}
}

// every compiled schema must be a valid json schema 2020-12 whose references resolve
func TestEmbeddedSchemasResolve(t *testing.T) {
	spec, err := LoadSpec()
	require.NoError(t, err)
	resolve := func(t *testing.T, m map[string]any) *jsonschema.Resolved {
		t.Helper()
		b, err := json.Marshal(m)
		require.NoError(t, err)
		var s jsonschema.Schema
		require.NoError(t, json.Unmarshal(b, &s))
		r, err := s.Resolve(nil)
		require.NoError(t, err)
		return r
	}
	for _, op := range spec.Operations {
		t.Run(op.ID, func(t *testing.T) {
			resolve(t, op.InputSchema)
			if op.OutputSchema != nil {
				resolve(t, op.OutputSchema)
			}
		})
	}

	createTask := resolve(t, findOperation(t, spec, "createTask").InputSchema)
	assert.NoError(t, createTask.Validate(map[string]any{"name": "x", "command": "-i a b", "priority": float64(10)}))
	assert.Error(t, createTask.Validate(map[string]any{"command": "-i a b"}), "name is required")
	assert.Error(t, createTask.Validate(map[string]any{"name": "x", "body": map[string]any{}}), "unknown arguments are rejected")

	listTasks := resolve(t, findOperation(t, spec, "listTasks").InputSchema)
	assert.NoError(t, listTasks.Validate(map[string]any{"perPage": float64(10)}))
	assert.Error(t, listTasks.Validate(map[string]any{"perPage": float64(0)}), "the bounds of query parameters are kept")
}

func TestEmbeddedOutputSchemas(t *testing.T) {
	spec, err := LoadSpec()
	require.NoError(t, err)

	noContent := []string{"deleteAPIKey", "disableDebug", "setDebugNamespace", "deletePreset", "deleteTask", "deleteWatchfolder", "deleteWebhook"}
	for _, op := range spec.Operations {
		if assert.Equal(t, op.OutputSchema == nil, contains(noContent, op.ID), "operation %s", op.ID) && op.OutputSchema != nil {
			raw, _ := json.Marshal(op.OutputSchema)
			assert.NotContains(t, string(raw), "#/definitions/", "operation %s", op.ID)
		}
	}

	getTask := findOperation(t, spec, "getTask").OutputSchema
	assert.Equal(t, "object", getTask["type"], "a referenced root is inlined")
	assert.Contains(t, getTask["properties"], "uuid")

	listTasks := findOperation(t, spec, "listTasks").OutputSchema
	assert.Equal(t, "array", listTasks["type"])
	assert.Equal(t, "#/$defs/dto.Task", listTasks["items"].(map[string]any)["$ref"])
	assert.Contains(t, listTasks["$defs"], "dto.Task")
}

func TestEmbeddedHints(t *testing.T) {
	spec, err := LoadSpec()
	require.NoError(t, err)
	want := map[string]Hints{
		"getTask":           {ReadOnly: true, Idempotent: true},
		"deleteTask":        {Destructive: true, Idempotent: true},
		"cancelTask":        {Idempotent: true},
		"setDebugNamespace": {Idempotent: true},
		"rotateAPIKey":      {Destructive: true},
		"createAPIKey":      {},
		"saveSettings":      {Destructive: true, Idempotent: true},
		"createTask":        {Destructive: true, OpenWorld: true},
		"createBatch":       {Destructive: true, OpenWorld: true},
		"restartTask":       {Destructive: true, OpenWorld: true},
		"updatePreset":      {Destructive: true, Idempotent: true, OpenWorld: true},
		"createWatchfolder": {Destructive: true},
		"updateWatchfolder": {Destructive: true, Idempotent: true},
		"createWebhook":     {OpenWorld: true},
		"updateWebhook":     {Destructive: true, Idempotent: true, OpenWorld: true},
	}
	for id, hints := range want {
		assert.Equal(t, hints, findOperation(t, spec, id).Hints, "operation %s", id)
	}
	for _, op := range spec.Operations {
		if op.Method == "GET" {
			assert.Equal(t, Hints{ReadOnly: true, Idempotent: true}, op.Hints, "operation %s", op.ID)
		}
	}
	assert.Equal(t, "basicAuth", findOperation(t, spec, "listAPIKeys").Access)
	assert.Equal(t, "read", findOperation(t, spec, "getTask").Access)
	assert.Equal(t, "write", findOperation(t, spec, "createTask").Access)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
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
	assert.True(t, op.BodyFlattened)
	assert.Equal(t, []string{"b"}, op.BodyFields)
	assert.Equal(t, []string{"id"}, op.InputSchema["required"])
	assert.Equal(t, false, op.InputSchema["additionalProperties"])

	props := op.InputSchema["properties"].(map[string]any)
	assert.Equal(t, "#/$defs/B", props["b"].(map[string]any)["$ref"])
	defs := op.InputSchema["$defs"].(map[string]any)
	assert.Len(t, defs, 1)
	assert.NotContains(t, defs["B"], "x-enum-varnames", "swagger vendor extensions must be dropped")
	assert.Equal(t, Hints{Destructive: true, Idempotent: true}, op.Hints)
}

func TestParseSpecBodyNotFlattened(t *testing.T) {
	doc := `{
		"definitions": {
			"A": {"type": "object", "required": ["id"], "properties": {"id": {"type": "string"}}},
			"Free": {"type": "object", "additionalProperties": {"type": "string"}}
		},
		"paths": {
			"/a/{id}": {"put": {"operationId": "collision", "parameters": [
				{"name": "id", "in": "path", "type": "string"},
				{"name": "request", "in": "body", "required": true, "description": "the thing", "schema": {"$ref": "#/definitions/A"}}
			]}},
			"/b": {"post": {"operationId": "free", "parameters": [{"name": "request", "in": "body", "schema": {"$ref": "#/definitions/Free"}}]}},
			"/c": {"post": {"operationId": "array", "parameters": [{"name": "request", "in": "body", "required": true, "schema": {"type": "array", "items": {"type": "string"}}}]}}
		}
	}`
	spec, err := ParseSpec([]byte(doc))
	require.NoError(t, err)

	collision := findOperation(t, spec, "collision")
	assert.False(t, collision.BodyFlattened, "a body field named like a path parameter")
	assert.Equal(t, []string{"body", "id"}, collision.InputSchema["required"])
	body := collision.InputSchema["properties"].(map[string]any)["body"].(map[string]any)
	assert.Equal(t, "#/$defs/A", body["$ref"])
	assert.Equal(t, "the thing", body["description"])
	assert.Contains(t, collision.InputSchema["$defs"], "A")

	assert.False(t, findOperation(t, spec, "free").BodyFlattened, "additional properties can not be arguments")
	assert.False(t, findOperation(t, spec, "array").BodyFlattened)
}

func TestParseSpecConstraints(t *testing.T) {
	doc := `{
		"definitions": {
			"A": {"type": "object", "properties": {
				"n": {"type": "integer", "minimum": 0, "exclusiveMinimum": true, "maximum": 10, "exclusiveMaximum": false, "example": 5},
				"example": {"type": "string"}
			}}
		},
		"paths": {
			"/a": {"get": {"operationId": "list", "parameters": [
				{"name": "perPage", "in": "query", "type": "integer", "minimum": 1, "maximum": 100, "default": 50},
				{"name": "q", "in": "query", "type": "string", "minLength": 2, "maxLength": 8, "pattern": "^[a-z]+$", "allowEmptyValue": true},
				{"name": "ids", "in": "query", "type": "array", "items": {"type": "string"}, "collectionFormat": "csv", "minItems": 1, "maxItems": 3},
				{"name": "p", "in": "query", "type": "number", "maximum": 1, "exclusiveMaximum": true, "example": 0.5}
			], "responses": {"200": {"schema": {"$ref": "#/definitions/A"}}}}}
		}
	}`
	spec, err := ParseSpec([]byte(doc))
	require.NoError(t, err)
	op := spec.Operations[0]
	props := op.InputSchema["properties"].(map[string]any)

	assert.Equal(t, map[string]any{"type": "integer", "minimum": float64(1), "maximum": float64(100), "default": float64(50)}, props["perPage"])
	assert.Equal(t, map[string]any{"type": "string", "minLength": float64(2), "maxLength": float64(8), "pattern": "^[a-z]+$"}, props["q"])
	assert.Equal(t, map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": float64(1), "maxItems": float64(3)}, props["ids"])
	assert.Equal(t, map[string]any{"type": "number", "exclusiveMaximum": float64(1), "examples": []any{0.5}}, props["p"])

	out := op.OutputSchema["properties"].(map[string]any)
	assert.Equal(t, map[string]any{"type": "integer", "exclusiveMinimum": float64(0), "maximum": float64(10), "examples": []any{float64(5)}}, out["n"])
	assert.Equal(t, map[string]any{"type": "string"}, out["example"], "property names are not keywords")
	assert.Equal(t, Hints{ReadOnly: true, Idempotent: true}, op.Hints)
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
		"invalid tool name":          `{"paths": {"/a": {"get": {"operationId": "list things"}}}}`,
		"hint no bool":               `{"paths": {"/a": {"post": {"operationId": "x", "x-mcp-destructive": "no"}}}}`,
		"read-only destructive":      `{"paths": {"/a": {"get": {"operationId": "x", "x-mcp-destructive": true}}}}`,
		"access no string":           `{"paths": {"/a": {"get": {"operationId": "x", "x-mcp-access": true}}}}`,
		"two bodies":                 `{"paths": {"/a": {"post": {"operationId": "x", "parameters": [{"name": "a", "in": "body", "schema": {}}, {"name": "b", "in": "body", "schema": {}}]}}}}`,
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSpec([]byte(doc))
			assert.Error(t, err)
		})
	}
}
