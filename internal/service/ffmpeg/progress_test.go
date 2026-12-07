package ffmpeg

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
)

func TestEstimateRemainingTimeRejectsNonPositiveSpeedAndDuration(t *testing.T) {
	cases := []struct {
		name     string
		progress FFmpegProgress
		duration float64
	}{
		{
			name:     "zero speed at end of duration",
			progress: FFmpegProgress{Frame: 10, Time: 60, Speed: "0.00x"},
			duration: 60,
		},
		{
			name:     "zero speed mid stream",
			progress: FFmpegProgress{Frame: 10, Time: 10, Speed: "0.00x"},
			duration: 60,
		},
		{
			name:     "negative speed",
			progress: FFmpegProgress{Frame: 10, Time: 10, Speed: "-1x"},
			duration: 60,
		},
		{
			name:     "zero duration",
			progress: FFmpegProgress{Frame: 10, Time: 5, Speed: "2x"},
			duration: 0,
		},
		{
			name:     "zero duration and zero speed",
			progress: FFmpegProgress{Frame: 1, Time: 0, Speed: "0x"},
			duration: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			remaining, err := tc.progress.EstimateRemainingTime(tc.duration)
			assert.Error(t, err)
			assert.False(t, math.IsNaN(remaining) || math.IsInf(remaining, 0), "remaining must be finite")
		})
	}
}

func TestEstimateRemainingTimeNormalAndClamped(t *testing.T) {
	p := FFmpegProgress{Frame: 100, Time: 30, Speed: "2x"}
	remaining, err := p.EstimateRemainingTime(60)
	assert.NoError(t, err)
	assert.InDelta(t, 15.0, remaining, 0.001)

	over := FFmpegProgress{Frame: 200, Time: 65, Speed: "2x"}
	remaining, err = over.EstimateRemainingTime(60)
	assert.NoError(t, err)
	assert.InDelta(t, 0.0, remaining, 0.001)
}

func TestExecuteReportsFiniteProgressWithoutDuration(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "out.mp4")

	var updates int
	err := NewService().Execute(&ExecutionRequest{
		Ctx:     context.Background(),
		Task:    &model.Task{UUID: "progress-finite-test"},
		Command: "-y -f lavfi -i testsrc=d=0.5:s=64x64 " + quote(out),
		UpdateFunc: func(progress float64, remaining float64) {
			updates++
			assert.False(t, math.IsNaN(progress) || math.IsInf(progress, 0), "progress must be finite, got %v", progress)
			assert.False(t, math.IsNaN(remaining) || math.IsInf(remaining, 0), "remaining must be finite, got %v", remaining)
		},
	})
	assert.NoError(t, err)
	assert.Positive(t, updates)
}
