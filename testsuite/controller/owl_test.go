package controller

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/testsuite"
	"goyave.dev/goyave/v5/util/testutil"

	_ "github.com/welovemedia/ffmate/v2/internal/dialect"
)

func owlRequest(t *testing.T, server *testutil.TestServer, method string, path string) *http.Response {
	t.Helper()
	response := server.TestRequest(testsuite.NewRequest(method, "/api/v1/owl"+path, nil))
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func TestOwlDisabled(t *testing.T) {
	server := testsuite.InitServer(t)
	for _, path := range []string{"/status", "/metrics", "/series", "/query?name=ffmate_tasks_running"} {
		assert.Equal(t, http.StatusNotFound, owlRequest(t, server, http.MethodGet, path).StatusCode, path) // nolint:bodyclose
	}
	assert.False(t, server.DB().Migrator().HasTable(&model.MetricSeries{}))
}

func TestOwl(t *testing.T) {
	cfg.Set("ffmate.isOwl", true)
	defer cfg.Set("ffmate.isOwl", false)
	server := testsuite.InitServer(t)

	now := time.Now().UnixMilli()
	series := &model.MetricSeries{Instance: "a", Name: "ffmate_g", Labels: `{"status":"RUNNING"}`, Type: dto.MetricGauge, Help: "help"}
	assert.NoError(t, server.DB().Create(series).Error)
	assert.NoError(t, server.DB().Create(&model.MetricSample{SeriesID: series.ID, TS: now - 120_000, Value: 3}).Error)

	response := owlRequest(t, server, http.MethodGet, "/status") // nolint:bodyclose
	assert.Equal(t, http.StatusOK, response.StatusCode)
	status, err := testsuite.ParseJSONBody[dto.OwlStatus](response.Body)
	assert.NoError(t, err)
	assert.Equal(t, int64(10), status.Interval)
	assert.Equal(t, int64(1), status.Samples)
	assert.Equal(t, []string{"a"}, status.Instances)

	response = owlRequest(t, server, http.MethodGet, "/metrics") // nolint:bodyclose
	metrics, err := testsuite.ParseJSONBody[[]dto.Metric](response.Body)
	assert.NoError(t, err)
	assert.Equal(t, []dto.Metric{{Name: "ffmate_g", Type: dto.MetricGauge, Help: "help", Labels: []string{"status"}, Instances: []string{"a"}, Series: 1}}, metrics)

	response = owlRequest(t, server, http.MethodGet, "/series?name=ffmate_g") // nolint:bodyclose
	list, err := testsuite.ParseJSONBody[[]dto.MetricSeries](response.Body)
	assert.NoError(t, err)
	assert.Equal(t, []dto.MetricSeries{{Name: "ffmate_g", Type: dto.MetricGauge, Instance: "a", Labels: map[string]string{"status": "RUNNING"}}}, list)

	path := fmt.Sprintf("/query?name=ffmate_g&fn=last&by=status&match=status=RUN*&from=%d&to=%d&step=30", now-90_000, now)
	response = owlRequest(t, server, http.MethodGet, path) // nolint:bodyclose
	assert.Equal(t, http.StatusOK, response.StatusCode)
	result, err := testsuite.ParseJSONBody[dto.MetricResult](response.Body)
	assert.NoError(t, err)
	assert.Equal(t, int64(30), result.Step)
	assert.Len(t, result.Series, 1)
	assert.Equal(t, map[string]string{"status": "RUNNING"}, result.Series[0].Labels)
	assert.Len(t, result.Series[0].Points, 3)
	assert.InDelta(t, 3, *result.Series[0].Points[0].Value, 0)

	response = owlRequest(t, server, http.MethodDelete, "/metrics?name=ffmate_g") // nolint:bodyclose
	deleted, err := testsuite.ParseJSONBody[dto.MetricsDeleted](response.Body)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), deleted.Deleted)
}

func TestOwlValidation(t *testing.T) {
	cfg.Set("ffmate.isOwl", true)
	defer cfg.Set("ffmate.isOwl", false)
	server := testsuite.InitServer(t)

	assert.Equal(t, http.StatusUnprocessableEntity, owlRequest(t, server, http.MethodGet, "/query").StatusCode)               // nolint:bodyclose
	assert.Equal(t, http.StatusUnprocessableEntity, owlRequest(t, server, http.MethodGet, "/query?name=a&fn=foo").StatusCode) // nolint:bodyclose
	assert.Equal(t, http.StatusBadRequest, owlRequest(t, server, http.MethodGet, "/query?name=a&match=foo").StatusCode)       // nolint:bodyclose
	assert.Equal(t, http.StatusBadRequest, owlRequest(t, server, http.MethodGet, "/query?name=a&from=10&to=5").StatusCode)    // nolint:bodyclose
	assert.Equal(t, http.StatusOK, owlRequest(t, server, http.MethodGet, "/query?name=ffmate_not_recorded_yet").StatusCode)   // nolint:bodyclose
	assert.Equal(t, http.StatusUnprocessableEntity, owlRequest(t, server, http.MethodDelete, "/metrics?before=x").StatusCode) // nolint:bodyclose
}
