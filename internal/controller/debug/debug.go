package debug

import (
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/middleware"
	"github.com/yosev/debugo"
	"goyave.dev/goyave/v5"
)

type Controller struct {
	goyave.Component
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	debug.Controller.Debug("registered debug controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	router.Delete("/debug", c.delete).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Patch("/debug/{namespace}", c.set).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
}

// @Summary Set debug namespace(s)
// @Description Set debug namespace(s)
// @Tags debug
// @Success 204
// @Param namespace path string true "the debugo namespace(s) to enable (eg. '*')"
// @ID setDebugNamespace
// @x-mcp-access "write"
// @x-mcp-destructive false
// @x-mcp-idempotent true
// @Router /debug/{namespace} [patch]
func (c *Controller) set(response *goyave.Response, request *goyave.Request) {
	ns := request.RouteParams["namespace"]
	debugo.SetNamespace(ns)
	debug.Log.Info("changed debug namespace to '%s'", ns)

	response.Status(204)
}

// @Summary Turn debugging off
// @Description Turn debugging off
// @Tags debug
// @Success 204
// @ID disableDebug
// @x-mcp-access "write"
// @Router /debug [delete]
func (c *Controller) delete(response *goyave.Response, _ *goyave.Request) {
	debug.Log.Info("disabled debug namespace")
	debugo.SetNamespace("")
	response.Status(204)
}
