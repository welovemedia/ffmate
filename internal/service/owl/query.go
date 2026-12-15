package owl

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

const (
	// InstanceLabel is added to the labels of every series
	InstanceLabel = "instance"

	defaultRange  = time.Hour
	defaultPoints = 200
	maxPoints     = 2000
)

// matcher filters series by a label
type matcher struct {
	label  string
	value  string
	negate bool
	prefix bool
}

func (m *matcher) matches(labels map[string]string) bool {
	v := labels[m.label]
	if m.prefix {
		return strings.HasPrefix(v, m.value) != m.negate
	}
	return (v == m.value) != m.negate
}

// parseMatchers parses a comma-separated list of label=value and label!=value. A trailing * matches any suffix.
func parseMatchers(match string) ([]matcher, error) {
	var matchers []matcher
	for part := range strings.SplitSeq(match, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		label, value, ok := strings.Cut(part, "=")
		m := matcher{}
		label, m.negate = strings.CutSuffix(label, "!")
		m.label = strings.TrimSpace(label)
		m.value, m.prefix = strings.CutSuffix(strings.TrimSpace(value), "*")
		if !ok || m.label == "" {
			return nil, fmt.Errorf("invalid match %q, expected label=value or label!=value", part)
		}
		matchers = append(matchers, m)
	}
	return matchers, nil
}

// grid divides a time range into steps. Steps are aligned to the epoch, so consecutive queries return the same
// points. Step i covers (begin(i), end(i)].
type grid struct {
	start int64
	to    int64
	step  int64
	n     int
}

// newGrid creates a grid covering from. The last step ends early at to, it is omitted if it is shorter than minStep.
func newGrid(from int64, to int64, step int64, minStep int64) grid {
	g := grid{start: from / step * step, step: step, to: to}
	if to%step < min(minStep, step) {
		g.to = to / step * step
	}
	g.n = int((g.to - g.start + step - 1) / step)
	return g
}

func (g *grid) begin(i int) int64 {
	return g.start + int64(i)*g.step
}

func (g *grid) end(i int) int64 {
	return min(g.begin(i+1), g.to)
}

// index returns the step containing ts, which may be outside of [0, n)
func (g *grid) index(ts int64) int {
	offset := ts - g.start
	if offset <= 0 {
		return -1
	}
	return int((offset - 1) / g.step)
}

// values returns one value per step, NaN = nothing recorded
func (g *grid) values() []float64 {
	v := make([]float64, g.n)
	for i := range v {
		v[i] = math.NaN()
	}
	return v
}

// group holds all series sharing the same values for the requested labels
type group struct {
	labels  map[string]string
	samples [][]model.MetricSample
}

// request is a validated query
type request struct {
	fn   dto.MetricFn
	agg  dto.MetricAgg
	grid grid
	// validity is how long a sample is valid if it is not followed by another one
	validity int64
}

// Query evaluates a metric over time
func (s *Service) Query(q *dto.MetricQuery) (*dto.MetricResult, error) {
	g, err := s.gridOf(q)
	if err != nil {
		return nil, err
	}
	matchers, err := parseMatchers(q.Match.Default(""))
	if err != nil {
		return nil, err
	}

	result := &dto.MetricResult{
		Name:   q.Name,
		Agg:    q.Agg.Default(dto.MetricAggSum),
		From:   g.start,
		To:     g.to,
		Step:   g.step / 1000,
		Series: []dto.MetricResultSeries{},
	}

	series, err := s.repository.Series(q.Name, q.Instance.Default(""))
	if err != nil {
		return nil, err
	}
	if len(series) == 0 {
		return result, nil // not recorded (yet), e.g. because the event it counts did not happen
	}

	result.Type = series[0].Type
	if result.Fn, err = resolveFn(q.Fn.Default(""), result.Type); err != nil {
		return nil, err
	}

	req := &request{fn: result.Fn, agg: result.Agg, grid: g, validity: (s.options.Heartbeat + 2*s.options.Interval).Milliseconds()}
	groups, err := s.loadGroups(series, matchers, q.By.Default(""), req)
	if err != nil {
		return nil, err
	}
	for _, grp := range groups {
		result.Series = append(result.Series, toResultSeries(grp.labels, &g, req.evaluate(grp)))
	}
	if limit := q.Limit.Default(0); limit > 0 {
		result.Series = largest(result.Series, limit)
	}
	return result, nil
}

