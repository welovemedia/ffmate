package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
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
	// ExtensionAccess documents the access an api key needs for an operation (`// @x-mcp-access "read"`):
	// "read", "write" or "basicAuth" (no api key accepted), like the route meta of the controller.
	ExtensionAccess = "x-mcp-access"
	// ExtensionDestructive overrides the destructive hint derived from the http method (`// @x-mcp-destructive false`)
	ExtensionDestructive = "x-mcp-destructive"
	// ExtensionIdempotent overrides the idempotent hint derived from the http method (`// @x-mcp-idempotent true`)
	ExtensionIdempotent = "x-mcp-idempotent"
	// ExtensionOpenWorld marks operations that reach beyond ffmate, eg. by running ffmpeg or scripts on the host or by
	// sending webhooks (`// @x-mcp-open-world true`). Defaults to false.
	ExtensionOpenWorld = "x-mcp-open-world"
)

// toolName is the format of tool names allowed by mcp
var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// TaskKind describes what an operation marked with [ExtensionTask] responds with
type TaskKind string

const (
	TaskKindTask  TaskKind = "task"
	TaskKindBatch TaskKind = "batch"
)

// bodyArgument is the name of the tool argument that holds the request body, if its fields can not be used as
// arguments directly (see [Operation.BodyFlattened])
const bodyArgument = "body"

// Hints describe the behavior of an operation, they become the annotations of its tool
type Hints struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
}

// Operation is a single REST endpoint of the ffmate API that is exposed as an mcp tool
type Operation struct {
	InputSchema map[string]any
	// OutputSchema describes the successful (200) response, nil for operations without response body
	OutputSchema map[string]any
	ID           string
	Method       string
	Path         string
	Summary      string
	Description  string
	PathParams   []string
	QueryParams  []string
	HasBody      bool
	// BodyFlattened is set when the fields of the request body are top-level arguments of the tool
	// (instead of being nested in the "body" argument). BodyFields lists them.
	BodyFlattened bool
	BodyFields    []string
	// Access is the access an api key needs (see [ExtensionAccess])
	Access string
	Hints  Hints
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
	Extensions map[string]any
	Responses  map[string]struct {
		Schema map[string]any `json:"schema"`
	} `json:"responses"`
	OperationID string         `json:"operationId"`
	Summary     string         `json:"summary"`
	Description string         `json:"description"`
	Parameters  []swaggerParam `json:"parameters"`
}

type swaggerParam struct {
	// raw holds all fields of the parameter, path and query parameters are json schemas besides some swagger fields
	raw         map[string]any
	Schema      map[string]any `json:"schema"`
	Name        string         `json:"name"`
	In          string         `json:"in"`
	Description string         `json:"description"`
	Required    bool           `json:"required"`
}

