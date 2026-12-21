package metrics

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"gorm.io/gorm"
)

/**
 * Capacity, read from the config at scrape time
 */

var (
	TasksMaxConcurrent = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "tasks_max_concurrent", Help: "Maximum number of tasks this instance processes concurrently",
	}, func() float64 { return float64(cfg.GetOrDefault("ffmate.maxConcurrentTasks", 0)) })

	FFmpegAvailable = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "ffmpeg_available", Help: "Whether the ffmpeg binary has been found (1) or not (0)",
	}, func() float64 { return boolFloat(cfg.GetOrDefault("ffmate.isFFmpeg", false)) })
)

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

/**
 * Setup
 */

var (
	version   atomic.Value // string
	setupMu   sync.Mutex
	dbStats   prometheus.Collector
	clusterDB atomic.Pointer[gorm.DB]
)

// Setup provides the version and database to the metrics that need them. It may be called again
// (e.g. by tests creating several servers), the latest database wins.
func Setup(db *gorm.DB, appVersion string) {
	version.Store(appVersion)

	setupMu.Lock()
	defer setupMu.Unlock()

	if dbStats != nil {
		Registry.Unregister(dbStats)
		dbStats = nil
	}
	if db == nil {
		clusterDB.Store(nil)
		return
	}
	clusterDB.Store(db)
	clusterState.reset()

	var sqlDB *sql.DB
	if d, err := db.DB(); err == nil {
		sqlDB = d
	}
	if sqlDB != nil {
		dbStats = collectors.NewDBStatsCollector(sqlDB, namespace)
		if err := Registry.Register(dbStats); err != nil {
			debug.Log.Error("failed to register database pool metrics: %v", err)
			dbStats = nil
		}
	}
}

/**
 * Instance info (ffmate_info)
 */

var infoDesc = prometheus.NewDesc(namespace+"_info", "Information about this ffmate instance (always 1)", []string{"version", "identifier", "cluster"}, nil)

type infoCollector struct{}

func (infoCollector) Describe(ch chan<- *prometheus.Desc) { ch <- infoDesc }

func (infoCollector) Collect(ch chan<- prometheus.Metric) {
	v, _ := version.Load().(string)
	ch <- prometheus.MustNewConstMetric(infoDesc, prometheus.GaugeValue, 1,
		v,
		cfg.GetOrDefault("ffmate.identifier", ""),
		cfg.GetOrDefault("ffmate.cluster", ""),
	)
}

/**
 * Cluster state (read from the database at scrape time)
 *
 * Every instance sharing a database reports the same values, so aggregate them with
 * max without(instance) (not sum) when scraping more than one instance.
 */

const (
	clusterStateTTL     = 10 * time.Second
	clusterStateTimeout = 5 * time.Second
	// clientOfflineAfter matches the threshold used to fail tasks of offline clients
	clientOfflineAfter = 60 * time.Second
	// clientStaleAfter is the time after which an instance that has not been seen is no longer reported as offline
	clientStaleAfter = 7 * 24 * time.Hour
)

var (
	clusterTasksDesc   = prometheus.NewDesc(namespace+"_cluster_tasks", "Number of tasks in the database by status (same value on every instance sharing the database)", []string{"status"}, nil)
	clusterClientsDesc = prometheus.NewDesc(namespace+"_cluster_clients", "Number of known clients (instances) by state: online, offline = not seen for 60s (crashed), stopped = stopped cleanly or not seen for 7 days", []string{"state"}, nil)
	clusterOldestDesc  = prometheus.NewDesc(namespace+"_cluster_oldest_queued_task_age_seconds", "Time the longest waiting task has been queued since it was last (re-)queued (0 if none is queued)", nil, nil)
	clusterErrorsDesc  = prometheus.NewDesc(namespace+"_cluster_state_errors_total", "Number of failed database queries for the cluster state metrics", nil, nil)
)

var taskStatuses = []dto.TaskStatus{dto.Queued, dto.PreProcessing, dto.Running, dto.PostProcessing, dto.DoneSuccessful, dto.DoneError, dto.DoneCanceled}

type clusterSnapshot struct {
	tasks          map[dto.TaskStatus]float64
	clientsOnline  float64
	clientsOffline float64
	clientsStopped float64
	oldestQueued   float64
}

