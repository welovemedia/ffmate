// Package metrics holds all Prometheus metrics exposed on /metrics.
//
// Conventions:
//   - events that only ever go up are Counters (suffix _total)
//   - values that go up and down are Gauges
//   - durations / ratios are Histograms
//   - label values are always bounded (route templates, enums, exit codes), never ids, urls or paths
package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

const namespace = "ffmate"

// Registry is the registry exposed on /metrics. A dedicated registry (instead of the global default one)
// keeps third-party libraries from adding metrics implicitly.
var Registry = prometheus.NewRegistry()

// telemetryRegistry holds metrics that are only sent with telemetry and are not exposed on /metrics
var telemetryRegistry = prometheus.NewRegistry()

var (
	durationBuckets = []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200, 14400, 28800, 86400}
	waitBuckets     = []float64{0.5, 1, 2, 5, 10, 30, 60, 300, 600, 1800, 3600, 14400, 86400}
	scriptBuckets   = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 15, 30, 60, 300, 900, 3600}
	speedBuckets    = []float64{0.1, 0.25, 0.5, 1, 1.5, 2, 4, 8, 16, 32, 64, 128}
	webhookBuckets  = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	scanBuckets     = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5, 15, 60}
	queryBuckets    = []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}
	// 32 MiB .. 32 GiB
	memoryBuckets = prometheus.ExponentialBuckets(32<<20, 2, 11)
)

func counter(name, help string) prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help})
}

func counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help}, labels)
}

func gauge(name, help string) prometheus.Gauge {
	return prometheus.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help})
}

func gaugeVec(name, help string, labels ...string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help}, labels)
}

func histogram(name, help string, buckets []float64) prometheus.Histogram {
	return prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets})
}

func histogramVec(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
	return prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets}, labels)
}

/**
 * Resource lifecycle (API driven)
 */

var (
	BatchesCreated  = counter("batches_created_total", "Number of created batches")
	BatchesFinished = counter("batches_finished_total", "Number of finished batches (all tasks of the batch reached a final state)")
	BatchDuration   = histogram("batch_duration_seconds", "Time from the creation of a batch until its last task reached a final state", durationBuckets)

	TasksCreated   = counterVec("tasks_created_total", "Number of created tasks by source (api or watchfolder)", "source")
	TasksDeleted   = counter("tasks_deleted_total", "Number of deleted tasks")
	TasksUpdated   = counter("tasks_updated_total", "Number of task updates triggered by cleanup and retries")
	TasksCanceled  = counter("tasks_canceled_total", "Number of canceled tasks")
	TasksRestarted = counter("tasks_restarted_total", "Number of restarted tasks")

	PresetsCreated = counter("presets_created_total", "Number of created presets")
	PresetsUpdated = counter("presets_updated_total", "Number of updated presets")
	PresetsDeleted = counter("presets_deleted_total", "Number of deleted presets")

	WebhooksCreated = counter("webhooks_created_total", "Number of created webhooks")
	WebhooksUpdated = counter("webhooks_updated_total", "Number of updated webhooks")
	WebhooksDeleted = counter("webhooks_deleted_total", "Number of deleted webhooks")

	WatchfoldersCreated = counter("watchfolders_created_total", "Number of created watchfolders")
	WatchfoldersUpdated = counter("watchfolders_updated_total", "Number of updated watchfolders")
	WatchfoldersDeleted = counter("watchfolders_deleted_total", "Number of deleted watchfolders")
)

/**
 * Task outcomes
 */

// Task results (label "result")
const (
	ResultSuccess  = "success"
	ResultError    = "error"
	ResultCanceled = "canceled"
)

// Task failure stages (label "stage")
const (
	StagePreProcessing  = "pre_processing"
	StageSetup          = "setup"
	StageFFmpeg         = "ffmpeg"
	StagePostProcessing = "post_processing"
	// StageInterrupted is used for tasks failed because their client crashed or went offline
	StageInterrupted = "interrupted"
)

// Task sources (label "source")
const (
	SourceAPI         = "api"
	SourceWatchfolder = "watchfolder"
)

// Source returns the bounded "source" label value of a task source; unknown or empty sources count as api
func Source(source string) string {
	if source == SourceWatchfolder {
		return SourceWatchfolder
	}
	return SourceAPI
}

var (
	TasksFinished = counterVec("tasks_finished_total", "Number of tasks that reached a final state by result and source (api or watchfolder), counted by the instance that set it", "result", "source")
	TasksFailed   = counterVec("tasks_failed_total", "Number of failed tasks by the stage they failed in", "stage")
	TasksRetried  = counter("tasks_retried_total", "Number of automatic task retries")
)

/**
 * Capacity (this instance)
 */

// TasksRunning is the number of tasks processed by this instance; see collectors.go for the
// config based capacity gauges (tasks_max_concurrent, ffmpeg_available)
var TasksRunning = gauge("tasks_running", "Number of tasks currently processed by this instance")

