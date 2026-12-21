package metrics

// Known label values of the labelled metrics. Series are created with 0 at startup (initZero), so
// dashboards show 0 instead of "No data" and Prometheus' increase() / rate() count the first increment
// of a series. Labels with open sets (exit codes, webhook events, routes, names) are left out.
var (
	taskResults      = []string{ResultSuccess, ResultError, ResultCanceled}
	taskSources      = []string{SourceAPI, SourceWatchfolder}
	failureStages    = []string{StagePreProcessing, StageSetup, StageFFmpeg, StagePostProcessing, StageInterrupted}
	processingStages = []string{ProcessingPre, ProcessingPost}
	processingResult = []string{ResultSuccess, ResultError}
	statusClasses    = []string{"2xx", "3xx", "4xx", "5xx", "error"}
	broadcastQueues  = []string{"local", "cluster"}
	directions       = []string{"sent", "received"}
	notifySteps      = []string{"decode", "decompress", "parse", "marshal", "compress", "send"}
	listenerEvents   = []string{"connected", "disconnected", "reconnected", "connection_attempt_failed"}
	queries          = []string{QueryQueuePoll, QueryClusterState, QueryCleanup}
	webhookKinds     = []string{WebhookGlobal, WebhookDirect}
)

func initZero() {
	for _, source := range taskSources {
		TasksCreated.WithLabelValues(source)
		for _, result := range taskResults {
			TasksFinished.WithLabelValues(result, source)
		}
	}
	for _, result := range taskResults {
		TaskDuration.WithLabelValues(result)
	}
	for _, stage := range failureStages {
		TasksFailed.WithLabelValues(stage)
	}
	for _, stage := range processingStages {
		ProcessingDuration.WithLabelValues(stage)
		for _, result := range processingResult {
			ProcessingRuns.WithLabelValues(stage, result)
		}
	}
	for _, status := range statusClasses {
		WebhookAttempts.WithLabelValues(status)
	}
	for _, kind := range webhookKinds {
		WebhooksFired.WithLabelValues(kind)
	}
	for _, queue := range broadcastQueues {
		WebsocketDropped.WithLabelValues(queue)
	}
	for _, direction := range directions {
		ClusterNotifyBytes.WithLabelValues(direction)
	}
	for _, step := range notifySteps {
		ClusterNotifyErrors.WithLabelValues(step)
	}
	for _, event := range listenerEvents {
		ClusterListenerEvents.WithLabelValues(event)
	}
	for _, query := range queries {
		DBQueryDuration.WithLabelValues(query)
	}
}

// InitWatchfolder creates the series of a watchfolder with 0 (see initZero)
func InitWatchfolder(name string) {
	for _, result := range []string{ResultSuccess, ResultError} {
		WatchfolderScans.WithLabelValues(name, result)
	}
	WatchfolderScanDuration.WithLabelValues(name)
	WatchfolderFilesQueued.WithLabelValues(name)
	WatchfolderFilesPending.WithLabelValues(name)
}
