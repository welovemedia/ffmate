package owl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/testsuite/testserver"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"goyave.dev/goyave/v5/util/typeutil"
)

const (
	second = int64(1000)
	minute = 60 * second
	// t0 is aligned to all steps used by the tests
	t0 = int64(1_700_000_000_000) / (10 * minute) * (10 * minute)
)

// testDB returns an in-memory sqlite, or a postgres database if FFMATE_TEST_POSTGRES is set
func testDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("FFMATE_TEST_POSTGRES")
	if dsn == "" {
		return testserver.New(t).DB()
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Migrator().DropTable(&model.MetricSeries{}, &model.MetricSample{})
	return db
}

func newTestService(t *testing.T, repo Repository, instance string) *Service {
	t.Helper()
	s := NewService(repo, instance, Target{}, DefaultOptions)
	s.baseline = t0
	return s
}

func newTestRepository(t *testing.T, db *gorm.DB) *repository.Metric {
	t.Helper()
	(&repository.Client{DB: db}).Setup()
	repo, err := (&repository.Metric{DB: db}).Setup()
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func ingest(t *testing.T, s *Service, ts int64, exposition string) int {
	t.Helper()
	samples, err := parse(strings.NewReader(exposition))
	assert.NoError(t, err)
	n, err := s.ingest(samples, ts)
	assert.NoError(t, err)
	return n
}

func counter(v float64) string {
	return fmt.Sprintf("# TYPE ffmate_c_total counter\nffmate_c_total %v\n", v)
}

func gauge(name string, v float64) string {
	return fmt.Sprintf("# TYPE %s gauge\n%s %v\n", name, name, v)
}

func query(t *testing.T, s *Service, q dto.MetricQuery, from int64, to int64, step int64) *dto.MetricResult {
	t.Helper()
	q.From, q.To, q.Step = typeutil.NewUndefined(from), typeutil.NewUndefined(to), typeutil.NewUndefined(step)
	res, err := s.Query(&q)
	assert.NoError(t, err)
	return res
}

// values formats the points of a series, "-" = no value
func values(s dto.MetricResultSeries) string {
	parts := make([]string, len(s.Points))
	for i, p := range s.Points {
		parts[i] = "-"
		if p.Value != nil {
			parts[i] = fmt.Sprintf("%.4g", *p.Value)
		}
	}
	return strings.Join(parts, " ")
}

func TestParse(t *testing.T) {
	samples, err := parse(strings.NewReader(`
# HELP ffmate_tasks_finished_total Finished
# TYPE ffmate_tasks_finished_total counter
ffmate_tasks_finished_total{result="success"} 3
# TYPE ffmate_http_request_duration_seconds histogram
ffmate_http_request_duration_seconds_bucket{route="/a",le="0.1"} 1
ffmate_http_request_duration_seconds_bucket{route="/a",le="+Inf"} 2
ffmate_http_request_duration_seconds_sum{route="/a"} 1.5
ffmate_http_request_duration_seconds_count{route="/a"} 2
ffmate_http_request_duration_seconds_bucket{route="/metrics",le="+Inf"} 2
ffmate_http_request_duration_seconds_sum{route="/metrics"} 1.5
ffmate_http_request_duration_seconds_count{route="/metrics"} 2
# TYPE ffmate_nan gauge
ffmate_nan NaN
# TYPE go_memstats_mallocs_total counter
go_memstats_mallocs_total 5
`))
	assert.NoError(t, err)
	byName := map[string]sample{}
	for _, s := range samples {
		byName[s.name] = s
	}
	assert.Len(t, samples, 2, "own scrapes, NaN and unused go metrics are skipped")
	assert.Equal(t, sample{name: "ffmate_tasks_finished_total", help: "Finished", labels: `{"result":"success"}`, typ: dto.MetricCounter, value: 3}, byName["ffmate_tasks_finished_total"])
	h := byName["ffmate_http_request_duration_seconds"]
	assert.Equal(t, "[[0.1,1]]", h.buckets)
	assert.InDelta(t, 2, h.count, 0)
	assert.InDelta(t, 1.5, h.value, 0)

	_, err = parse(strings.NewReader("<html>"))
	assert.Error(t, err)
}

func TestLocalTarget(t *testing.T) {
	assert.Equal(t, "http://127.0.0.1:3000/metrics", LocalTarget("0.0.0.0", 3000, "", "").URL)
	assert.Equal(t, "http://[::1]:3000/metrics", LocalTarget("::", 3000, "", "").URL)
	assert.Equal(t, "http://example.com:80/metrics", LocalTarget("example.com", 80, "", "").URL)
}

func TestScrape(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); user != "user" || pass != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(counter(1)))
	}))
	defer server.Close()
	s := newTestService(t, newTestRepository(t, testDB(t)), "a")

	s.target = Target{URL: server.URL}
	s.Scrape(context.Background())
	status, err := s.Status()
	assert.NoError(t, err)
	assert.Contains(t, status.LastScrape.Error, "401")

	s.target = Target{URL: server.URL, Username: "user", Password: "pass"}
	s.Start()
	assert.Eventually(t, func() bool {
		status, err := s.Status()
		return err == nil && status.LastScrape.Error == "" && status.LastScrape.Stored == 1
	}, 5*time.Second, 10*time.Millisecond)
	s.Stop()
}

