package ffmpeg

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	promDto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

func execute(ctx context.Context, command string) error {
	return NewService().Execute(&ExecutionRequest{
		Ctx:        ctx,
		Task:       &model.Task{UUID: "metrics-test"},
		Command:    command,
		UpdateFunc: func(float64, float64) {},
	})
}

func TestFFmpegExitCodesAndResources(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()

	// missing input file: ffmpeg exits with an error code (254 on current versions, 1 on older ones)
	errorCodes := func() float64 {
		return promtest.ToFloat64(metrics.FFmpegExitCodes.WithLabelValues("1")) + promtest.ToFloat64(metrics.FFmpegExitCodes.WithLabelValues("254"))
	}
	failed := errorCodes()
	assert.Error(t, execute(context.Background(), "-y -i "+quote(filepath.Join(dir, "missing.mp4"))+" "+quote(filepath.Join(dir, "out.mp4"))))
	assert.InDelta(t, failed+1, errorCodes(), 0)

	// canceled while running: counted as canceled, not as a crash
	canceled := promtest.ToFloat64(metrics.FFmpegExitCodes.WithLabelValues(metrics.ExitCodeCanceled))
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(500*time.Millisecond, func() { cancel(errors.New("canceled")) })
	_ = execute(ctx, "-y -re -f lavfi -i testsrc=d=30:s=64x64 "+quote(filepath.Join(dir, "long.mp4")))
	assert.InDelta(t, canceled+1, promtest.ToFloat64(metrics.FFmpegExitCodes.WithLabelValues(metrics.ExitCodeCanceled)), 0)

	// a successful run adds cpu time and a memory observation
	cpu := promtest.ToFloat64(metrics.FFmpegCPUSeconds)
	rss := sampleCount(t, metrics.FFmpegMaxRSS)
	assert.NoError(t, execute(context.Background(), "-y -f lavfi -i testsrc=d=2:s=320x240 "+quote(filepath.Join(dir, "ok.mp4"))))
	assert.Greater(t, promtest.ToFloat64(metrics.FFmpegCPUSeconds), cpu)
	if runtime.GOOS != "windows" {
		assert.Equal(t, rss+1, sampleCount(t, metrics.FFmpegMaxRSS))
	}
}

func sampleCount(t *testing.T, h prometheus.Histogram) uint64 {
	m := &promDto.Metric{}
	assert.NoError(t, h.Write(m))
	return m.GetHistogram().GetSampleCount()
}
