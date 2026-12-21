package watchfolder

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

func TestWatchfolderMetricsHaveNameLabel(t *testing.T) {
	_, svc := prepare(t)

	broken, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Name: "broken-" + uuid.NewString(), Path: filepath.Join(t.TempDir(), "missing"), Interval: 1})
	assert.NoError(t, err)
	dir := t.TempDir()
	for _, f := range []string{"a.mp4", "b.mp4"} {
		assert.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644))
	}
	working, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Name: "working-" + uuid.NewString(), Path: dir, Interval: 1})
	assert.NoError(t, err)

	svc.startWatchfolder(broken)
	svc.startWatchfolder(working)
	defer func() {
		_ = svc.repository.Delete(broken)
		_ = svc.repository.Delete(working)
	}()

	assert.Eventually(t, func() bool {
		return promtest.ToFloat64(metrics.WatchfolderScans.WithLabelValues(broken.Name, metrics.ResultError)) >= 1 &&
			promtest.ToFloat64(metrics.WatchfolderFilesQueued.WithLabelValues(working.Name)) == 2
	}, 5*time.Second, 50*time.Millisecond)
	assert.Zero(t, promtest.ToFloat64(metrics.WatchfolderScans.WithLabelValues(working.Name, metrics.ResultError)), "errors only under the broken watchfolder")
	assert.Zero(t, promtest.ToFloat64(metrics.WatchfolderFilesQueued.WithLabelValues(broken.Name)))
}

func TestWatchfolderFilesPending(t *testing.T) {
	_, svc := prepare(t)

	dir := t.TempDir()
	file := filepath.Join(dir, "growing.mp4")
	assert.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	wf, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Name: "growing-" + uuid.NewString(), Path: dir, Interval: 1, GrowthChecks: 3})
	assert.NoError(t, err)
	svc.startWatchfolder(wf)
	defer func() { _ = svc.repository.Delete(wf) }()

	pending := func() float64 { return promtest.ToFloat64(metrics.WatchfolderFilesPending.WithLabelValues(wf.Name)) }
	assert.Eventually(t, func() bool { return pending() == 1 }, 5*time.Second, 50*time.Millisecond, "a growing file is pending")

	// the file is gone before its growth checks passed: it is no longer pending
	assert.NoError(t, os.Remove(file))
	assert.Eventually(t, func() bool { return pending() == 0 }, 5*time.Second, 50*time.Millisecond, "a removed file is no longer pending")
}
