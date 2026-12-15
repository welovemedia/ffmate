package repository

import (
	"database/sql"
	"slices"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// metricBatchSize stays below the bind variable limits of sqlite and postgres
const metricBatchSize = 500

type Metric struct {
	DB *gorm.DB
}

// MetricStats summarizes the recorded metrics
type MetricStats struct {
	Oldest  *int64
	Newest  *int64
	Series  int64
	Samples int64
}

func (r *Metric) Setup() (*Metric, error) {
	return r, r.DB.AutoMigrate(&model.MetricSeries{}, &model.MetricSample{})
}

// Series returns all series, optionally filtered by name and / or instance
func (r *Metric) Series(name string, instance string) ([]model.MetricSeries, error) {
	tx := r.DB.Order("name, instance, labels")
	if name != "" {
		tx = tx.Where("name = ?", name)
	}
	if instance != "" {
		tx = tx.Where("instance = ?", instance)
	}
	var series []model.MetricSeries
	err := tx.Find(&series).Error
	return series, err
}

// Instances returns the identifiers of all instances with recorded metrics
func (r *Metric) Instances() ([]string, error) {
	instances := []string{}
	err := r.DB.Model(&model.MetricSeries{}).Distinct("instance").Order("instance").Pluck("instance", &instances).Error
	return instances, err
}

// Save creates new series and stores samples atomically. The samples are requested after the series have been
// created, so they can refer to their ids.
func (r *Metric) Save(newSeries []*model.MetricSeries, samples func() []model.MetricSample) error {
	return r.DB.Transaction(func(tx *gorm.DB) error {
		if len(newSeries) > 0 {
			if err := tx.CreateInBatches(newSeries, metricBatchSize).Error; err != nil {
				return err
			}
		}
		rows := samples()
		if len(rows) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, metricBatchSize).Error
	})
}

// Samples returns the samples of the given series within [from, to], keyed by series and ordered by time
func (r *Metric) Samples(seriesIDs []uint, from int64, to int64) (map[uint][]model.MetricSample, error) {
	result := make(map[uint][]model.MetricSample, len(seriesIDs))
	for ids := range slices.Chunk(seriesIDs, metricBatchSize) {
		var rows []model.MetricSample
		if err := r.DB.Where("series_id IN ? AND ts BETWEEN ? AND ?", ids, from, to).Order("series_id, ts").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[row.SeriesID] = append(result[row.SeriesID], row)
		}
	}
	return result, nil
}

// DeleteSamples deletes all samples older than before, optionally filtered by name and / or instance
func (r *Metric) DeleteSamples(before int64, name string, instance string) (int64, error) {
	tx := r.DB.Where("ts < ?", before)
	if name != "" || instance != "" {
		series := r.DB.Model(&model.MetricSeries{}).Select("id")
		if name != "" {
			series = series.Where("name = ?", name)
		}
		if instance != "" {
			series = series.Where("instance = ?", instance)
		}
		tx = tx.Where("series_id IN (?)", series)
	}
	res := tx.Delete(&model.MetricSample{})
	return res.RowsAffected, res.Error
}

// DeleteOrphans deletes series without samples of instances not seen since offlineSince. Running instances are
// left alone (including self), as they keep the ids of their series in memory.
func (r *Metric) DeleteOrphans(self string, offlineSince int64) error {
	online := r.DB.Model(&model.Client{}).Select("identifier").Where("last_seen >= ?", offlineSince)
	samples := r.DB.Model(&model.MetricSample{}).Select("1").Where("? = ?",
		clause.Column{Table: model.MetricSample{}.TableName(), Name: "series_id"},
		clause.Column{Table: model.MetricSeries{}.TableName(), Name: "id"})
	return r.DB.
		Where("instance <> ? AND instance NOT IN (?) AND NOT EXISTS (?)", self, online, samples).
		Delete(&model.MetricSeries{}).Error
}

// Stats returns the amount and time range of the recorded metrics
func (r *Metric) Stats() (*MetricStats, error) {
	stats := &MetricStats{}
	if err := r.DB.Model(&model.MetricSeries{}).Count(&stats.Series).Error; err != nil {
		return nil, err
	}
	var row struct {
		Oldest  sql.NullInt64
		Newest  sql.NullInt64
		Samples int64
	}
	if err := r.DB.Model(&model.MetricSample{}).Select("COUNT(*) AS samples, MIN(ts) AS oldest, MAX(ts) AS newest").Scan(&row).Error; err != nil {
		return nil, err
	}
	stats.Samples = row.Samples
	if row.Oldest.Valid && row.Newest.Valid {
		stats.Oldest, stats.Newest = &row.Oldest.Int64, &row.Newest.Int64
	}
	return stats, nil
}
