package version

import (
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/auth"
)

type Controller struct {
	goyave.Component
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	debug.Controller.Debug("registered version controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	// public: reachable without authentication
	router.Get("/version", c.get).SetMeta(auth.MetaAuth, false)
}

// @Summary Get the version
// @Description Get the version of the ffmate server
// @Tags version
// @Produce json
// @Success 200 {object} dto.Version
// @ID getVersion
// @Router /version [get]
func (c *Controller) get(response *goyave.Response, _ *goyave.Request) {
	response.JSON(200, &dto.Version{Version: c.Config().GetString("app.version")})
}