func (p *swaggerParam) UnmarshalJSON(data []byte) error {
	type plain swaggerParam
	if err := json.Unmarshal(data, (*plain)(p)); err != nil {
		return err
	}
	return json.Unmarshal(data, &p.raw)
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
			if !toolName.MatchString(op.OperationID) {
				return nil, fmt.Errorf("operationId %q of %s %s is not a valid tool name (%s)", op.OperationID, method, path, toolName)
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
	if err := applyExtensions(operation, op); err != nil {
		return nil, err
	}

	refs := map[string]bool{}
	properties, required, err := buildArguments(operation, op, definitions, refs)
	if err != nil {
		return nil, err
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
	if err := addDefinitions(schema, refs, definitions); err != nil {
		return nil, fmt.Errorf("operation %q: %w", op.OperationID, err)
	}
	operation.InputSchema = schema

	if res, ok := op.Responses["200"]; ok && res.Schema != nil {
		outRefs := map[string]bool{}
		out, _ := normalizeSchema(res.Schema, outRefs).(map[string]any)
		out = resolveRoot(out, outRefs, definitions)
		if err := addDefinitions(out, outRefs, definitions); err != nil {
			return nil, fmt.Errorf("operation %q: %w", op.OperationID, err)
		}
		operation.OutputSchema = out
	}
	return operation, nil
}

// applyExtensions reads the x-mcp-* extensions of an operation
func applyExtensions(operation *Operation, op *swaggerOp) error {
	if v, ok := op.Extensions[ExtensionTask]; ok {
		kind, _ := v.(string)
		switch TaskKind(kind) {
		case TaskKindTask, TaskKindBatch:
			operation.TaskKind = TaskKind(kind)
		default:
			return fmt.Errorf("operation %q: invalid %s value %v (expected %q or %q)", op.OperationID, ExtensionTask, v, TaskKindTask, TaskKindBatch)
		}
	}
	if v, ok := op.Extensions[ExtensionAccess]; ok {
		access, _ := v.(string)
		if access == "" {
			return fmt.Errorf("operation %q: invalid %s value %v", op.OperationID, ExtensionAccess, v)
		}
		operation.Access = access
	}
	hints, err := buildHints(operation.Method, op)
	if err != nil {
		return err
	}
	operation.Hints = hints
	return nil
}

// buildArguments returns the properties and required properties of the input schema
func buildArguments(operation *Operation, op *swaggerOp, definitions map[string]any, refs map[string]bool) (map[string]any, []string, error) {
	properties := map[string]any{}
	required := []string{}
	var body *swaggerParam

	for i := range op.Parameters {
		p := &op.Parameters[i]
		switch p.In {
		case "path":
			operation.PathParams = append(operation.PathParams, p.Name)
			p.Required = true
		case "query":
			operation.QueryParams = append(operation.QueryParams, p.Name)
		case "body":
			if body != nil {
				return nil, nil, fmt.Errorf("operation %q: more than one body parameter", op.OperationID)
			}
			operation.HasBody = true
			body = p
			continue
		default:
			return nil, nil, fmt.Errorf("operation %q: unsupported parameter location %q (%s)", op.OperationID, p.In, p.Name)
		}
		if _, dup := properties[p.Name]; dup {
			return nil, nil, fmt.Errorf("operation %q: duplicate parameter %q", op.OperationID, p.Name)
		}
		properties[p.Name] = paramSchema(p)
		if p.Required {
			required = append(required, p.Name)
		}
	}

	if body == nil {
		return properties, required, nil
	}
	if fields, req, ok := flattenBody(body, properties, definitions, refs); ok {
		operation.BodyFlattened = true
		for name, prop := range fields {
			properties[name] = prop
			operation.BodyFields = append(operation.BodyFields, name)
		}
		sort.Strings(operation.BodyFields)
		if body.Required {
			required = append(required, req...)
		}
		return properties, required, nil
	}

	if _, dup := properties[bodyArgument]; dup {
		return nil, nil, fmt.Errorf("operation %q: duplicate parameter %q", op.OperationID, bodyArgument)
	}
	prop, _ := normalizeSchema(body.Schema, refs).(map[string]any)
	if prop == nil {
		prop = map[string]any{}
	}
	if body.Description != "" {
		prop["description"] = body.Description
	}
	properties[bodyArgument] = prop
	if body.Required {
		required = append(required, bodyArgument)
	}
	return properties, required, nil
}

// buildHints derives the behavior of an operation from its http method, extensions override the defaults
func buildHints(method string, op *swaggerOp) (Hints, error) {
	var h Hints
	switch method {
	case http.MethodGet:
		h = Hints{ReadOnly: true, Idempotent: true}
	case http.MethodPut, http.MethodDelete:
		h = Hints{Destructive: true, Idempotent: true}
	default:
		h = Hints{Destructive: true}
	}
	for ext, hint := range map[string]*bool{ExtensionDestructive: &h.Destructive, ExtensionIdempotent: &h.Idempotent, ExtensionOpenWorld: &h.OpenWorld} {
		v, ok := op.Extensions[ext]
		if !ok {
			continue
		}
		b, ok := v.(bool)
		if !ok {
			return h, fmt.Errorf("operation %q: invalid %s value %v (expected true or false)", op.OperationID, ext, v)
		}
		*hint = b
	}
	if h.ReadOnly && h.Destructive {
		return h, fmt.Errorf("operation %q: a read-only operation can not be destructive", op.OperationID)
	}
	return h, nil
}

// flattenBody returns the fields of a body whose schema is an object (directly or by reference) as arguments,
// if none of them collides with a path or query parameter. Objects without declared properties are flattened only
// if they do not accept additional properties either (eg. an empty struct).
func flattenBody(body *swaggerParam, params map[string]any, definitions map[string]any, refs map[string]bool) (map[string]any, []string, bool) {
	schema := body.Schema
	if ref, ok := schema["$ref"].(string); ok && len(schema) == 1 && strings.HasPrefix(ref, swaggerRefPrefix) {
		schema, _ = definitions[strings.TrimPrefix(ref, swaggerRefPrefix)].(map[string]any)
	}
	if schema == nil || schema["type"] != "object" {
		return nil, nil, false
	}
	for k := range schema {
		switch k {
		case "type", "properties", "required", "description", "title":
		default:
			// allOf, additionalProperties, ... can not be expressed as top-level arguments
			if !strings.HasPrefix(k, "x-") {
				return nil, nil, false
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	fields := map[string]any{}
	for name, prop := range props {
		if _, collides := params[name]; collides || name == bodyArgument {
			return nil, nil, false
		}
		fields[name] = normalizeSchema(prop, refs)
	}
	var required []string
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			if name, ok := r.(string); ok {
				required = append(required, name)
			}
		}
	}
	return fields, required, true
}

// resolveRoot inlines a root schema that only refers to a definition, as mcp requires an output schema of type object
func resolveRoot(schema map[string]any, refs map[string]bool, definitions map[string]any) map[string]any {
	ref, ok := schema["$ref"].(string)
	if !ok || len(schema) != 1 {
		return schema
	}
	name := strings.TrimPrefix(ref, "#/$defs/")
	def, ok := definitions[name]
	if !ok {
		return schema
	}
	delete(refs, name)
	resolved, _ := normalizeSchema(def, refs).(map[string]any)
	if refs[name] {
		// self-referencing: keep the definition
		return schema
	}
	return resolved
}

// addDefinitions adds the referenced definitions as "$defs" to the schema
func addDefinitions(schema map[string]any, refs map[string]bool, definitions map[string]any) error {
	defs, err := collectDefinitions(refs, definitions)
	if err != nil {
		return err
	}
	if len(defs) > 0 {
		schema["$defs"] = defs
	}
	return nil
}

// paramSchema converts a swagger path/query parameter into a json schema, keeping its constraints
func paramSchema(p *swaggerParam) map[string]any {
	s := map[string]any{}
	for k, v := range p.raw {
		switch k {
		case "name", "in", "required", "schema":
		default:
			s[k] = v
		}
	}
	out, _ := normalizeSchema(s, nil).(map[string]any)
	return out
}

const swaggerRefPrefix = "#/definitions/"

// normalizeSchema deep-copies a swagger (json schema draft 4 based) schema and converts it to json schema 2020-12:
//   - references point to "#/$defs/" and the referenced definitions are recorded in refs (if not nil)
//   - boolean exclusiveMinimum/exclusiveMaximum become numeric bounds
//   - example becomes examples
//   - vendor extensions (x-*) and swagger-only fields (collectionFormat, allowEmptyValue) are dropped
func normalizeSchema(v any, refs map[string]bool) any {
	switch t := v.(type) {
	case map[string]any:
		return normalizeObject(t, refs)
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeSchema(val, refs)
		}
		return out
	default:
		return v
	}
}

func normalizeObject(t map[string]any, refs map[string]bool) map[string]any {
	out := make(map[string]any, len(t))
	for k, val := range t {
		switch k {
		case "collectionFormat", "allowEmptyValue":
		case "$ref":
			out[k] = normalizeRef(val, refs)
		case "properties", "patternProperties", "definitions", "$defs":
			// the keys of these are names, not keywords
			m, _ := val.(map[string]any)
			props := make(map[string]any, len(m))
			for name, schema := range m {
				props[name] = normalizeSchema(schema, refs)
			}
			out[k] = props
		case "example":
			out["examples"] = []any{val}
		case "enum", "default", "examples", "const", "required":
			// values, not schemas
			out[k] = val
		case "exclusiveMinimum", "exclusiveMaximum":
			normalizeExclusive(out, t, k, val)
		default:
			if !strings.HasPrefix(k, "x-") {
				out[k] = normalizeSchema(val, refs)
			}
		}
	}
	// a bound that became exclusive is no longer inclusive
	for k, bound := range map[string]string{"exclusiveMinimum": "minimum", "exclusiveMaximum": "maximum"} {
		if exclusive, ok := t[k].(bool); ok && exclusive {
			delete(out, bound)
		}
	}
	return out
}

func normalizeRef(val any, refs map[string]bool) string {
	ref, _ := val.(string)
	if name, ok := strings.CutPrefix(ref, swaggerRefPrefix); ok {
		if refs != nil {
			refs[name] = true
		}
		ref = "#/$defs/" + name
	}
	return ref
}

// normalizeExclusive turns a draft 4 boolean exclusive bound into a numeric one
func normalizeExclusive(out, in map[string]any, k string, val any) {
	exclusive, ok := val.(bool)
	if !ok {
		out[k] = val
		return
	}
	bound := "minimum"
	if k == "exclusiveMaximum" {
		bound = "maximum"
	}
	if b, ok := in[bound]; ok && exclusive {
		out[k] = b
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
		defs[name] = normalizeSchema(def, nested)
		for n := range nested {
			queue = append(queue, n)
		}
	}
	return defs, nil
}
