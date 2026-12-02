package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"goyave.dev/goyave/v5"
)

// MetricsMiddleware records duration, status code and route of every request.
// It is registered before the auth middleware, so rejected (401) requests are recorded too.
type MetricsMiddleware struct {
	goyave.Component
}

func (m *MetricsMiddleware) Init(_ *goyave.Server) {
	debug.Middleware.Debug("registered metrics middleware")
}

func (m *MetricsMiddleware) Handle(next goyave.Handler) goyave.Handler {
	return func(response *goyave.Response, request *goyave.Request) {
		start := time.Now()
		metrics.HTTPRequestsInFlight.Inc()
		defer func() {
			metrics.HTTPRequestsInFlight.Dec()
			rec := recover()

			// long-lived websocket connections would distort the latency
			if !response.Hijacked() {
				status := response.GetStatus()
				switch {
				case rec != nil:
					status = http.StatusInternalServerError
				case status == 0:
					// nothing written, the router answers with 204 (RFC 7231, 6.3.5)
					status = http.StatusNoContent
				}
				metrics.HTTPRequestDuration.
					WithLabelValues(request.Method(), metricsRoute(request), strconv.Itoa(status)).
					Observe(time.Since(start).Seconds())
			}

			if rec != nil {
				panic(rec) // handled by goyave's recovery middleware
			}
		}()

		next(response, request)
	}
}

// metricsRoute returns the route template (e.g. /api/v1/tasks/{uuid}) instead of the raw request path,
// so the number of metric series stays bounded. Requests not matching any route share one label.
func metricsRoute(request *goyave.Request) string {
	route := request.Route
	if route == nil || route.GetName() == goyave.RouteNotFound || route.GetName() == goyave.RouteMethodNotAllowed {
		return "unmatched"
	}
	return route.GetFullURI()
}