func (s *Service) gridOf(q *dto.MetricQuery) (grid, error) {
	to := q.To.Default(time.Now().UnixMilli())
	from := q.From.Default(to - defaultRange.Milliseconds())
	if from < 0 || from >= to {
		return grid{}, errors.New("from must be before to")
	}

	// a step shorter than a few scrapes alternates between steps with and without a scrape
	minStep := 3 * s.options.Interval.Milliseconds()
	step := q.Step.Default(0) * 1000
	if step <= 0 {
		step = max(minStep, int64(math.Ceil(float64(to-from)/defaultPoints/1000))*1000)
	}
	if (to-from)/step > maxPoints {
		return grid{}, fmt.Errorf("step is too small, a query is limited to %d points", maxPoints)
	}
	return newGrid(from, to, step, minStep), nil
}

var fnsByType = map[dto.MetricType][]dto.MetricFn{
	dto.MetricGauge:   {dto.MetricFnAvg, dto.MetricFnMin, dto.MetricFnMax, dto.MetricFnLast},
	dto.MetricCounter: {dto.MetricFnRate, dto.MetricFnIncrease, dto.MetricFnLast},
	dto.MetricHistogram: {dto.MetricFnRate, dto.MetricFnIncrease, dto.MetricFnAvg,
		dto.MetricFnP50, dto.MetricFnP90, dto.MetricFnP95, dto.MetricFnP99},
}

// resolveFn returns the default function of the type if none is given
func resolveFn(fn dto.MetricFn, typ dto.MetricType) (dto.MetricFn, error) {
	supported := fnsByType[typ]
	if fn == "" && len(supported) > 0 {
		return supported[0], nil
	}
	if !slices.Contains(supported, fn) {
		return "", fmt.Errorf("fn '%s' is not supported by metrics of type %s (supported: %v)", fn, typ, supported)
	}
	return fn, nil
}

// loadGroups loads the samples of all matching series and groups them by labels
func (s *Service) loadGroups(series []model.MetricSeries, matchers []matcher, by string, req *request) ([]*group, error) {
	var ids []uint
	labels := map[uint]map[string]string{}
	for i := range series {
		l := series[i].LabelMap()
		l[InstanceLabel] = series[i].Instance
		if !slices.ContainsFunc(matchers, func(m matcher) bool { return !m.matches(l) }) {
			ids = append(ids, series[i].ID)
			labels[series[i].ID] = groupLabels(l, by)
		}
	}

	// samples before the first step may still be valid, and are required to calculate the first increase
	samples, err := s.repository.Samples(ids, req.grid.start-req.validity, req.grid.to)
	if err != nil {
		return nil, err
	}

	byKey := map[string]*group{}
	var keys []string
	for _, id := range ids {
		if len(samples[id]) == 0 {
			continue
		}
		b, _ := json.Marshal(labels[id]) // sorts the keys
		key := string(b)
		if byKey[key] == nil {
			byKey[key] = &group{labels: labels[id]}
			keys = append(keys, key)
		}
		byKey[key].samples = append(byKey[key].samples, samples[id])
	}

	sort.Strings(keys)
	groups := make([]*group, len(keys))
	for i, key := range keys {
		groups[i] = byKey[key]
	}
	return groups, nil
}

// groupLabels reduces labels to the comma-separated labels in by (* = all labels)
func groupLabels(labels map[string]string, by string) map[string]string {
	if by == "*" {
		return labels
	}
	result := map[string]string{}
	for label := range strings.SplitSeq(by, ",") {
		if label = strings.TrimSpace(label); label != "" {
			result[label] = labels[label]
		}
	}
	return result
}

// evaluate reduces a group to one value per step
func (r *request) evaluate(grp *group) []float64 {
	switch r.fn {
	case dto.MetricFnP50:
		return r.histogram(grp, 0.5)
	case dto.MetricFnP90:
		return r.histogram(grp, 0.9)
	case dto.MetricFnP95:
		return r.histogram(grp, 0.95)
	case dto.MetricFnP99:
		return r.histogram(grp, 0.99)
	case dto.MetricFnAvg:
		if len(grp.samples[0]) > 0 && grp.samples[0][0].Buckets != "" {
			return r.histogram(grp, 0)
		}
	}

	series := make([][]float64, len(grp.samples))
	for i, samples := range grp.samples {
		switch r.fn {
		case dto.MetricFnRate, dto.MetricFnIncrease:
			series[i] = r.increase(samples)
		default:
			series[i] = r.gauge(samples)
		}
	}
	return aggregate(series, r.agg, r.grid.n)
}

