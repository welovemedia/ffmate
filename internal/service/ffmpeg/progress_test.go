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

func TestParseFFmpegOutputSpacedFields(t *testing.T) {
	s := NewService()

	spaced := "frame=  123 fps= 25.0 q=28.0 size=     256KiB time=00:00:05.00 bitrate= 419.4kbits/s speed= 2.50x"
	p := s.parseFFmpegOutput(spaced, 10)
	if assert.NotNil(t, p) {
		assert.Equal(t, 123, p.Frame)
		assert.InDelta(t, 25.0, p.FPS, 0.001)
		assert.Equal(t, "419.4kbits/s", p.Bitrate)
		assert.InDelta(t, 5.0, p.Time, 0.001)
		assert.Equal(t, "2.50x", p.Speed)
	}

	unspacedFrame := "frame=12345 fps= 29.97 q=28.0 time=00:01:00.00 bitrate= 1200.0kbits/s speed= 1.50x"
	p = s.parseFFmpegOutput(unspacedFrame, 120)
	if assert.NotNil(t, p) {
		assert.Equal(t, 12345, p.Frame)
		assert.InDelta(t, 29.97, p.FPS, 0.001)
		assert.Equal(t, "1200.0kbits/s", p.Bitrate)
		assert.InDelta(t, 60.0, p.Time, 0.001)
		assert.Equal(t, "1.50x", p.Speed)
	}

	emptyVal := "foo= frame=  10 time=00:00:01.00 speed= 1.0x"
	p = s.parseFFmpegOutput(emptyVal, 10)
	if assert.NotNil(t, p) {
		assert.Equal(t, 10, p.Frame)
		assert.InDelta(t, 1.0, p.Time, 0.001)
		assert.Equal(t, "1.0x", p.Speed)
	}
}
