package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/mcpserver"
	"github.com/welovemedia/ffmate/v2/internal/middleware"
	"github.com/welovemedia/ffmate/v2/testsuite"
	"goyave.dev/goyave/v5"
)

// routeParam matches goyave route parameters, including those restricted by a pattern ({uuid:[a-z]+})
var routeParam = regexp.MustCompile(`\{([^:}]+)(:[^}]*)?\}`)

// The access documented for mcp (@x-mcp-access) must match the access the route requires
func TestMCPAccessMatchesRoutes(t *testing.T) {
	server := testsuite.InitServer(t)
	access := map[string]string{}
	var walk func(router *goyave.Router)
	walk = func(router *goyave.Router) {
		for _, route := range router.GetRoutes() {
			// routes without access meta accept any api key, they are documented without @x-mcp-access
			level := ""
			if meta, ok := route.LookupMeta(middleware.MetaAccess); ok {
				level = fmt.Sprint(meta)
			}
			for _, method := range route.GetMethods() {
				uri := routeParam.ReplaceAllString(route.GetFullURI(), "{$1}")
				access[method+" "+uri] = level
			}
		}
		for _, sub := range router.GetSubrouters() {
			walk(sub)
		}
	}
	walk(server.Router())

	spec, err := mcpserver.LoadSpec()
	require.NoError(t, err)
	for _, op := range spec.Operations {
		route := op.Method + " " + spec.BasePath + op.Path
		want, ok := access[route]
		if assert.True(t, ok, "%s (%s) has no route", op.ID, route) {
			assert.Equal(t, want, op.Access, "%s (%s): @x-mcp-access", op.ID, route)
		}
	}
}

// The responses of ffmate must conform to the output schemas offered by the mcp server, as the mcp server
// returns them as structured content
func TestMCPOutputSchemasMatchResponses(t *testing.T) {
	// api keys require basic auth
	cfg.Set("ffmate.isAuth", true)
	t.Cleanup(func() { cfg.Set("ffmate.isAuth", false) })
	server := testsuite.InitServer(t)
	spec, err := mcpserver.LoadSpec()
	require.NoError(t, err)

	operations := map[string]*mcpserver.Operation{}
	for i := range spec.Operations {
		operations[spec.Operations[i].ID] = &spec.Operations[i]
	}
	validate := func(t *testing.T, id string, body []byte) {
		t.Helper()
		op := operations[id]
		require.NotNil(t, op, id)
		require.NotNil(t, op.OutputSchema, id)
		b, _ := json.Marshal(op.OutputSchema)
		var s jsonschema.Schema
		require.NoError(t, json.Unmarshal(b, &s))
		resolved, err := s.Resolve(nil)
		require.NoError(t, err, id)
		var instance any
		require.NoError(t, json.Unmarshal(body, &instance), id)
		assert.NoError(t, resolved.Validate(instance), "%s: %s", id, body)
	}
	call := func(t *testing.T, id string, uuid string, payload any) []byte {
		t.Helper()
		op := operations[id]
		require.NotNil(t, op, id)
		var reader io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			reader = bytes.NewReader(b)
		}
		request := testsuite.NewRequest(op.Method, spec.BasePath+strings.ReplaceAll(op.Path, "{uuid}", uuid), reader)
		if payload != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response := server.TestRequest(request)
		defer response.Body.Close() // nolint:errcheck
		body, _ := io.ReadAll(response.Body)
		require.Equal(t, http.StatusOK, response.StatusCode, "%s: %s", id, body)
		validate(t, id, body)
		return body
	}
	uuidOf := func(body []byte) string {
		var v struct {
			UUID string `json:"uuid"`
		}
		_ = json.Unmarshal(body, &v)
		return v.UUID
	}

	ids := map[string]string{}
	ids["preset"] = uuidOf(call(t, "createPreset", "", newPreset))
	ids["task"] = uuidOf(call(t, "createTask", "", newTask))
	// a task without any of the optional fields
	minimal := uuidOf(call(t, "createTask", "", &dto.NewTask{Name: "minimal", Command: "-y"}))
	call(t, "getTask", minimal, nil)
	call(t, "createPreset", "", &dto.NewPreset{Name: "minimal", Command: "-y"})
	call(t, "listPresets", "", nil)
	ids["batch"] = uuidOf(call(t, "createBatch", "", &dto.NewBatch{Tasks: []*dto.NewTask{newTask, newTask}}))
	watchfolder := *newWatchfolder
	watchfolder.Preset = ids["preset"]
	ids["watchfolder"] = uuidOf(call(t, "createWatchfolder", "", &watchfolder))
	ids["webhook"] = uuidOf(call(t, "createWebhook", "", &dto.NewWebhook{Event: dto.TaskCreated, URL: "https://example.com"}))
	ids["apikey"] = uuidOf(call(t, "createAPIKey", "", &dto.NewAPIKey{Name: "test", Access: dto.APIKeyAccessRead}))

	byOperation := map[string]string{
		"getPreset": "preset", "updatePreset": "preset", "getTask": "task", "cancelTask": "task", "restartTask": "task",
		"getBatch": "batch", "getWatchfolder": "watchfolder", "updateWatchfolder": "watchfolder", "getWebhook": "webhook",
		"updateWebhook": "webhook", "getAPIKey": "apikey", "rotateAPIKey": "apikey",
	}
	payloads := map[string]any{
		"updatePreset":      newPreset,
		"updateWatchfolder": &watchfolder,
		"updateWebhook":     &dto.NewWebhook{Event: dto.TaskUpdated, URL: "https://example.com"},
		"saveSettings":      &dto.Settings{},
	}
	for _, op := range spec.Operations {
		if op.OutputSchema == nil || strings.HasPrefix(op.ID, "create") || (op.Method != http.MethodGet && payloads[op.ID] == nil && byOperation[op.ID] == "") {
			continue
		}
		if strings.Contains(op.Path, "{") && byOperation[op.ID] == "" {
			t.Errorf("no resource to call %s with", op.ID)
			continue
		}
		t.Run(op.ID, func(t *testing.T) {
			call(t, op.ID, ids[byOperation[op.ID]], payloads[op.ID])
		})
	}
}