func TestThresholds(t *testing.T) {
	s := newTestService(t, newTestRepository(t, testDB(t)), "a")
	metrics := func(tasks, memory float64) string {
		return gauge("ffmate_cluster_tasks", tasks) + gauge("process_resident_memory_bytes", memory)
	}

	assert.Equal(t, 2, ingest(t, s, t0+10*second, metrics(1000, 1000)), "first scrape")
	assert.Equal(t, 0, ingest(t, s, t0+20*second, metrics(1000, 1000)), "unchanged")
	assert.Equal(t, 0, ingest(t, s, t0+30*second, metrics(1000, 1009)), "change of a continuous gauge below the threshold")
	assert.Equal(t, 1, ingest(t, s, t0+40*second, metrics(1000, 1011)), "compared to the last stored, not the last seen value")
	assert.Equal(t, 1, ingest(t, s, t0+50*second, metrics(1001, 1011)), "amounts are stored on every change")
	assert.Equal(t, 2, ingest(t, s, t0+6*minute, metrics(1001, 1011)), "heartbeat")
}

func TestMaxSeries(t *testing.T) {
	s := newTestService(t, newTestRepository(t, testDB(t)), "a")
	s.options.MaxSeries = 1
	assert.Equal(t, 1, ingest(t, s, t0+10*second, gauge("ffmate_a", 1)))
	assert.Equal(t, 1, ingest(t, s, t0+20*second, gauge("ffmate_a", 2)+gauge("ffmate_b", 1)))
}

type failingRepository struct {
	*repository.Metric
	fail bool
}

func (r *failingRepository) Save(series []*model.MetricSeries, samples func() []model.MetricSample) error {
	if r.fail {
		return errors.New("database is locked")
	}
	return r.Metric.Save(series, samples)
}

func TestFailedWriteIsMadeUpFor(t *testing.T) {
	repo := &failingRepository{Metric: newTestRepository(t, testDB(t))}
	s := newTestService(t, repo, "a")
	ingest(t, s, t0+10*second, counter(1))

	repo.fail = true
	samples, _ := parse(strings.NewReader(counter(5) + gauge("ffmate_new", 1)))
	_, err := s.ingest(samples, t0+20*second)
	assert.Error(t, err)

	repo.fail = false
	assert.Equal(t, 2, ingest(t, s, t0+30*second, counter(5)+gauge("ffmate_new", 1)))
	res := query(t, s, dto.MetricQuery{Name: "ffmate_c_total", Fn: typeutil.NewUndefined(dto.MetricFnIncrease)}, t0, t0+minute, 60)
	assert.Equal(t, "5", values(res.Series[0]))
}

func TestCounter(t *testing.T) {
	repo := newTestRepository(t, testDB(t))
	s := newTestService(t, repo, "a")
	increase := dto.MetricQuery{Name: "ffmate_c_total", Fn: typeutil.NewUndefined(dto.MetricFnIncrease)}

	assert.Empty(t, query(t, s, increase, t0, t0+minute, 60).Series, "unknown metric")

	ingest(t, s, t0+10*second, "")
	ingest(t, s, t0+20*second, counter(2)) // first use
	ingest(t, s, t0+2*minute, counter(2))  // unchanged, not stored
	ingest(t, s, t0+3*minute, counter(8))  // +6

	// restarted, and exceeds the former value by the time of the first scrape
	s = newTestService(t, repo, "a")
	s.baseline = t0 + 3*minute + 30*second
	ingest(t, s, t0+3*minute+40*second, counter(10))

	assert.Equal(t, "2 0 6 10 0", values(query(t, s, increase, t0, t0+5*minute, 60).Series[0]))
	assert.Equal(t, "0.03333 0 0.1 0.1667 0", values(query(t, s, dto.MetricQuery{Name: "ffmate_c_total"}, t0, t0+5*minute, 60).Series[0]), "rate by default")

	// nothing is known once the last sample expired
	assert.Equal(t, "0 - -", values(query(t, s, increase, t0+8*minute, t0+11*minute, 60).Series[0]))
}

