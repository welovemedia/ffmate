package mcpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// maxResultSize is the budget of a tool result: longer lists are trimmed to fit
	maxResultSize = 64 << 10
	// maxErrorLines and maxErrorSize bound the error of a task (ffmpeg's output): only the end is kept, where ffmpeg
	// reports what went wrong
	maxErrorLines = 40
	maxErrorSize  = 4 << 10
	// paginationMeta is the _meta key of the pagination of a list (from ffmate's X-Total header)
	paginationMeta = "io.ffmate/pagination"
)

// Pagination describes the page of a list returned by a tool
type Pagination struct {
	Total    int  `json:"total"`
	Page     int  `json:"page"`
	PerPage  int  `json:"perPage,omitempty"`
	Returned int  `json:"returned"`
	HasMore  bool `json:"hasMore"`
}

// newResult converts a successful ffmate response into a tool result. JSON responses are returned as structured
// content (as described by the output schema of the operation) and, for clients not supporting it, as text.
func newResult(op *Operation, args map[string]any, res *Response) *mcp.CallToolResult {
	body := bytes.TrimSpace(res.Body)
	if len(body) == 0 {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("success (status %d)", res.StatusCode)}}}
	}
	v, ok := parseJSON(body)
	if !ok {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}
	}
	v = trimErrors(v)

	var notes []mcp.Content
	var meta mcp.Meta
	if p := pagination(op, args, res, v); p != nil {
		meta = mcp.Meta{paginationMeta: p}
		notes = append(notes, &mcp.TextContent{Text: fmt.Sprintf("Pagination: page %d, perPage %d, returned %d of %d total (hasMore: %t)", p.Page, p.PerPage, p.Returned, p.Total, p.HasMore)})
	}

	text, err := json.Marshal(v)
	if err != nil {
		return toolError(fmt.Sprintf("failed to encode the response of ffmate: %v", err))
	}
	if len(text) > maxResultSize {
		if trimmed, from, to, ok := trimList(v, maxResultSize); ok {
			v = trimmed
			text, _ = json.Marshal(v)
			notes = append(notes, &mcp.TextContent{Text: fmt.Sprintf("Response truncated from %d to %d items to fit the context budget; narrow it with a smaller perPage or filters.", from, to)})
		}
	}

	result := &mcp.CallToolResult{
		Content:           append([]mcp.Content{&mcp.TextContent{Text: string(text)}}, notes...),
		StructuredContent: v,
	}
	if meta != nil {
		result.Meta = meta
	}
	return result
}

// parseJSON decodes a JSON document, keeping numbers as they are
func parseJSON(body []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return nil, false
	}
	return v, true
}

// trimErrors shortens all strings of "error" fields to their end (see [tailError])
func trimErrors(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok && k == "error" {
				t[k] = tailError(s)
				continue
			}
			t[k] = trimErrors(val)
		}
	case []any:
		for i := range t {
			t[i] = trimErrors(t[i])
		}
	}
	return v
}

// tailError keeps the last lines of an error (at most maxErrorLines lines and maxErrorSize bytes)
func tailError(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= maxErrorLines && len(s) <= maxErrorSize {
		return s
	}
	kept := lines
	if len(kept) > maxErrorLines {
		kept = kept[len(kept)-maxErrorLines:]
	}
	tail := strings.Join(kept, "\n")
	if len(tail) > maxErrorSize {
		tail = tail[len(tail)-maxErrorSize:]
		// do not start within a line (or a multi-byte character)
		if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
			tail = tail[i+1:]
		}
		tail = strings.ToValidUTF8(tail, "")
	}
	omitted := len(lines) - strings.Count(tail, "\n") - 1
	if omitted <= 0 {
		return fmt.Sprintf("[... %d bytes omitted from start of error ...]\n%s", len(s)-len(tail), tail)
	}
	return fmt.Sprintf("[... %d lines omitted from start of error ...]\n%s", omitted, tail)
}

// list returns the list of a response: the response itself if it is an array, otherwise its only array field
// (eg. the tasks of a batch). set replaces it.
func list(v any) (items []any, set func([]any) any) {
	switch t := v.(type) {
	case []any:
		return t, func(items []any) any { return items }
	case map[string]any:
		key := ""
		for k, val := range t {
			if _, ok := val.([]any); ok {
				if key != "" {
					return nil, nil
				}
				key = k
			}
		}
		if key == "" {
			return nil, nil
		}
		return t[key].([]any), func(items []any) any {
			out := make(map[string]any, len(t))
			for k, val := range t {
				out[k] = val
			}
			out[key] = items
			return out
		}
	}
	return nil, nil
}

// trimList drops trailing items of the list of a response (see [list]) until it fits into budget bytes
func trimList(v any, budget int) (any, int, int, bool) {
	items, set := list(v)
	if set == nil || len(items) == 0 {
		return v, 0, 0, false
	}
	empty, err := json.Marshal(set([]any{}))
	if err != nil {
		return v, 0, 0, false
	}
	size := len(empty)
	keep := 0
	for _, item := range items {
		b, err := json.Marshal(item)
		if err != nil {
			return v, 0, 0, false
		}
		// the item and its separating comma
		if size+len(b)+1 > budget {
			break
		}
		size += len(b) + 1
		keep++
	}
	if keep == len(items) {
		return v, 0, 0, false
	}
	return set(items[:keep]), len(items), keep, true
}

// pagination reads ffmate's X-Total header, the page and its size are those of the request
func pagination(op *Operation, args map[string]any, res *Response, v any) *Pagination {
	total, err := strconv.Atoi(res.Header.Get("X-Total"))
	if err != nil {
		return nil
	}
	items, set := list(v)
	if set == nil {
		return nil
	}
	p := &Pagination{Total: total, Returned: len(items), Page: intArgument(op, args, "page"), PerPage: intArgument(op, args, "perPage")}
	offset := p.Page * p.PerPage
	p.HasMore = offset+p.Returned < total
	return p
}

// intArgument is the value of an integer argument, or its default
func intArgument(op *Operation, args map[string]any, name string) int {
	v, ok := args[name]
	if !ok {
		props, _ := op.InputSchema["properties"].(map[string]any)
		prop, _ := props[name].(map[string]any)
		v = prop["default"]
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	}
	return 0
}
