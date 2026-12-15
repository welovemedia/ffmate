package owl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	prom "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	prommodel "github.com/prometheus/common/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

// metricsRoute is the scraped endpoint. Its own http metrics are not recorded, otherwise every scrape would
// change (and therefore store) them.
const metricsRoute = "/metrics"

// Target is the metrics endpoint to scrape
type Target struct {
	URL      string
	Username string
	Password string
}

// LocalTarget returns the target to scrape the instance listening on the given host and port
func LocalTarget(host string, port int, username string, password string) Target {
	// a wildcard address can be listened on, but not reliably connected to
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::", "[::]":
		host = "::1"
	}
	return Target{
		URL:      "http://" + net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port)) + metricsRoute,
		Username: username,
		Password: password,
	}
}

// sample is a single parsed value
type sample struct {
	name    string
	help    string
	labels  string // json object with sorted keys
	buckets string // see model.MetricSample
	typ     dto.MetricType
	value   float64
	count   float64
}

func (s *sample) key() string {
	return s.name + s.labels
}

// cumulative reports whether the value only ever increases (and starts at 0 with the process)
func (s *sample) cumulative() bool {
	return s.typ != dto.MetricGauge
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: scrapeTimeout,
		Transport: &http.Transport{
			// never send the (authenticated) request through a proxy
			Proxy: nil,
			// the target is local, compressing the response only costs cpu time
			DisableCompression: true,
		},
	}
}

func scrape(ctx context.Context, client *http.Client, target Target) ([]sample, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", string(expfmt.NewFormat(expfmt.TypeTextPlain)))
	req.Header.Set("User-Agent", "ffmate-owl")
	if target.Username != "" || target.Password != "" {
		req.SetBasicAuth(target.Username, target.Password)
	}

	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() // nolint:errcheck
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d from %s", res.StatusCode, target.URL)
	}
	return parse(res.Body)
}

// parse reads metrics in the prometheus text format
func parse(r io.Reader) ([]sample, error) {
	parser := expfmt.NewTextParser(prommodel.UTF8Validation)
	families, err := parser.TextToMetricFamilies(r)
	if err != nil {
		return nil, fmt.Errorf("failed to parse metrics: %w", err)
	}

	var samples []sample
	for name, family := range families {
		if !isRecorded(name) {
			continue
		}
		for _, metric := range family.GetMetric() {
			s, ok := toSample(family, metric)
			if ok {
				samples = append(samples, s)
			}
		}
	}
	return samples, nil
}

// isRecorded limits the go runtime metrics to the useful ones
func isRecorded(name string) bool {
	switch name {
	case "go_goroutines", "go_memstats_alloc_bytes":
		return true
	}
	return strings.HasPrefix(name, "ffmate_") || strings.HasPrefix(name, "process_")
}

func toSample(family *prom.MetricFamily, metric *prom.Metric) (sample, bool) {
	labels := make(map[string]string, len(metric.GetLabel()))
	for _, l := range metric.GetLabel() {
		labels[l.GetName()] = l.GetValue()
	}
	if labels["route"] == metricsRoute {
		return sample{}, false
	}
	encoded, err := json.Marshal(labels) // sorts the keys
	if err != nil {
		return sample{}, false
	}

	s := sample{name: family.GetName(), help: family.GetHelp(), labels: string(encoded)}
	switch family.GetType() {
	case prom.MetricType_COUNTER:
		s.typ, s.value = dto.MetricCounter, metric.GetCounter().GetValue()
	case prom.MetricType_GAUGE:
		s.typ, s.value = dto.MetricGauge, metric.GetGauge().GetValue()
	case prom.MetricType_UNTYPED:
		s.typ, s.value = dto.MetricGauge, metric.GetUntyped().GetValue()
	case prom.MetricType_HISTOGRAM:
		h := metric.GetHistogram()
		s.typ, s.value, s.count = dto.MetricHistogram, h.GetSampleSum(), float64(h.GetSampleCount())
		buckets := make([][2]float64, 0, len(h.GetBucket()))
		for _, b := range h.GetBucket() {
			if !math.IsInf(b.GetUpperBound(), 1) {
				buckets = append(buckets, [2]float64{b.GetUpperBound(), float64(b.GetCumulativeCount())})
			}
		}
		b, err := json.Marshal(buckets)
		if err != nil {
			return sample{}, false
		}
		s.buckets = string(b)
	default: // summaries cannot be aggregated
		return sample{}, false
	}

	// not a number / infinite values can neither be stored by sqlite nor encoded as json
	if math.IsNaN(s.value) || math.IsInf(s.value, 0) {
		return sample{}, false
	}
	return s, true
}

// scrapeTimeout is shorter than the interval, so scrapes never overlap
const scrapeTimeout = 5 * time.Second