func TestGauge(t *testing.T) {
	s := newTestService(t, newTestRepository(t, testDB(t)), "a")
	ingest(t, s, t0, gauge("ffmate_g", 0))
	ingest(t, s, t0+45*second, gauge("ffmate_g", 4))
	ingest(t, s, t0+90*second, gauge("ffmate_g", 2))

	for fn, want := range map[dto.MetricFn]string{
		dto.MetricFnAvg:  "1 3 2", // weighted by time
		dto.MetricFnMin:  "0 2 2",
		dto.MetricFnMax:  "4 4 2",
		dto.MetricFnLast: "4 2 2",
	} {
		res := query(t, s, dto.MetricQuery{Name: "ffmate_g", Fn: typeutil.NewUndefined(fn)}, t0, t0+3*minute, 60)
		assert.Equal(t, want, values(res.Series[0]), fn)
	}
}

func TestHistogram(t *testing.T) {
	repo := newTestRepository(t, testDB(t))
	histogram := func(route string, le1, le2, count int, sum float64) string {
		return fmt.Sprintf(`ffmate_h_bucket{route=%[1]q,le="1"} %[2]d
ffmate_h_bucket{route=%[1]q,le="2"} %[3]d
ffmate_h_bucket{route=%[1]q,le="+Inf"} %[4]d
ffmate_h_sum{route=%[1]q} %[5]v
ffmate_h_count{route=%[1]q} %[4]d
`, route, le1, le2, count, sum)
	}
	const typ = "# TYPE ffmate_h histogram\n"
	s := newTestService(t, repo, "a")
	ingest(t, s, t0+10*second, typ+histogram("/a", 4, 4, 4, 2)+histogram("/b", 0, 4, 4, 6))
	ingest(t, s, t0+70*second, typ+histogram("/a", 4, 4, 5, 12)+histogram("/b", 0, 4, 4, 6))

	q := func(fn dto.MetricFn, by string) *dto.MetricResult {
		return query(t, s, dto.MetricQuery{Name: "ffmate_h", Fn: typeutil.NewUndefined(fn), By: typeutil.NewUndefined(by)}, t0, t0+3*minute, 60)
	}
	assert.Equal(t, "8 1 0", values(q(dto.MetricFnIncrease, "").Series[0]))
	assert.Equal(t, "1 10 -", values(q(dto.MetricFnAvg, "").Series[0]))
	assert.Equal(t, "1 2 -", values(q(dto.MetricFnP50, "").Series[0]), "capped at the highest bucket")
	assert.Equal(t, "1.8 2 -", values(q(dto.MetricFnP90, "").Series[0]))

	byRoute := q(dto.MetricFnP50, "route")
	assert.Len(t, byRoute.Series, 2)
	assert.Equal(t, map[string]string{"route": "/a"}, byRoute.Series[0].Labels)
	assert.Equal(t, "0.5 2 -", values(byRoute.Series[0]))
	assert.Equal(t, "1.5 - -", values(byRoute.Series[1]))
}

func TestQueryMergesInstancesAndFilters(t *testing.T) {
	repo := newTestRepository(t, testDB(t))
	metrics := func(a, b, c float64) string {
		return fmt.Sprintf("# TYPE ffmate_g gauge\nffmate_g{code=\"200\"} %v\nffmate_g{code=\"500\"} %v\nffmate_g{code=\"503\"} %v\n", a, b, c)
	}
	s := newTestService(t, repo, "a")
	ingest(t, s, t0, metrics(1, 2, 3))
	ingest(t, newTestService(t, repo, "b"), t0, metrics(10, 20, 30))

	run := func(q dto.MetricQuery) string {
		q.Name = "ffmate_g"
		res := query(t, s, q, t0, t0+minute, 60)
		parts := []string{}
		for _, r := range res.Series {
			parts = append(parts, fmt.Sprintf("%s%s%s=%s", r.Labels["instance"], r.Labels["code"], "", values(r)))
		}
		return strings.Join(parts, " ")
	}
	str := typeutil.NewUndefined[string]
	assert.Equal(t, "=66", run(dto.MetricQuery{}))
	assert.Equal(t, "=30", run(dto.MetricQuery{Agg: typeutil.NewUndefined(dto.MetricAggMax)}))
	assert.Equal(t, "=1", run(dto.MetricQuery{Agg: typeutil.NewUndefined(dto.MetricAggMin)}))
	assert.Equal(t, "=11", run(dto.MetricQuery{Agg: typeutil.NewUndefined(dto.MetricAggAvg)}))
	assert.Equal(t, "=6", run(dto.MetricQuery{Instance: str("a")}))
	assert.Equal(t, "a=6 b=60", run(dto.MetricQuery{By: str("instance")}))
	assert.Equal(t, "=55", run(dto.MetricQuery{Match: str("code=5*")}))
	assert.Equal(t, "=11", run(dto.MetricQuery{Match: str("code!=5*")}))
	assert.Equal(t, "=3", run(dto.MetricQuery{Match: str("code=503, instance=a")}))
	assert.Equal(t, "503=33 500=22", run(dto.MetricQuery{By: str("code"), Limit: typeutil.NewUndefined(2)}))

	for _, q := range []dto.MetricQuery{
		{Match: str("code")},
		{Fn: typeutil.NewUndefined(dto.MetricFnRate)},
		{From: typeutil.NewUndefined(t0), To: typeutil.NewUndefined(t0)},
		{From: typeutil.NewUndefined(t0), To: typeutil.NewUndefined(t0 + 24*60*minute), Step: typeutil.NewUndefined(int64(1))},
	} {
		q.Name = "ffmate_g"
		_, err := s.Query(&q)
		assert.Error(t, err)
	}
}

