package metrics

import (
	"fmt"
	"sort"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	promDto "github.com/prometheus/client_model/go"
)

// The telemetry payload ("metrics") is a contract with the telemetry backend and must stay stable,
// independent of the Prometheus metric names and labels on /metrics:
//   - scalar keys are always sent (also with value 0)
//   - labeled keys are sent as "key{label=value,...}" (labels sorted by name) once observed
//
// telemetryScalars holds the historic scalar keys.
var telemetryScalars = map[string]func() float64{
	"batch.created":  value(BatchesCreated),
	"batch.finished": value(BatchesFinished),

	"task.created":   value(TasksCreated),
	"task.deleted":   value(TasksDeleted),
	"task.updated":   value(TasksUpdated),
	"task.canceled":  value(TasksCanceled),
	"task.restarted": value(TasksRestarted),

	"preset.created": value(PresetsCreated),
	"preset.updated": value(PresetsUpdated),
	"preset.deleted": value(PresetsDeleted),

	"webhook.created":         value(WebhooksCreated),
	"webhook.executed":        childValue(WebhooksFired, WebhookGlobal),
	"webhook.executed.direct": childValue(WebhooksFired, WebhookDirect),
	"webhook.updated":         value(WebhooksUpdated),
	"webhook.deleted":         value(WebhooksDeleted),

	"watchfolder.created":  value(WatchfoldersCreated),
	"watchfolder.executed": value(WatchfolderScans), // all scans, regardless of the result
	"watchfolder.updated":  value(WatchfoldersUpdated),
	"watchfolder.deleted":  value(WatchfoldersDeleted),

	"websocket.broadcast":  value(WebsocketMessages),
	"websocket.connect":    value(WebsocketConnects),
	"websocket.disconnect": value(WebsocketDisconnects),
}

// telemetryLabeled holds the historic labeled keys; the collectors must keep the historic label names
var telemetryLabeled = map[string]prometheus.Collector{
	"rest.api":            LegacyRestAPI,
	"umami":               Umami,
	"task.preProcessing":  LegacyPreProcessing,
	"task.postProcessing": LegacyPostProcessing,
	"preset.global":       PresetsGlobal,
}

// TelemetrySnapshot returns the current values of all metrics sent with telemetry
func TelemetrySnapshot() map[string]float64 {
	result := make(map[string]float64, len(telemetryScalars))
	for key, fn := range telemetryScalars {
		result[key] = fn()
	}
	for key, collector := range telemetryLabeled {
		for _, m := range collect(collector) {
			labels := make([]string, len(m.Label))
			for i, l := range m.Label {
				labels[i] = fmt.Sprintf("%s=%s", l.GetName(), l.GetValue())
			}
			sort.Strings(labels)
			result[fmt.Sprintf("%s{%s}", key, strings.Join(labels, ","))] = metricValue(m)
		}
	}
	return result
}

// value returns the sum of all series of a collector (a plain counter has exactly one)
func value(c prometheus.Collector) func() float64 {
	return func() float64 {
		var sum float64
		for _, m := range collect(c) {
			sum += metricValue(m)
		}
		return sum
	}
}

// childValue returns the value of one series of a counter vec
func childValue(vec *prometheus.CounterVec, labelValues ...string) func() float64 {
	return value(vec.WithLabelValues(labelValues...))
}

func collect(c prometheus.Collector) []*promDto.Metric {
	ch := make(chan prometheus.Metric)
	go func() {
		c.Collect(ch)
		close(ch)
	}()
	var out []*promDto.Metric
	for metric := range ch {
		m := &promDto.Metric{}
		if err := metric.Write(m); err == nil {
			out = append(out, m)
		}
	}
	return out
}

func metricValue(m *promDto.Metric) float64 {
	switch {
	case m.Counter != nil:
		return m.Counter.GetValue()
	case m.Gauge != nil:
		return m.Gauge.GetValue()
	case m.Histogram != nil:
		return float64(m.Histogram.GetSampleCount())
	}
	return 0
}
