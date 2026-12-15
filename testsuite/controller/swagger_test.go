package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
	"github.com/welovemedia/ffmate/v2/internal/docs"
	"github.com/welovemedia/ffmate/v2/testsuite"
	"goyave.dev/goyave/v5"
)

func TestSwagger(t *testing.T) {
	server := testsuite.InitServer(t)

	request := testsuite.NewRequest(http.MethodGet, "/swagger", nil)
	response := server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, "/swagger/index.html", response.Header.Get("Location"), "GET /swagger")
	assert.Equal(t, http.StatusPermanentRedirect, response.StatusCode, "GET /swagger")

	request = testsuite.NewRequest(http.MethodGet, "/swagger/", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, "/swagger/index.html", response.Header.Get("Location"), "GET /swagger/")
	assert.Equal(t, http.StatusPermanentRedirect, response.StatusCode, "GET /swagger/")

	request = testsuite.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	response = server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	body, _ := testsuite.ParseBody(response.Body)
	assert.Equal(t, http.StatusOK, response.StatusCode, "GET /swagger/index.html")
	assert.Containsf(t, string(body), "swagger-ui.css", "GET /swagger/index.html")
}

// Swagger UI must use the host/scheme the page was loaded from, so the spec must not hardcode them
func TestSwaggerSpecHasNoHostAndSchemes(t *testing.T) {
	server := testsuite.InitServer(t)

	request := testsuite.NewRequest(http.MethodGet, "/swagger/doc.json", nil)
	response := server.TestRequest(request)
	defer response.Body.Close() // nolint:errcheck
	assert.Equal(t, http.StatusOK, response.StatusCode)

	body, _ := io.ReadAll(response.Body)
	var spec struct {
		Host     string   `json:"host"`
		Schemes  []string `json:"schemes"`
		BasePath string   `json:"basePath"`
	}
	assert.NoError(t, json.Unmarshal(body, &spec))
	assert.Empty(t, spec.Host)
	assert.Empty(t, spec.Schemes)
	assert.Equal(t, "/api/v1", spec.BasePath)
}

// Every api route must be documented in the swagger spec (and vice versa), as the mcp server is built from it
func TestSwaggerSpecMatchesRegisteredRoutes(t *testing.T) {
	// the owl routes are documented as well, but only registered if enabled
	cfg.Set("ffmate.isOwl", true)
	defer cfg.Set("ffmate.isOwl", false)
	server := testsuite.InitServer(t)

	var spec struct {
		Paths    map[string]map[string]any `json:"paths"`
		BasePath string                    `json:"basePath"`
	}
	assert.NoError(t, json.Unmarshal([]byte(docs.SwaggerInfo.ReadDoc()), &spec))

	documented := map[string]bool{}
	for path, ops := range spec.Paths {
		for method := range ops {
			documented[strings.ToUpper(method)+" "+spec.BasePath+path] = true
		}
	}

	registered := map[string]bool{}
	var walk func(router *goyave.Router)
	walk = func(router *goyave.Router) {
		for _, route := range router.GetRoutes() {
			uri := route.GetFullURI()
			if !strings.HasPrefix(uri, spec.BasePath+"/") || strings.HasPrefix(uri, spec.BasePath+"/ws") {
				continue
			}
			for _, method := range route.GetMethods() {
				if method == http.MethodHead || method == http.MethodOptions {
					continue
				}
				registered[method+" "+uri] = true
			}
		}
		for _, sub := range router.GetSubrouters() {
			walk(sub)
		}
	}
	walk(server.Router())

	assert.NotEmpty(t, registered)
	assert.Equal(t, registered, documented, "registered api routes and swagger spec differ (run 'make swagger' and check the annotations)")
}
