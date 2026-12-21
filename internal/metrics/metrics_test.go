package metrics

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
)

func TestRegistryGathers(t *testing.T) {
	families, err := Registry.Gather()
	assert.NoError(t, err)

	names := map[string]bool{}
	for _, f := range families {
		names[f.GetName()] = true
		assert.True(t,
			strings.HasPrefix(f.GetName(), namespace+"_") || strings.HasPrefix(f.GetName(), "go_") || strings.HasPrefix(f.GetName(), "process_"),
			"unexpected metric %s", f.GetName())
	}
	assert.True(t, names["ffmate_info"])
	assert.True(t, names["ffmate_tasks_max_concurrent"])
	assert.True(t, names["go_goroutines"])
	assert.True(t, names["go_build_info"])
	assert.False(t, names["ffmate_umami_total"], "umami is telemetry only")
}

func TestMetricNamingConventions(t *testing.T) {
	problems, err := testutil.GatherAndLint(Registry)
	assert.NoError(t, err)
	for _, p := range problems {
		if strings.HasPrefix(p.Metric, namespace+"_") {
			t.Errorf("%s: %s", p.Metric, p.Text)
		}
	}
}

// legacyScalarKeys are the scalar keys of the historic telemetry payload, they must always be sent
var legacyScalarKeys = []string{
	"batch.created", "batch.finished",
	"task.created", "task.deleted", "task.updated", "task.canceled", "task.restarted",
	"preset.created", "preset.updated", "preset.deleted",
	"webhook.created", "webhook.executed", "webhook.executed.direct", "webhook.updated", "webhook.deleted",
	"watchfolder.created", "watchfolder.executed", "watchfolder.updated", "watchfolder.deleted",
	"websocket.broadcast", "websocket.connect", "websocket.disconnect",
}

func TestTelemetrySnapshotKeepsLegacyContract(t *testing.T) {
	before := TelemetrySnapshot()
	for _, key := range legacyScalarKeys {
		_, ok := before[key]
		assert.True(t, ok, "legacy key %q missing", key)
	}

	WebhooksFired.WithLabelValues(WebhookGlobal).Inc()
	WebhooksFired.WithLabelValues(WebhookDirect).Add(2)
	WatchfolderScans.WithLabelValues("wf", ResultSuccess).Inc()
	WatchfolderScans.WithLabelValues("wf", ResultError).Inc()
	LegacyRestAPI.WithLabelValues("GET", "/api/v1/tasks/{uuid}").Inc()
	LegacyPreProcessing.WithLabelValues("true", "false").Inc()
	LegacyPostProcessing.WithLabelValues("false", "false").Inc()
	Umami.WithLabelValues("u", "s", "l").Inc()
	PresetsGlobal.WithLabelValues("x").Inc()
	HTTPRequestDuration.WithLabelValues("GET", "/api/v1/tasks", "200").Observe(0.1)

	snap := TelemetrySnapshot()
	assert.InDelta(t, before["webhook.executed"]+1, snap["webhook.executed"], 0, "global webhooks only")
	assert.InDelta(t, before["webhook.executed.direct"]+2, snap["webhook.executed.direct"], 0)
	assert.InDelta(t, before["watchfolder.executed"]+2, snap["watchfolder.executed"], 0, "every scan, regardless of the result")

	// historic labeled keys (label names and shape unchanged, labels sorted by name)
	for _, key := range []string{
		"rest.api{method=GET,path=/api/v1/tasks/{uuid}}",
		"task.preProcessing{scriptPath=false,sidecarPath=true}",
		"task.postProcessing{scriptPath=false,sidecarPath=false}",
		"umami{language=l,screen=s,url=u}",
		"preset.global{name=x}",
	} {
		assert.GreaterOrEqual(t, snap[key], float64(1), key)
	}

	// only historic keys are sent, new Prometheus series must not leak into the payload
	allowedPrefixes := []string{"rest.api{", "umami{", "task.preProcessing{", "task.postProcessing{", "preset.global{"}
	legacy := map[string]bool{}
	for _, k := range legacyScalarKeys {
		legacy[k] = true
	}
	for key := range snap {
		ok := legacy[key]
		for _, p := range allowedPrefixes {
			ok = ok || strings.HasPrefix(key, p)
		}
		assert.True(t, ok, "unexpected telemetry key %q", key)
	}
}

func TestStatusClass(t *testing.T) {
	assert.Equal(t, "2xx", StatusClass(204))
	assert.Equal(t, "5xx", StatusClass(503))
	assert.Equal(t, "error", StatusClass(0))
}

func TestInstanceLabels(t *testing.T) {
	if cfg.Has("ffmate.labels") {
		previous := cfg.GetStringSlice("ffmate.labels")
		defer cfg.Set("ffmate.labels", previous)
	}
	cfg.Set("ffmate.labels", []string{"gpu", "fast", "gpu", " "})

	count := 0
	for _, m := range collect(instanceLabelsCollector{}) {
		count++
		assert.Equal(t, "label", m.GetLabel()[0].GetName())
		assert.Contains(t, []string{"gpu", "fast"}, m.GetLabel()[0].GetValue())
	}
	assert.Equal(t, 2, count, "one series per distinct label")
}

func TestLabelledSeriesStartAtZero(t *testing.T) {
	families, err := Registry.Gather()
	assert.NoError(t, err)
	series := map[string]map[string]bool{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			var labels []string
			for _, l := range m.GetLabel() {
				labels = append(labels, l.GetName()+"="+l.GetValue())
			}
			if series[f.GetName()] == nil {
				series[f.GetName()] = map[string]bool{}
			}
			series[f.GetName()][strings.Join(labels, ",")] = true
		}
	}
	for name, labels := range map[string][]string{
		"ffmate_tasks_finished_total":               {"result=error,source=watchfolder", "result=canceled,source=api"},
		"ffmate_tasks_failed_total":                 {"stage=interrupted", "stage=pre_processing"},
		"ffmate_task_duration_seconds":              {"result=canceled"},
		"ffmate_processing_runs_total":              {"result=error,stage=post"},
		"ffmate_webhook_delivery_attempts_total":    {"status=5xx", "status=error"},
		"ffmate_cluster_listener_events_total":      {"event=connection_attempt_failed"},
		"ffmate_cluster_notification_bytes_total":   {"direction=received"},
		"ffmate_websocket_broadcasts_dropped_total": {"queue=cluster"},
	} {
		for _, l := range labels {
			assert.True(t, series[name][l], "%s{%s} exists from the start", name, l)
		}
	}
}
