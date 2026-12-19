package task

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

func TestAddBatchUsesDistinctPresetsPerTask(t *testing.T) {
	svc, _, _, _ := newServiceWithWebhooks(t)

	presetA, err := svc.presetService.Add(&dto.NewPreset{
		Name:       "h264",
		Command:    "-i ${INPUT_FILE} -c:v libx264 ${OUTPUT_FILE}",
		OutputFile: "${INPUT_FILE_BASENAME}_h264.mp4",
	})
	require.NoError(t, err)

	presetB, err := svc.presetService.Add(&dto.NewPreset{
		Name:       "aac",
		Command:    "-i ${INPUT_FILE} -c:a aac ${OUTPUT_FILE}",
		OutputFile: "${INPUT_FILE_BASENAME}_aac.m4a",
	})
	require.NoError(t, err)

	batch, err := svc.AddBatch(&dto.NewBatch{
		Tasks: []*dto.NewTask{
			{Name: "t1", InputFile: "a.wav", Preset: presetA.UUID},
			{Name: "t2", InputFile: "b.wav", Preset: presetB.UUID},
			{Name: "t3", InputFile: "c.wav", Preset: presetA.UUID},
		},
	})
	require.NoError(t, err)
	require.Len(t, batch.Tasks, 3)

	assert.Equal(t, presetA.Command, batch.Tasks[0].Command.Raw)
	assert.Equal(t, presetA.OutputFile, batch.Tasks[0].OutputFile.Raw)
	assert.Equal(t, presetB.Command, batch.Tasks[1].Command.Raw)
	assert.Equal(t, presetB.OutputFile, batch.Tasks[1].OutputFile.Raw)
	assert.Equal(t, presetA.Command, batch.Tasks[2].Command.Raw)
	assert.Equal(t, presetA.OutputFile, batch.Tasks[2].OutputFile.Raw)
}