/**
 * Task durations and encode speed
 */

var (
	TaskDuration  = histogramVec("task_duration_seconds", "Processing time of a task from start until its final state, by result", durationBuckets, "result")
	TaskQueueWait = histogram("task_queue_wait_seconds", "Time a task waited in the queue before this instance started processing it", waitBuckets)

	FFmpegSpeed        = histogram("ffmpeg_speed_ratio", "Average encode speed of a finished ffmpeg command (media time / wall time, 1 = realtime)", speedBuckets)
	FFmpegMediaSeconds = counter("ffmpeg_media_seconds_total", "Seconds of media processed by ffmpeg")
	FFmpegWallSeconds  = counter("ffmpeg_wall_seconds_total", "Wall clock seconds spent running ffmpeg")

	InputBytes  = counter("input_bytes_total", "Size of the input files of successful tasks (local files only)")
	OutputBytes = counter("output_bytes_total", "Size of the output files of successful tasks (local files only)")

	FFmpegExitCodes  = counterVec("ffmpeg_exit_codes_total", "Exit codes of ffmpeg commands (-1 = could not be started or killed, canceled = canceled task)", "code")
	FFmpegCPUSeconds = counter("ffmpeg_cpu_seconds_total", "CPU time (user + system) used by ffmpeg processes")
	FFmpegMaxRSS     = histogram("ffmpeg_max_rss_bytes", "Peak resident memory of an ffmpeg process (not available on windows)", memoryBuckets)
)

// ExitCodeCanceled is the "code" label of a command stopped because its task has been canceled
const ExitCodeCanceled = "canceled"

/**
 * Pre- and post-processing
 */

// Processing stages (label "stage")
const (
	ProcessingPre  = "pre"
	ProcessingPost = "post"
)

var (
	ProcessingRuns      = counterVec("processing_runs_total", "Number of pre- / post-processing runs by result", "stage", "result")
	ProcessingDuration  = histogramVec("processing_duration_seconds", "Duration of pre- / post-processing runs", scriptBuckets, "stage")
	ProcessingExitCodes = counterVec("processing_script_exit_codes_total", "Exit codes of pre- / post-processing scripts (-1 = could not be started / killed)", "stage", "code")
)

/**
 * Webhooks
 */

// Webhook kinds (label "kind")
const (
	WebhookGlobal = "global"
	WebhookDirect = "direct"
)

var (
	WebhooksFired      = counterVec("webhooks_fired_total", "Number of fired webhooks (deliveries started) by kind", "kind")
	WebhookAttempts    = counterVec("webhook_delivery_attempts_total", "Number of webhook delivery attempts by response status class (2xx, 3xx, 4xx, 5xx or error)", "status")
	WebhookDeliveries  = counterVec("webhook_deliveries_total", "Number of finished webhook deliveries by event and result (success or failed after all retries)", "event", "result")
	WebhookAttemptTime = histogram("webhook_delivery_attempt_duration_seconds", "Duration of a single webhook delivery attempt", webhookBuckets)
)

/**
 * Watchfolders
 */

// The "watchfolder" label is the watchfolder's name: a small set chosen by the user (never its uuid or path).
var (
	WatchfolderScans        = counterVec("watchfolder_scans_total", "Number of watchfolder scans by watchfolder and result", "watchfolder", "result")
	WatchfolderScanDuration = histogramVec("watchfolder_scan_duration_seconds", "Duration of a watchfolder scan", scanBuckets, "watchfolder")
	WatchfolderFilesQueued  = counterVec("watchfolder_files_queued_total", "Number of files picked up by watchfolders (tasks created)", "watchfolder")
	WatchfolderFilesPending = gaugeVec("watchfolder_files_pending", "Number of files seen by a watchfolder that wait for their growth checks", "watchfolder")
)

// DeleteWatchfolder removes all series of a watchfolder (after it has been deleted or renamed)
func DeleteWatchfolder(name string) {
	labels := prometheus.Labels{"watchfolder": name}
	WatchfolderScans.DeletePartialMatch(labels)
	WatchfolderScanDuration.DeletePartialMatch(labels)
	WatchfolderFilesQueued.DeletePartialMatch(labels)
	WatchfolderFilesPending.DeletePartialMatch(labels)
}

/**
 * Websocket and cluster messaging
 */

