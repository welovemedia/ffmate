package dto

import "goyave.dev/goyave/v5/util/typeutil"

type MetricType string

const (
	MetricCounter   MetricType = "counter"
	MetricGauge     MetricType = "gauge"
	MetricHistogram MetricType = "histogram"
)

// MetricFn defines how the samples within a step are reduced to a single value
type MetricFn string

const (
	// MetricFnAvg is the time-weighted average of a gauge or the mean observation of a histogram
	MetricFnAvg  MetricFn = "avg"
	MetricFnMin  MetricFn = "min"
	MetricFnMax  MetricFn = "max"
	MetricFnLast MetricFn = "last"
	// MetricFnIncrease and MetricFnRate (per second) apply to counters and to the number of observations of a histogram
	MetricFnIncrease MetricFn = "increase"
	MetricFnRate     MetricFn = "rate"
	// percentiles of the observations of a histogram
	MetricFnP50 MetricFn = "p50"
	MetricFnP90 MetricFn = "p90"
	MetricFnP95 MetricFn = "p95"
	MetricFnP99 MetricFn = "p99"
)

// MetricAgg defines how multiple series are merged into one
type MetricAgg string

const (
	MetricAggSum MetricAgg = "sum"
	MetricAggAvg MetricAgg = "avg"
	MetricAggMin MetricAgg = "min"
	MetricAggMax MetricAgg = "max"
)

// Metric describes a recorded metric
type Metric struct {
	Name      string     `json:"name"`
	Type      MetricType `json:"type"`
	Help      string     `json:"help"`
	Labels    []string   `json:"labels"`
	Instances []string   `json:"instances"`
	Series    int        `json:"series"`
}

// MetricSeries is a single recorded time series
type MetricSeries struct {
	Labels   map[string]string `json:"labels"`
	Name     string            `json:"name"`
	Type     MetricType        `json:"type"`
	Instance string            `json:"instance"`
}

// MetricPoint is the value of the step ending at ts, null if nothing has been recorded
type MetricPoint struct {
	Value *float64 `json:"value"`
	TS    int64    `json:"ts"`
}

type MetricResultSeries struct {
	Labels map[string]string `json:"labels"`
	Points []MetricPoint     `json:"points"`
}

type MetricResult struct {
	Name   string               `json:"name"`
	Type   MetricType           `json:"type,omitempty"`
	Fn     MetricFn             `json:"fn,omitempty"`
	Agg    MetricAgg            `json:"agg"`
	Series []MetricResultSeries `json:"series"`
	From   int64                `json:"from"`
	To     int64                `json:"to"`
	Step   int64                `json:"step"` // seconds
}

type MetricsDeleted struct {
	Deleted int64 `json:"deleted"`
}

// OwlScrape is the outcome of a single scrape
type OwlScrape struct {
	Error    string `json:"error,omitempty"`
	TS       int64  `json:"ts"`
	Duration int64  `json:"duration"` // milliseconds
	Samples  int    `json:"samples"`  // samples read from /metrics
	Stored   int    `json:"stored"`   // samples that passed the thresholds and have been stored
}

type OwlStatus struct {
	LastScrape *OwlScrape `json:"lastScrape,omitempty"`
	Oldest     *int64     `json:"oldest,omitempty"`
	Newest     *int64     `json:"newest,omitempty"`
	Instance   string     `json:"instance"`
	Instances  []string   `json:"instances"`
	Interval   int64      `json:"interval"`  // seconds
	Heartbeat  int64      `json:"heartbeat"` // seconds
	Retention  int64      `json:"retention"` // seconds
	Threshold  float64    `json:"threshold"`
	MaxSeries  int        `json:"maxSeries"`
	Series     int64      `json:"series"`
	Samples    int64      `json:"samples"`
}

type MetricSeriesQuery struct {
	Name     typeutil.Undefined[string] `json:"name"`
	Instance typeutil.Undefined[string] `json:"instance"`
}

type MetricQuery struct {
	Name     string                        `json:"name"`
	Fn       typeutil.Undefined[MetricFn]  `json:"fn"`
	Agg      typeutil.Undefined[MetricAgg] `json:"agg"`
	By       typeutil.Undefined[string]    `json:"by"`
	Match    typeutil.Undefined[string]    `json:"match"`
	Instance typeutil.Undefined[string]    `json:"instance"`
	From     typeutil.Undefined[int64]     `json:"from"`
	To       typeutil.Undefined[int64]     `json:"to"`
	Step     typeutil.Undefined[int64]     `json:"step"`
	Limit    typeutil.Undefined[int]       `json:"limit"`
}

type MetricDelete struct {
	Name     typeutil.Undefined[string] `json:"name"`
	Instance typeutil.Undefined[string] `json:"instance"`
	Before   typeutil.Undefined[int64]  `json:"before"`
}