// validUntil returns until when samples[i] is valid
func (r *request) validUntil(samples []model.MetricSample, i int) int64 {
	until := samples[i].TS + r.validity
	if i+1 < len(samples) {
		until = min(until, samples[i+1].TS)
	}
	return until
}

// eachStep calls fn for every step overlapping (from, to] with the duration of the overlap
func (r *request) eachStep(from int64, to int64, fn func(step int, overlap int64)) {
	for i := max(0, r.grid.index(from+1)); i < r.grid.n; i++ {
		start := r.grid.begin(i)
		if start >= to {
			return
		}
		fn(i, min(to, r.grid.end(i))-max(from, start))
	}
}

// gauge reduces the samples of a gauge. As only changes are stored, samples are weighted by how long they are valid.
func (r *request) gauge(samples []model.MetricSample) []float64 {
	values := r.grid.values()
	covered := make([]int64, r.grid.n)
	for i := range samples {
		v := samples[i].Value
		r.eachStep(samples[i].TS, r.validUntil(samples, i), func(step int, overlap int64) {
			switch {
			case covered[step] == 0:
				values[step] = v
			case r.fn == dto.MetricFnMin:
				values[step] = min(values[step], v)
			case r.fn == dto.MetricFnMax:
				values[step] = max(values[step], v)
			case r.fn == dto.MetricFnLast:
				values[step] = v
			default:
				total := covered[step] + overlap
				values[step] += (v - values[step]) * float64(overlap) / float64(total)
			}
			covered[step] += overlap
		})
	}
	return values
}

// increase returns the increase of a counter (or of the observations of a histogram) per step, per second for a rate
func (r *request) increase(samples []model.MetricSample) []float64 {
	values := r.grid.values()
	r.markCovered(samples, values)
	for i := 1; i < len(samples); i++ {
		step := r.grid.index(samples[i].TS)
		if step < 0 || step >= r.grid.n {
			continue
		}
		if math.IsNaN(values[step]) {
			values[step] = 0
		}
		values[step] += delta(counterValue(&samples[i-1]), counterValue(&samples[i]))
	}
	if r.fn == dto.MetricFnRate {
		for i := range values {
			values[i] /= float64(r.grid.end(i)-r.grid.begin(i)) / 1000
		}
	}
	return values
}

// markCovered sets steps during which the series has been recorded to 0
func (r *request) markCovered(samples []model.MetricSample, values []float64) {
	for i := range samples {
		r.eachStep(samples[i].TS, r.validUntil(samples, i), func(step int, _ int64) { values[step] = 0 })
	}
}

func counterValue(s *model.MetricSample) float64 {
	if s.Buckets != "" {
		return s.Count
	}
	return s.Value
}

// delta returns the increase between two values of a counter, which restarts at 0 along with the process
func delta(prev float64, cur float64) float64 {
	if cur < prev {
		return cur
	}
	return cur - prev
}

// distribution collects the observations of a step
type distribution struct {
	buckets map[float64]float64 // cumulative count by upper bound
	count   float64
	sum     float64
}

// histogram returns a quantile, or the mean if quantile is 0, of the observations of all series of a group per step.
// Steps without observations have no value.
func (r *request) histogram(grp *group, quantile float64) []float64 {
	steps := make([]distribution, r.grid.n)
	add := func(prev *model.MetricSample, cur *model.MetricSample) {
		step := r.grid.index(cur.TS)
		if step >= 0 && step < r.grid.n && cur.Count > prev.Count {
			steps[step].add(prev, cur, quantile > 0)
		}
	}
	for _, samples := range grp.samples {
		// samples are cumulative, so only the first and last one of a step have to be (expensively) decoded
		base := &samples[0]
		for i := 1; i < len(samples); i++ {
			cur := &samples[i]
			if cur.Count < samples[i-1].Count { // restarted
				add(base, &samples[i-1])
				base = &model.MetricSample{}
			}
			if i == len(samples)-1 || r.grid.index(samples[i+1].TS) != r.grid.index(cur.TS) {
				add(base, cur)
				base = cur
			}
		}
	}

	values := r.grid.values()
	for i := range steps {
		switch {
		case steps[i].count <= 0:
		case quantile > 0:
			values[i] = steps[i].quantile(quantile)
		default:
			values[i] = steps[i].sum / steps[i].count
		}
	}
	return values
}

