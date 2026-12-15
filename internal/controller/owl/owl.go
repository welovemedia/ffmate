package owl

import (
	"time"

	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/exception"
	"github.com/welovemedia/ffmate/v2/internal/middleware"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/util/typeutil"
)

type Service interface {
	Status() (*dto.OwlStatus, error)
	Metrics() ([]dto.Metric, error)
	Series(name string, instance string) ([]dto.MetricSeries, error)
	Query(query *dto.MetricQuery) (*dto.MetricResult, error)
	Delete(before int64, name string, instance string) (int64, error)
}

// Controller serves the recorded metrics. It is only registered if owl is enabled.
type Controller struct {
	goyave.Component
	owlService Service
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	c.owlService = server.Service(service.Owl).(Service)
	debug.Controller.Debug("registered owl controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	owl := router.Subrouter("/owl")
	owl.Get("/status", c.status).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	owl.Get("/metrics", c.metrics).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	owl.Delete("/metrics", c.delete).ValidateQuery(c.DeleteRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	owl.Get("/series", c.series).ValidateQuery(c.SeriesRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	owl.Get("/query", c.query).ValidateQuery(c.QueryRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
}

// @Summary Get the status of the metrics recording
// @Description Get the thresholds, the last scrape and the amount of recorded metrics (requires ffmate to be started with --owl=true)
// @Tags owl
// @Produce json
// @Success 200 {object} dto.OwlStatus
// @ID getOwlStatus
// @Router /owl/status [get]
func (c *Controller) status(response *goyave.Response, _ *goyave.Request) {
	status, err := c.owlService.Status()
	respond(response, status, err)
}

// @Summary List recorded metrics
// @Description List all recorded metrics with their type, labels and instances (requires ffmate to be started with --owl=true)
// @Tags owl
// @Produce json
// @Success 200 {object} []dto.Metric
// @ID listMetrics
// @Router /owl/metrics [get]
func (c *Controller) metrics(response *goyave.Response, _ *goyave.Request) {
	metrics, err := c.owlService.Metrics()
	respond(response, metrics, err)
}

// @Summary Delete recorded metrics
// @Description Delete recorded samples of all or selected metrics (requires ffmate to be started with --owl=true)
// @Tags owl
// @Param name query string false "only delete samples of this metric"
// @Param instance query string false "only delete samples of this instance"
// @Param before query int false "only delete samples older than this unix timestamp in milliseconds (default: now)"
// @Produce json
// @Success 200 {object} dto.MetricsDeleted
// @ID deleteMetrics
// @Router /owl/metrics [delete]
func (c *Controller) delete(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.MetricDelete](request.Query)
	deleted, err := c.owlService.Delete(query.Before.Default(time.Now().UnixMilli()), query.Name.Default(""), query.Instance.Default(""))
	respond(response, &dto.MetricsDeleted{Deleted: deleted}, err)
}

// @Summary List recorded series
// @Description List all recorded series with their labels (requires ffmate to be started with --owl=true)
// @Tags owl
// @Param name query string false "only list series of this metric"
// @Param instance query string false "only list series of this instance"
// @Produce json
// @Success 200 {object} []dto.MetricSeries
// @ID listMetricSeries
// @Router /owl/series [get]
func (c *Controller) series(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.MetricSeriesQuery](request.Query)
	series, err := c.owlService.Series(query.Name.Default(""), query.Instance.Default(""))
	respond(response, series, err)
}

// @Summary Query a recorded metric over time
// @Description Evaluate a metric over time, merged into one series per combination of the labels in 'by' (requires ffmate to be started with --owl=true)
// @Tags owl
// @Param name query string true "the name of the metric"
// @Param fn query string false "how to reduce samples: avg, min, max, last (gauge); rate, increase, last (counter); rate, increase, avg, p50, p90, p95, p99 (histogram)" Enums(avg, min, max, last, increase, rate, p50, p90, p95, p99)
// @Param agg query string false "how to merge series (default: sum), ignored for avg and percentiles of histograms" Enums(sum, avg, min, max)
// @Param by query string false "comma-separated labels to keep, 'instance' is available for every metric, * keeps all (default: none)"
// @Param match query string false "comma-separated label filters: label=value, label!=value, a trailing * matches any suffix (eg. code=5*)"
// @Param instance query string false "only include this instance"
// @Param from query int false "start as unix timestamp in milliseconds (default: one hour before to)"
// @Param to query int false "end as unix timestamp in milliseconds (default: now)"
// @Param step query int false "seconds per point (default: range / 200, at least 30)"
// @Param limit query int false "only return the series with the largest total"
// @Produce json
// @Success 200 {object} dto.MetricResult
// @ID queryMetric
// @Router /owl/query [get]
func (c *Controller) query(response *goyave.Response, request *goyave.Request) {
	result, err := c.owlService.Query(typeutil.MustConvert[*dto.MetricQuery](request.Query))
	respond(response, result, err)
}

func respond(response *goyave.Response, data any, err error) {
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, ""))
		return
	}
	response.JSON(200, data)
}
