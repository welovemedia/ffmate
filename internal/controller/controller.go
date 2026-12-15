package controller

import (
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/controller/apikey"
	"github.com/welovemedia/ffmate/v2/internal/controller/client"
	"github.com/welovemedia/ffmate/v2/internal/controller/debug"
	"github.com/welovemedia/ffmate/v2/internal/controller/health"
	"github.com/welovemedia/ffmate/v2/internal/controller/owl"
	"github.com/welovemedia/ffmate/v2/internal/controller/preset"
	"github.com/welovemedia/ffmate/v2/internal/controller/prometheus"
	"github.com/welovemedia/ffmate/v2/internal/controller/settings"
	"github.com/welovemedia/ffmate/v2/internal/controller/swagger"
	"github.com/welovemedia/ffmate/v2/internal/controller/task"
	"github.com/welovemedia/ffmate/v2/internal/controller/ui"
	"github.com/welovemedia/ffmate/v2/internal/controller/umami"
	"github.com/welovemedia/ffmate/v2/internal/controller/version"
	"github.com/welovemedia/ffmate/v2/internal/controller/watchfolder"
	"github.com/welovemedia/ffmate/v2/internal/controller/webhook"
	"github.com/welovemedia/ffmate/v2/internal/controller/websocket"
	"goyave.dev/goyave/v5"
	ws "goyave.dev/goyave/v5/websocket"
)

func Register(_ *goyave.Server, router *goyave.Router) {
	apiRouter := router.Subrouter("/api/v1")
	apiRouter.Controller(&version.Controller{})
	apiRouter.Controller(&preset.Controller{})
	apiRouter.Controller(&webhook.Controller{})
	apiRouter.Controller(&watchfolder.Controller{})
	apiRouter.Controller(&task.Controller{})
	apiRouter.Controller(&settings.Controller{})
	apiRouter.Controller(&client.Controller{})
	apiRouter.Controller(&debug.Controller{})
	apiRouter.Controller(&apikey.Controller{})
	// recorded metrics
	if cfg.GetOrDefault("ffmate.isOwl", false) {
		apiRouter.Controller(&owl.Controller{})
	}
	// websocket
	apiRouter.Subrouter("/ws").Controller(ws.New(&websocket.Controller{}))

	// health
	router.Controller(&health.Controller{})
	// swagger
	router.Controller(&swagger.Controller{})
	// ui
	router.Controller(&ui.Controller{})
	// umami
	router.Controller(&umami.Controller{})
	// prometheus
	router.Controller(&prometheus.Controller{})
}