var (
	WebsocketConnections = gauge("websocket_connections", "Number of currently open websocket connections")
	WebsocketConnects    = counter("websocket_connects_total", "Number of websocket connections opened")
	WebsocketDisconnects = counter("websocket_disconnects_total", "Number of websocket connections closed")
	WebsocketMessages    = counter("websocket_messages_sent_total", "Number of messages sent to websocket connections")
	WebsocketDropped     = counterVec("websocket_broadcasts_dropped_total", "Number of broadcasts dropped because a queue was full", "queue")

	ClusterNotifySent     = counter("cluster_notifications_sent_total", "Number of cluster notifications sent (pg_notify)")
	ClusterNotifyReceived = counter("cluster_notifications_received_total", "Number of cluster notifications received from other instances")
	ClusterNotifyErrors   = counterVec("cluster_notification_errors_total", "Number of failed cluster notifications by step", "step")
	ClusterNotifyBytes    = counterVec("cluster_notification_bytes_total", "Size of cluster notifications (compressed and encoded) by direction", "direction")
	ClusterListenerEvents = counterVec("cluster_listener_events_total", "Number of LISTEN connection events (connected, disconnected, reconnected, connection_attempt_failed)", "event")
)

/**
 * Database
 */

// Database queries (label "query")
const (
	QueryQueuePoll    = "queue_poll"
	QueryClusterState = "cluster_state"
	QueryCleanup      = "cleanup"
)

var DBQueryDuration = histogramVec("db_query_duration_seconds", "Duration of selected database queries: queue_poll (next queued tasks), cluster_state (metrics), cleanup (tasks of crashed instances)", queryBuckets, "query")

// ObserveQuery records the duration of a database query since start; use it with defer
func ObserveQuery(query string, start time.Time) {
	DBQueryDuration.WithLabelValues(query).Observe(time.Since(start).Seconds())
}

/**
 * HTTP
 */

var (
	HTTPRequestDuration  = histogramVec("http_request_duration_seconds", "Duration of HTTP requests by method, route template and status code", prometheus.DefBuckets, "method", "route", "code")
	HTTPRequestsInFlight = gauge("http_requests_in_flight", "Number of HTTP requests currently being served")
)

/**
 * Telemetry only (not exposed on /metrics)
 */

// Umami counts UI analytics events; labels are not bounded, so it is only sent with telemetry
var Umami = counterVec("umami_total", "Number of requests coming from umami", "url", "screen", "language")

// PresetsGlobal counts presets created or updated from a global preset; the name is free text sent by
// API clients (not bounded), so it is only sent with telemetry
var PresetsGlobal = counterVec("presets_global_total", "Number of presets created or updated from a global preset", "name")

// Legacy telemetry series. They keep the label shape and semantics of the historic telemetry payload
// (see telemetry.go), which differ from the Prometheus metrics replacing them on /metrics.
var (
	// LegacyRestAPI counts /api/* requests passing auth by method and route template ("rest.api")
	LegacyRestAPI = counterVec("legacy_rest_api_total", "Number of requests against the RestAPI", "method", "path")
	// LegacyPreProcessing / LegacyPostProcessing count processing runs by whether sidecarPath / scriptPath
	// are set but empty ("task.preProcessing" / "task.postProcessing")
	LegacyPreProcessing  = counterVec("legacy_task_pre_processing_total", "Number of preProcessing", "sidecarPath", "scriptPath")
	LegacyPostProcessing = counterVec("legacy_task_post_processing_total", "Number of postProcessing", "sidecarPath", "scriptPath")
)

// exposed lists every collector registered on Registry (also used by tests)
var exposed = []prometheus.Collector{
	BatchesCreated, BatchesFinished, BatchDuration,
	TasksCreated, TasksDeleted, TasksUpdated, TasksCanceled, TasksRestarted,
	PresetsCreated, PresetsUpdated, PresetsDeleted,
	WebhooksCreated, WebhooksUpdated, WebhooksDeleted,
	WatchfoldersCreated, WatchfoldersUpdated, WatchfoldersDeleted,

	TasksFinished, TasksFailed, TasksRetried,
	TasksRunning, TasksMaxConcurrent, FFmpegAvailable,
	TaskDuration, TaskQueueWait, FFmpegSpeed, FFmpegMediaSeconds, FFmpegWallSeconds,
	FFmpegExitCodes, FFmpegCPUSeconds, FFmpegMaxRSS, InputBytes, OutputBytes,
	ProcessingRuns, ProcessingDuration, ProcessingExitCodes,
	WebhooksFired, WebhookAttempts, WebhookDeliveries, WebhookAttemptTime,
	WatchfolderScans, WatchfolderScanDuration, WatchfolderFilesQueued, WatchfolderFilesPending,
	WebsocketConnections, WebsocketConnects, WebsocketDisconnects, WebsocketMessages, WebsocketDropped,
	ClusterNotifySent, ClusterNotifyReceived, ClusterNotifyErrors, ClusterNotifyBytes, ClusterListenerEvents,
	HTTPRequestDuration, HTTPRequestsInFlight,

	infoCollector{},
	instanceLabelsCollector{},
	DBQueryDuration,
	clusterState,
}

func init() {
	initZero()
	Registry.MustRegister(exposed...)
	Registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		collectors.NewBuildInfoCollector(),
	)
	telemetryRegistry.MustRegister(Umami, PresetsGlobal, LegacyRestAPI, LegacyPreProcessing, LegacyPostProcessing)
}