// add adds the observations between two samples of a series
func (d *distribution) add(prev *model.MetricSample, cur *model.MetricSample, withBuckets bool) {
	d.count += cur.Count - prev.Count
	d.sum += cur.Value - prev.Value
	if !withBuckets {
		return
	}
	if d.buckets == nil {
		d.buckets = map[float64]float64{}
	}
	for _, b := range decodeBuckets(cur.Buckets) {
		d.buckets[b[0]] += b[1]
	}
	for _, b := range decodeBuckets(prev.Buckets) {
		d.buckets[b[0]] -= b[1]
	}
}

func decodeBuckets(encoded string) [][2]float64 {
	var buckets [][2]float64
	if encoded != "" {
		_ = json.Unmarshal([]byte(encoded), &buckets)
	}
	return buckets
}

// quantile interpolates linearly within the bucket containing the quantile (like histogram_quantile of Prometheus).
// Observations above the highest bucket are reported as its bound.
func (d *distribution) quantile(q float64) float64 {
	bounds := make([]float64, 0, len(d.buckets))
	for bound := range d.buckets {
		bounds = append(bounds, bound)
	}
	if len(bounds) == 0 {
		return math.NaN()
	}
	sort.Float64s(bounds)

	rank := q * d.count
	lower, below := 0.0, 0.0
	for _, bound := range bounds {
		if count := d.buckets[bound]; count >= rank {
			if count == below {
				return bound
			}
			return lower + (bound-lower)*(rank-below)/(count-below)
		}
		lower, below = bound, d.buckets[bound]
	}
	return bounds[len(bounds)-1]
}

// aggregate merges multiple series into one, ignoring series without a value
func aggregate(series [][]float64, agg dto.MetricAgg, n int) []float64 {
	result := make([]float64, n)
	for i := range result {
		value, count := math.NaN(), 0
		for _, s := range series {
			v := s[i]
			switch {
			case math.IsNaN(v):
				continue
			case count == 0:
				value = v
			case agg == dto.MetricAggMin:
				value = min(value, v)
			case agg == dto.MetricAggMax:
				value = max(value, v)
			default:
				value += v
			}
			count++
		}
		if agg == dto.MetricAggAvg && count > 0 {
			value /= float64(count)
		}
		result[i] = value
	}
	return result
}

func toResultSeries(labels map[string]string, g *grid, values []float64) dto.MetricResultSeries {
	points := make([]dto.MetricPoint, len(values))
	for i, v := range values {
		points[i].TS = g.end(i)
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			points[i].Value = &v
		}
	}
	return dto.MetricResultSeries{Labels: labels, Points: points}
}

// largest returns the series with the largest total, in descending order
func largest(series []dto.MetricResultSeries, limit int) []dto.MetricResultSeries {
	total := func(s *dto.MetricResultSeries) float64 {
		sum := 0.0
		for _, p := range s.Points {
			if p.Value != nil {
				sum += *p.Value
			}
		}
		return sum
	}
	sort.SliceStable(series, func(i, j int) bool { return total(&series[i]) > total(&series[j]) })
	return series[:min(limit, len(series))]
}

// Metrics returns all recorded metrics
func (s *Service) Metrics() ([]dto.Metric, error) {
	series, err := s.repository.Series("", "")
	if err != nil {
		return nil, err
	}

	metrics := []dto.Metric{}
	for i := range series { // ordered by name
		if len(metrics) == 0 || metrics[len(metrics)-1].Name != series[i].Name {
			metrics = append(metrics, dto.Metric{Name: series[i].Name, Type: series[i].Type, Help: series[i].Help, Labels: []string{}, Instances: []string{}})
		}
		m := &metrics[len(metrics)-1]
		m.Series++
		if !slices.Contains(m.Instances, series[i].Instance) {
			m.Instances = append(m.Instances, series[i].Instance)
		}
		for label := range series[i].LabelMap() {
			if !slices.Contains(m.Labels, label) {
				m.Labels = append(m.Labels, label)
			}
		}
		slices.Sort(m.Labels)
	}
	return metrics, nil
}

// Series returns the recorded series, optionally filtered by metric and / or instance
func (s *Service) Series(name string, instance string) ([]dto.MetricSeries, error) {
	series, err := s.repository.Series(name, instance)
	if err != nil {
		return nil, err
	}
	result := make([]dto.MetricSeries, len(series))
	for i := range series {
		result[i] = dto.MetricSeries{Name: series[i].Name, Type: series[i].Type, Instance: series[i].Instance, Labels: series[i].LabelMap()}
	}
	return result, nil
}
