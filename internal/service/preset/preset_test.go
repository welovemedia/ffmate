package preset

import (
	"errors"
	"testing"

	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
)

type failingPresetRepo struct {
	existing *model.Preset
	saveErr  error
}

func (r *failingPresetRepo) List(int, int) (*[]model.Preset, int64, error) {
	return nil, 0, nil
}

func (r *failingPresetRepo) Save(*model.Preset) (*model.Preset, error) {
	return nil, r.saveErr
}

func (r *failingPresetRepo) First(string) (*model.Preset, error) {
	return r.existing, nil
}

func (r *failingPresetRepo) Delete(*model.Preset) error {
	return nil
}

func (r *failingPresetRepo) Count() (int64, error) {
	return 0, nil
}

func TestAddDoesNotReportOrPanicWhenSaveFails(t *testing.T) {
	saveErr := errors.New("save failed")
	svc := NewService(&failingPresetRepo{saveErr: saveErr}, nil, nil)
	created := promtest.ToFloat64(metrics.PresetsCreated)

	p, err := svc.Add(&dto.NewPreset{
		Name:    "test",
		Command: "-i ${INPUT_FILE} ${OUTPUT_FILE}",
	})
	require.ErrorIs(t, err, saveErr)
	assert.Nil(t, p)
	assert.InDelta(t, created, promtest.ToFloat64(metrics.PresetsCreated), 0)
}

func TestUpdateDoesNotPanicWhenSaveReturnsNilAndError(t *testing.T) {
	saveErr := errors.New("save failed")
	svc := NewService(&failingPresetRepo{
		existing: &model.Preset{UUID: "preset-1", Name: "old"},
		saveErr:  saveErr,
	}, nil, nil)

	p, err := svc.Update("preset-1", &dto.NewPreset{
		Name:    "updated",
		Command: "-i ${INPUT_FILE} ${OUTPUT_FILE}",
	})
	require.ErrorIs(t, err, saveErr)
	assert.Nil(t, p)
}
