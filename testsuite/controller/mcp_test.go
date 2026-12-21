package controller

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
