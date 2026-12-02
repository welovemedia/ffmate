package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

const (
	// ExtensionIgnore can be set on an operation (`// @x-mcp-ignore true`) to hide it from the mcp server
	ExtensionIgnore = "x-mcp-ignore"
	// ExtensionTask marks operations whose result can be tracked as mcp task: `// @x-mcp-task "task"` for operations
	// responding with a single ffmate task, `// @x-mcp-task "batch"` for operations responding with a batch.
	// Clients supporting the mcp tasks extension receive a task handle instead of the immediate response.
	ExtensionTask = "x-mcp-task"
)

// TaskKind describes what an operation marked with [ExtensionTask] responds with
type TaskKind string

const (
	TaskKindTask  TaskKind = "task"
	TaskKindBatch TaskKind = "batch"
)

// bodyArgument is the name of the tool argument that holds the request body
const bodyArgument = "body"

// Operation is a single REST endpoint of the ffmate API that is exposed as an mcp tool
type Operation struct {
	InputSchema map[string]any
	ID          string
	Method      string
	Path        string
	Summary     string
	Description string
	PathParams  []string
	QueryParams []string
	HasBody     bool
	// TaskKind is set for operations whose result can be tracked as mcp task (see [ExtensionTask])
	TaskKind TaskKind
}

// Spec is the part of the swagger (2.0) document that is needed to build the mcp tools
type Spec struct {
	BasePath    string
	Description string
	Operations  []Operation
}

type swaggerDoc struct {
	Definitions map[string]any                  `json:"definitions"`
	Paths       map[string]map[string]swaggerOp `json:"paths"`
	Info        struct{ Description string }    `json:"info"`
	BasePath    string                          `json:"basePath"`
}

type swaggerOp struct {
	Extensions  map[string]any
	OperationID string         `json:"operationId"`
	Summary     string         `json:"summary"`
	Description string         `json:"description"`
	Parameters  []swaggerParam `json:"parameters"`
}

type swaggerParam struct {
	Schema      map[string]any `json:"schema"`
	Items       map[string]any `json:"items"`
	Default     any            `json:"default"`
	Name        string         `json:"name"`
	In          string         `json:"in"`
	Description string         `json:"description"`
	Type        string         `json:"type"`
	Format      string         `json:"format"`
	Enum        []any          `json:"enum"`
	Required    bool           `json:"required"`
}

func (o *swaggerOp) UnmarshalJSON(data []byte) error {
	type plain swaggerOp
	if err := json.Unmarshal(data, (*plain)(o)); err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	o.Extensions = map[string]any{}
	for k, v := range raw {
		if strings.HasPrefix(k, "x-") {
			o.Extensions[k] = v
		}
	}
	return nil
}

var methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// ParseSpec turns a swagger (2.0) document into a list of operations, sorted by their id
func ParseSpec(doc []byte) (*Spec, error) {
	var d swaggerDoc
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, fmt.Errorf("failed to parse swagger document: %w", err)
	}

	spec := &Spec{BasePath: d.BasePath, Description: d.Info.Description}
	seen := map[string]string{}
	for path, item := range d.Paths {
		for _, method := range methods {
			op, ok := item[strings.ToLower(method)]
			if !ok {
				continue
			}
			if ignore, _ := op.Extensions[ExtensionIgnore].(bool); ignore {
				continue
			}
			if op.OperationID == "" {
				return nil, fmt.Errorf("operation %s %s has no operationId (add an @ID annotation)", method, path)
			}
			if prev, dup := seen[op.OperationID]; dup {
				return nil, fmt.Errorf("operationId %q is used by %s and %s %s", op.OperationID, prev, method, path)
			}
			seen[op.OperationID] = method + " " + path

			operation, err := buildOperation(method, path, &op, d.Definitions)
			if err != nil {
				return nil, err
			}
			spec.Operations = append(spec.Operations, *operation)
		}
	}

	sort.Slice(spec.Operations, func(i, j int) bool { return spec.Operations[i].ID < spec.Operations[j].ID })
	return spec, nil
}