func TestCleanup(t *testing.T) {
	db := testDB(t)
	repo := newTestRepository(t, db)
	now := time.Now().UnixMilli()
	expired := now - DefaultOptions.Retention.Milliseconds() - minute
	assert.NoError(t, db.Where("1 = 1").Delete(&model.Client{}).Error)
	assert.NoError(t, db.Create(&model.Client{Identifier: "online", LastSeen: now}).Error)

	s := newTestService(t, repo, "self")
	ingest(t, s, expired, gauge("ffmate_g", 1))
	ingest(t, newTestService(t, repo, "online"), expired, gauge("ffmate_g", 1))
	ingest(t, newTestService(t, repo, "gone"), expired, gauge("ffmate_g", 1))
	ingest(t, newTestService(t, repo, "gone"), now, gauge("ffmate_recent", 1))
	s.cleanup()

	series, err := s.Series("", "")
	assert.NoError(t, err)
	remaining := []string{}
	for _, r := range series {
		remaining = append(remaining, r.Instance+":"+r.Name)
	}
	assert.Equal(t, []string{"online:ffmate_g", "self:ffmate_g", "gone:ffmate_recent"}, remaining)

	status, err := s.Status()
	assert.NoError(t, err)
	assert.Equal(t, int64(1), status.Samples)
	assert.Equal(t, now, *status.Oldest)

	// running instances are still able to record
	assert.Equal(t, 1, ingest(t, s, now, gauge("ffmate_g", 2)))
	deleted, err := s.Delete(now+1, "ffmate_g", "self")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
}

// several samples and a restart within a single step
func TestHistogramRestart(t *testing.T) {
	repo := newTestRepository(t, testDB(t))
	histogram := func(count int, sum float64) string {
		return fmt.Sprintf("# TYPE ffmate_h histogram\nffmate_h_bucket{le=\"1\"} %[1]d\nffmate_h_bucket{le=\"+Inf\"} %[1]d\nffmate_h_sum %[2]v\nffmate_h_count %[1]d\n", count, sum)
	}
	s := newTestService(t, repo, "a")
	ingest(t, s, t0+10*second, histogram(2, 1))
	ingest(t, s, t0+20*second, histogram(3, 2))
	s = newTestService(t, repo, "a")
	s.baseline = t0 + 25*second
	ingest(t, s, t0+30*second, histogram(5, 1))
	ingest(t, s, t0+40*second, histogram(7, 2))

	for fn, want := range map[dto.MetricFn]string{dto.MetricFnIncrease: "10", dto.MetricFnAvg: "0.4", dto.MetricFnP50: "0.5"} {
		res := query(t, s, dto.MetricQuery{Name: "ffmate_h", Fn: typeutil.NewUndefined(fn)}, t0, t0+minute, 60)
		assert.Equal(t, want, values(res.Series[0]), fn)
	}
}

func TestPartialStep(t *testing.T) {
	s := newTestService(t, newTestRepository(t, testDB(t)), "a")
	ingest(t, s, t0+10*second, counter(6))
	ingest(t, s, t0+70*second, counter(9))
	rate := dto.MetricQuery{Name: "ffmate_c_total"}

	res := query(t, s, rate, t0, t0+90*second, 60)
	assert.Equal(t, "0.1 0.1", values(res.Series[0]), "the rate refers to the actual duration of the last step")
	assert.Equal(t, t0+90*second, res.Series[0].Points[1].TS)

	res = query(t, s, rate, t0, t0+80*second, 60)
	assert.Equal(t, "0.1", values(res.Series[0]), "a step with less than three scrapes is not meaningful")
	assert.Equal(t, t0+minute, res.To)
}
