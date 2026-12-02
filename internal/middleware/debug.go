package middleware

import (
	"strings"

	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"goyave.dev/goyave/v5"
)

type DebugoMiddleware struct {
	goyave.Component
}

func (m *DebugoMiddleware) Init(_ *goyave.Server) {
	debug.Middleware.Debug("registered debug middleware")
}

func (m *DebugoMiddleware) Handle(next goyave.Handler) goyave.Handler {
	return func(response *goyave.Response, request *goyave.Request) {
		debug.HTTP.Debug("%s \"%s\"", request.Method(), request.URL())

		// legacy telemetry series ("rest.api"): /api/* requests that passed auth
		if strings.HasPrefix(request.URL().Path, "/api/") {
			metrics.LegacyRestAPI.WithLabelValues(request.Method(), metricsRoute(request)).Inc()
		}

		next(response, request)
	}
}
