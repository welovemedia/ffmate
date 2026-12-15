package model

import (
	"encoding/json"

	"github.com/welovemedia/ffmate/v2/internal/dto"
)

// MetricSeries identifies a single time series: one metric of one instance with one set of labels
type MetricSeries struct {
	Instance string         `gorm:"uniqueIndex:idx_metric_series_identity,priority:1;not null"`
	Name     string         `gorm:"uniqueIndex:idx_metric_series_identity,priority:2;index;not null"`
	Labels   string         `gorm:"uniqueIndex:idx_metric_series_identity,priority:3;not null"` // json object with sorted keys
	Type     dto.MetricType `gorm:"not null"`
	Help     string
	ID       uint `gorm:"primaryKey"`
}

// LabelMap returns the decoded labels
func (m *MetricSeries) LabelMap() map[string]string {
	labels := map[string]string{}
	_ = json.Unmarshal([]byte(m.Labels), &labels)
	return labels
}

func (MetricSeries) TableName() string {
	return "metricSeries"
}

// MetricSample is the value of a series at a point in time. Samples are only written when a value changed
// (see service/owl), a value is valid until the next sample of its series.
type MetricSample struct {
	// Buckets holds the cumulative buckets of a histogram as json ([[upper bound, count], ...], without +Inf)
	Buckets  string
	SeriesID uint  `gorm:"primaryKey;autoIncrement:false"`
	TS       int64 `gorm:"primaryKey;autoIncrement:false;index"` // unix milliseconds
	// Value of a counter / gauge, or the sum of all observations of a histogram
	Value float64 `gorm:"type:double precision;not null"`
	// Count is the number of observations of a histogram
	Count float64 `gorm:"type:double precision;not null"`
}

func (MetricSample) TableName() string {
	return "metricSample"
}
