// Package owl records the metrics exposed on /metrics in the database, so they can be charted without an
// external Prometheus. It scrapes this instance periodically and only stores samples passing the thresholds
// defined in [Options]. In a cluster every instance records its own metrics into the shared database.
package owl

import (
	"context"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/service"
)

type Repository interface {
	Series(name string, instance string) ([]model.MetricSeries, error)
	Instances() ([]string, error)
	Save(newSeries []*model.MetricSeries, samples func() []model.MetricSample) error
	Samples(seriesIDs []uint, from int64, to int64) (map[uint][]model.MetricSample, error)
	DeleteSamples(before int64, name string, instance string) (int64, error)
	DeleteOrphans(self string, offlineSince int64) error
	Stats() (*repository.MetricStats, error)
}

// Options define what is stored and for how long
type Options struct {
	// Interval between two scrapes
	Interval time.Duration
	// Heartbeat is the maximum time between two samples of a series: an unchanged value is stored again after
	// that time. It tells an unchanged value from a missing one.
	Heartbeat time.Duration
	// Retention is the maximum age of a sample
	Retention time.Duration
	// Threshold is the minimum relative change of a continuous gauge (bytes, seconds) to be stored.
	// Counters, histograms and all other gauges are stored on every change.
	Threshold float64
	// MaxSeries limits the number of series recorded by this instance
	MaxSeries int
}

var DefaultOptions = Options{
	Interval:  10 * time.Second,
	Heartbeat: 5 * time.Minute,
	Retention: 7 * 24 * time.Hour,
	Threshold: 0.01,
	MaxSeries: 5000,
}

const (
	cleanupInterval = time.Hour
	// instances not seen for this time are considered gone, see repository.Metric.DeleteOrphans
	instanceOfflineAfter = time.Hour
)

// seriesState is the last stored sample of a series
type seriesState struct {
	series   *model.MetricSeries
	value    float64
	count    float64
	storedAt int64 // 0 = nothing stored yet by this process
}

type Service struct {
	repository Repository
	client     *http.Client
	instance   string
	target     Target
	options    Options

	mu           sync.Mutex
	states       map[string]*seriesState
	lastScrape   *dto.OwlScrape
	baseline     int64 // time of the last successful scrape, initially the start of this process
	limitReached bool

	cancel context.CancelFunc
	done   chan struct{}
}

func NewService(repository Repository, instance string, target Target, options Options) *Service {
	return &Service{
		repository: repository,
		client:     newHTTPClient(),
		instance:   instance,
		target:     target,
		options:    options,
		baseline:   time.Now().UnixMilli(),
	}
}

// Start scrapes and cleans up periodically until Stop is called
func (s *Service) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})

	go func() {
		defer close(s.done)
		scrapeTicker := time.NewTicker(s.options.Interval)
		defer scrapeTicker.Stop()
		cleanupTicker := time.NewTicker(cleanupInterval)
		defer cleanupTicker.Stop()

		s.cleanup()
		s.Scrape(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-scrapeTicker.C:
				s.Scrape(ctx)
			case <-cleanupTicker.C:
				s.cleanup()
			}
		}
	}()
	debug.Owl.Info("recording metrics of %s every %s (retention: %s)", s.target.URL, s.options.Interval, s.options.Retention)
}

// Stop ends the recording and waits for a running scrape to finish
func (s *Service) Stop() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	<-s.done
}

// Scrape reads the metrics once and stores all samples passing the thresholds
func (s *Service) Scrape(ctx context.Context) {
	start := time.Now()
	samples, err := scrape(ctx, s.client, s.target)
	now := time.Now()
	stored := 0
	if err == nil {
		stored, err = s.ingest(samples, now.UnixMilli())
	}
	if err != nil && ctx.Err() != nil {
		return // interrupted by shutdown
	}

	result := &dto.OwlScrape{TS: now.UnixMilli(), Duration: time.Since(start).Milliseconds(), Samples: len(samples), Stored: stored}
	if err != nil {
		result.Error = err.Error()
		debug.Owl.Error("failed to record metrics: %v", err)
	} else {
		debug.Owl.Debug("recorded metrics (samples: %d, stored: %d)", len(samples), stored)
	}

	s.mu.Lock()
	s.lastScrape = result
	s.mu.Unlock()
}

// pending is a sample to be stored along with the state it results in
type pending struct {
	state  *seriesState
	sample *sample
	isNew  bool
}