type clusterStateCollector struct {
	mu       sync.Mutex
	cached   *clusterSnapshot
	cachedAt time.Time
	errors   atomic.Uint64
}

var clusterState = &clusterStateCollector{}

func (c *clusterStateCollector) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cached = nil
}

func (c *clusterStateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- clusterTasksDesc
	ch <- clusterClientsDesc
	ch <- clusterOldestDesc
	ch <- clusterErrorsDesc
}

func (c *clusterStateCollector) Collect(ch chan<- prometheus.Metric) {
	if snap := c.snapshot(); snap != nil {
		for _, status := range taskStatuses {
			ch <- prometheus.MustNewConstMetric(clusterTasksDesc, prometheus.GaugeValue, snap.tasks[status], string(status))
		}
		ch <- prometheus.MustNewConstMetric(clusterClientsDesc, prometheus.GaugeValue, snap.clientsOnline, "online")
		ch <- prometheus.MustNewConstMetric(clusterClientsDesc, prometheus.GaugeValue, snap.clientsOffline, "offline")
		ch <- prometheus.MustNewConstMetric(clusterClientsDesc, prometheus.GaugeValue, snap.clientsStopped, "stopped")
		ch <- prometheus.MustNewConstMetric(clusterOldestDesc, prometheus.GaugeValue, snap.oldestQueued)
	}
	ch <- prometheus.MustNewConstMetric(clusterErrorsDesc, prometheus.CounterValue, float64(c.errors.Load()))
}

// snapshot returns the cached cluster state, refreshing it at most every clusterStateTTL so frequent
// scrapes do not put load on the database. A failed refresh serves the previous state (if any).
func (c *clusterStateCollector) snapshot() *clusterSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cached != nil && time.Since(c.cachedAt) < clusterStateTTL {
		return c.cached
	}
	db := clusterDB.Load()
	if db == nil {
		return nil
	}

	snap, err := queryClusterState(db)
	if err != nil {
		c.errors.Add(1)
		debug.Log.Error("failed to query cluster state for metrics: %v", err)
		return c.cached
	}
	c.cached = snap
	c.cachedAt = time.Now()
	return snap
}

func queryClusterState(db *gorm.DB) (*clusterSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), clusterStateTimeout)
	defer cancel()
	tx := db.WithContext(ctx)

	snap := &clusterSnapshot{tasks: map[dto.TaskStatus]float64{}}

	var rows []struct {
		Status dto.TaskStatus
		Count  int64
	}
	if err := tx.Model(&model.Task{}).Select("status, COUNT(*) AS count").Group("status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		snap.tasks[r.Status] = float64(r.Count)
	}

	threshold := time.Now().Add(-clientOfflineAfter).UnixMilli()
	staleThreshold := time.Now().Add(-clientStaleAfter).UnixMilli()
	var online, stopped, total int64
	if err := tx.Model(&model.Client{}).Count(&total).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&model.Client{}).Where("last_seen >= ?", threshold).Count(&online).Error; err != nil {
		return nil, err
	}
	// a cleanly stopped instance, or one gone for long (renamed or removed), is not offline (crashed)
	if err := tx.Model(&model.Client{}).Where("last_seen < ? AND (stopped_at > 0 OR last_seen < ?)", threshold, staleThreshold).Count(&stopped).Error; err != nil {
		return nil, err
	}
	snap.clientsOnline = float64(online)
	snap.clientsStopped = float64(stopped)
	snap.clientsOffline = float64(total - online - stopped)

	// updated_at is the last write while queued (creation, retry or restart), so a requeued task does not
	// count its earlier processing as waiting time; created_at is the fallback (same as the queue wait histogram)
	var oldest sql.NullInt64
	if err := tx.Model(&model.Task{}).Where("status = ?", dto.Queued).
		Select("MIN(COALESCE(NULLIF(updated_at, 0), created_at))").Scan(&oldest).Error; err != nil {
		return nil, err
	}
	if oldest.Valid && oldest.Int64 > 0 {
		snap.oldestQueued = max(0, time.Since(time.UnixMilli(oldest.Int64)).Seconds())
	}

	return snap, nil
}

// StatusClass maps an http status code to its class label (2xx, 3xx, 4xx, 5xx)
func StatusClass(code int) string {
	if code < 100 || code > 599 {
		return "error"
	}
	return strconv.Itoa(code/100) + "xx"
}
