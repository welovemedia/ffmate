package controller

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/testsuite"

	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
)

// requestCount returns the number of recorded requests for the given method and route (all status codes)
// and the number of http duration series
func requestCount(t *testing.T, method, route string) (count uint64, series int) {
	families, err := metrics.Registry.Gather()
	assert.NoError(t, err)
	for _, f := range families {
		if f.GetName() != "ffmate_http_request_duration_seconds" {
			continue
		}
		for _, m := range f.GetMetric() {
			series++
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["method"] == method && labels["route"] == route {
				count += m.GetHistogram().GetSampleCount()
			}
		}
	}
	return count, series
}

func TestHTTPMetricUsesRouteTemplate(t *testing.T) {
	server := testsuite.InitServer(t)
	get := func(path string) {
		response := server.TestRequest(testsuite.NewRequest(http.MethodGet, path, nil))
		_ = response.Body.Close()
	}
	// warm up, so every status code series used below exists already
	get("/api/v1/tasks/" + uuid.NewString())
	get("/api/v1/tasks/not-a-uuid")

	countBefore, seriesBefore := requestCount(t, http.MethodGet, "/api/v1/tasks/{uuid}")
	for i := 0; i < 3; i++ {
		get("/api/v1/tasks/" + uuid.NewString())
	}
	get("/api/v1/tasks/not-a-uuid")
	countAfter, seriesAfter := requestCount(t, http.MethodGet, "/api/v1/tasks/{uuid}")

	assert.Equal(t, countBefore+4, countAfter, "all task lookups (also invalid uuids) share the route template label")
	assert.Equal(t, seriesBefore, seriesAfter, "no new series per uuid")
}

func TestMetricsEndpointExposesClusterStateAndRuntime(t *testing.T) {
	server := testsuite.InitServer(t)

	response := server.TestRequest(testsuite.NewRequest(http.MethodGet, "/metrics", nil))
	defer response.Body.Close() // nolint:errcheck
	body, _ := testsuite.ParseBody(response.Body)
	assert.Equal(t, http.StatusOK, response.StatusCode)

	for _, name := range []string{
		`ffmate_info{`,
		`ffmate_cluster_tasks{status="QUEUED"}`,
		`ffmate_cluster_clients{state="online"}`,
		`ffmate_cluster_oldest_queued_task_age_seconds`,
		`ffmate_tasks_max_concurrent`,
		`go_sql_open_connections{db_name="ffmate"}`,
		`go_goroutines`,
		`go_build_info`,
	} {
		assert.Contains(t, string(body), name)
	}
	assert.NotContains(t, string(body), "umami", "umami is telemetry only")
	assert.NotContains(t, string(body), `cluster=""`, "ffmate_info has the cluster uuid of the client record")
	assert.NotContains(t, string(body), "presets_global", "global preset names are free text and telemetry only")
}

func TestHTTPMetricRecordsUnknownPaths(t *testing.T) {
	server := testsuite.InitServer(t)
	before, _ := requestCount(t, http.MethodGet, "unmatched")

	response := server.TestRequest(testsuite.NewRequest(http.MethodGet, "/does/not/exist", nil))
	_ = response.Body.Close()
	assert.Equal(t, http.StatusNotFound, response.StatusCode)

	after, _ := requestCount(t, http.MethodGet, "unmatched")
	assert.Equal(t, before+1, after, "requests to unknown paths are recorded as route=unmatched")
}