// ingest stores all samples passing the thresholds. The state is only updated if all of them have been stored,
// so a failed write is made up for by the next scrape.
func (s *Service) ingest(samples []sample, now int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.loadStates(); err != nil {
		return 0, err
	}

	var changes []pending
	var newSeries []*model.MetricSeries
	for i := range samples {
		smp := &samples[i]
		state, known := s.states[smp.key()]
		if !known {
			if len(s.states)+len(newSeries) >= s.options.MaxSeries {
				s.warnLimit()
				continue
			}
			state = &seriesState{series: &model.MetricSeries{Instance: s.instance, Name: smp.name, Labels: smp.labels, Type: smp.typ, Help: smp.help}}
			newSeries = append(newSeries, state.series)
		}
		if s.passes(state, smp, now) {
			changes = append(changes, pending{state: state, sample: smp, isNew: !known})
		}
	}

	if len(changes) > 0 {
		if err := s.repository.Save(newSeries, func() []model.MetricSample { return s.rows(changes, now) }); err != nil {
			return 0, err
		}
	}

	for _, c := range changes {
		if c.isNew {
			s.states[c.sample.key()] = c.state
		}
		c.state.value, c.state.count, c.state.storedAt = c.sample.value, c.sample.count, now
	}
	s.baseline = now
	return len(changes), nil
}

// rows converts changes to samples. Counters and histograms start at 0 with the process, or with the first use of
// a label value. They are not exposed before, so that 0 is added: otherwise the first increase would be lost, and a
// restart would go unnoticed if the counter exceeds its former value by the time of the first scrape.
func (s *Service) rows(changes []pending, now int64) []model.MetricSample {
	rows := make([]model.MetricSample, 0, len(changes))
	for _, c := range changes {
		id := c.state.series.ID
		if c.state.storedAt == 0 && c.sample.cumulative() && c.sample.value+c.sample.count > 0 && s.baseline < now {
			zero := model.MetricSample{SeriesID: id, TS: s.baseline}
			if c.sample.typ == dto.MetricHistogram {
				zero.Buckets = "[]"
			}
			rows = append(rows, zero)
		}
		rows = append(rows, model.MetricSample{SeriesID: id, TS: now, Value: c.sample.value, Count: c.sample.count, Buckets: c.sample.buckets})
	}
	return rows
}

// passes reports whether a sample has to be stored
func (s *Service) passes(state *seriesState, smp *sample, now int64) bool {
	if state.storedAt == 0 || now-state.storedAt >= s.options.Heartbeat.Milliseconds() {
		return true
	}
	if smp.typ == dto.MetricHistogram {
		return smp.count != state.count
	}
	if smp.typ == dto.MetricGauge && isContinuous(smp.name) {
		return math.Abs(smp.value-state.value) > s.options.Threshold*math.Abs(state.value)
	}
	return smp.value != state.value
}

// isContinuous reports whether a gauge fluctuates permanently without being of interest (in contrast to amounts
// and states like the number of running tasks)
func isContinuous(name string) bool {
	return strings.HasSuffix(name, "_bytes") || strings.HasSuffix(name, "_seconds")
}

// loadStates loads the series recorded by former runs of this instance
func (s *Service) loadStates() error {
	if s.states != nil {
		return nil
	}
	series, err := s.repository.Series("", s.instance)
	if err != nil {
		return err
	}
	s.states = make(map[string]*seriesState, len(series))
	for i := range series {
		s.states[series[i].Name+series[i].Labels] = &seriesState{series: &series[i]}
	}
	return nil
}

func (s *Service) warnLimit() {
	if !s.limitReached {
		s.limitReached = true
		debug.Owl.Warn("limit of %d metric series reached, new series are not recorded", s.options.MaxSeries)
	}
}

func (s *Service) cleanup() {
	now := time.Now()
	deleted, err := s.repository.DeleteSamples(now.Add(-s.options.Retention).UnixMilli(), "", "")
	if err != nil {
		debug.Owl.Error("failed to delete expired metrics: %v", err)
		return
	}
	if err := s.repository.DeleteOrphans(s.instance, now.Add(-instanceOfflineAfter).UnixMilli()); err != nil {
		debug.Owl.Error("failed to delete orphaned metric series: %v", err)
		return
	}
	debug.Owl.Debug("deleted expired metrics (samples: %d)", deleted)
}

// Status returns the thresholds, the outcome of the last scrape and the amount of recorded metrics
func (s *Service) Status() (*dto.OwlStatus, error) {
	stats, err := s.repository.Stats()
	if err != nil {
		return nil, err
	}
	instances, err := s.repository.Instances()
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return &dto.OwlStatus{
		Instance:   s.instance,
		Instances:  instances,
		Interval:   int64(s.options.Interval.Seconds()),
		Heartbeat:  int64(s.options.Heartbeat.Seconds()),
		Retention:  int64(s.options.Retention.Seconds()),
		Threshold:  s.options.Threshold,
		MaxSeries:  s.options.MaxSeries,
		LastScrape: s.lastScrape,
		Series:     stats.Series,
		Samples:    stats.Samples,
		Oldest:     stats.Oldest,
		Newest:     stats.Newest,
	}, nil
}

// Delete deletes recorded samples older than before, optionally limited to a metric and / or instance
func (s *Service) Delete(before int64, name string, instance string) (int64, error) {
	return s.repository.DeleteSamples(before, name, instance)
}

func (s *Service) Name() string {
	return service.Owl
}