func buildOperation(method string, path string, op *swaggerOp, definitions map[string]any) (*Operation, error) {
	operation := &Operation{
		ID:          op.OperationID,
		Method:      method,
		Path:        path,
		Summary:     op.Summary,
		Description: op.Description,
	}
	if v, ok := op.Extensions[ExtensionTask]; ok {
		kind, _ := v.(string)
		switch TaskKind(kind) {
		case TaskKindTask, TaskKindBatch:
			operation.TaskKind = TaskKind(kind)
		default:
			return nil, fmt.Errorf("operation %q: invalid %s value %v (expected %q or %q)", op.OperationID, ExtensionTask, v, TaskKindTask, TaskKindBatch)
		}
	}

	properties := map[string]any{}
	required := []string{}
	refs := map[string]bool{}

	for _, p := range op.Parameters {
		var prop map[string]any
		switch p.In {
		case "path":
			operation.PathParams = append(operation.PathParams, p.Name)
			p.Required = true
			prop = paramSchema(&p)
		case "query":
			operation.QueryParams = append(operation.QueryParams, p.Name)
			prop = paramSchema(&p)
		case "body":
			operation.HasBody = true
			prop, _ = rewriteRefs(p.Schema, refs).(map[string]any)
			if prop == nil {
				prop = map[string]any{}
			}
			if p.Description != "" {
				prop["description"] = p.Description
			}
			p.Name = bodyArgument
		default:
			return nil, fmt.Errorf("operation %q: unsupported parameter location %q (%s)", op.OperationID, p.In, p.Name)
		}
		if _, dup := properties[p.Name]; dup {
			return nil, fmt.Errorf("operation %q: duplicate parameter %q", op.OperationID, p.Name)
		}
		properties[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}

	for _, name := range operation.PathParams {
		if !strings.Contains(path, "{"+name+"}") {
			return nil, fmt.Errorf("operation %q: path parameter %q is not part of path %s", op.OperationID, name, path)
		}
	}
	if strings.Count(path, "{") != len(operation.PathParams) {
		return nil, fmt.Errorf("operation %q: path %s has undocumented path parameters", op.OperationID, path)
	}

	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		sort.Strings(required)
		schema["required"] = required
	}
	if defs, err := collectDefinitions(refs, definitions); err != nil {
		return nil, fmt.Errorf("operation %q: %w", op.OperationID, err)
	} else if len(defs) > 0 {
		schema["$defs"] = defs
	}
	operation.InputSchema = schema
	return operation, nil
}

// paramSchema converts a swagger path/query parameter into a json schema
func paramSchema(p *swaggerParam) map[string]any {
	s := map[string]any{}
	if p.Type != "" {
		s["type"] = p.Type
	}
	if p.Format != "" {
		s["format"] = p.Format
	}
	if p.Description != "" {
		s["description"] = p.Description
	}
	if len(p.Enum) > 0 {
		s["enum"] = p.Enum
	}
	if p.Items != nil {
		s["items"] = p.Items
	}
	if p.Default != nil {
		s["default"] = p.Default
	}
	return s
}

const swaggerRefPrefix = "#/definitions/"

// rewriteRefs deep-copies a swagger schema, points all references to "#/$defs/" and records the referenced definitions.
// Swagger vendor extensions (x-*) are dropped as they are not part of json schema.
func rewriteRefs(v any, refs map[string]bool) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if strings.HasPrefix(k, "x-") {
				continue
			}
			if ref, ok := val.(string); ok && k == "$ref" && strings.HasPrefix(ref, swaggerRefPrefix) {
				name := strings.TrimPrefix(ref, swaggerRefPrefix)
				refs[name] = true
				out[k] = "#/$defs/" + name
				continue
			}
			out[k] = rewriteRefs(val, refs)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = rewriteRefs(val, refs)
		}
		return out
	default:
		return v
	}
}

// collectDefinitions resolves the given definitions and all definitions they reference (transitively)
func collectDefinitions(refs map[string]bool, definitions map[string]any) (map[string]any, error) {
	defs := map[string]any{}
	queue := make([]string, 0, len(refs))
	for name := range refs {
		queue = append(queue, name)
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, done := defs[name]; done {
			continue
		}
		def, ok := definitions[name]
		if !ok {
			return nil, fmt.Errorf("unknown definition %q", name)
		}
		nested := map[string]bool{}
		defs[name] = rewriteRefs(def, nested)
		for n := range nested {
			queue = append(queue, n)
		}
	}
	return defs, nil
}
