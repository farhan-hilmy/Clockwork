// Package metrics exposes Clockwork's Prometheus metrics.
//
// Two kinds of metrics are served:
//
//   - Counters and histograms recorded by this process as things happen (runs
//     finished, deliveries sent, API requests). With several instances, sum them.
//   - Gauges read from the database at scrape time (backlog, oldest due run,
//     scheduler lag). Every instance reports the same values, so take the max,
//     not the sum. They show a backlog even when nothing fails.
//
// Every method is safe to call on a nil *Metrics, so components take an
// optional *Metrics and tests that do not care pass nothing.
package metrics

import (
	"context"
	"net/http"
	"runtime"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/farhan-hilmy/clockwork/internal/store"
)

const ns = "clockwork"

// Options configures New.
type Options struct {
	// DB is read at scrape time for the backlog gauges and pool statistics.
	// Nil leaves those out.
	DB *pgxpool.Pool
	// Version is reported by clockwork_build_info.
	Version string
	// Workers is the configured executor concurrency (CLOCKWORK_WORKERS).
	Workers int
	// ScrapeTimeout bounds the database queries of one scrape. Defaults to 3s.
	ScrapeTimeout time.Duration
	// Now is an injectable clock for tests. Defaults to time.Now.
	Now func() time.Time
}

// Metrics holds Clockwork's collectors and their registry.
type Metrics struct {
	reg *prometheus.Registry

	execFinished  *prometheus.CounterVec
	execDuration  *prometheus.HistogramVec
	execSkipped   *prometheus.CounterVec
	busy          prometheus.Gauge
	leasesExpired prometheus.Counter

	enqueued *prometheus.CounterVec
	misfires *prometheus.CounterVec

	deliveries       *prometheus.CounterVec
	deliveryDuration prometheus.Histogram

	retentionDeleted *prometheus.CounterVec
	loopErrors       *prometheus.CounterVec

	checkIns *prometheus.CounterVec

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
}

// Run durations span milliseconds to hours (timeouts go up to 24h).
var runBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900, 1800, 3600}

// New registers Clockwork's metrics, plus Go runtime and process metrics.
func New(o Options) *Metrics {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ScrapeTimeout <= 0 {
		o.ScrapeTimeout = 3 * time.Second
	}
	reg := prometheus.NewRegistry()
	f := func(c prometheus.Collector) { reg.MustRegister(c) }
	m := &Metrics{reg: reg}

	m.execFinished = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "executions_finished_total",
		Help: "Attempts this instance finished, by application, runner and status (succeeded, failed, retrying, interrupted)."},
		[]string{"application", "runner", "status"})
	m.execDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: ns, Name: "execution_duration_seconds",
		Help: "How long attempts ran on this instance, by runner and status.", Buckets: runBuckets},
		[]string{"runner", "status"})
	m.execSkipped = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "executions_skipped_total",
		Help: "Runs skipped because another run of the task was active (concurrency_policy=forbid), by application."},
		[]string{"application"})
	m.busy = prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Name: "executor_busy_workers",
		Help: "Executions this instance is running now."})
	workers := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Name: "executor_workers",
		Help: "How many executions this instance may run at once (CLOCKWORK_WORKERS)."})
	workers.Set(float64(o.Workers))
	m.leasesExpired = prometheus.NewCounter(prometheus.CounterOpts{Namespace: ns, Name: "execution_leases_expired_total",
		Help: "Running executions this instance found with an expired lease and recorded as interrupted: their worker crashed or stalled."})

	m.enqueued = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "scheduler_runs_enqueued_total",
		Help: "Scheduled runs this instance queued, by application."}, []string{"application"})
	m.misfires = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "scheduler_misfires_total",
		Help: "Tasks found later than CLOCKWORK_MISFIRE_GRACE, by misfire policy (skip, run_once)."}, []string{"policy"})

	m.deliveries = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "webhook_deliveries_total",
		Help: "Webhook delivery attempts this instance made, by outcome (delivered, retrying, failed)."}, []string{"outcome"})
	m.deliveryDuration = prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: ns, Name: "webhook_delivery_duration_seconds",
		Help: "How long webhook delivery attempts took.", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}})

	m.retentionDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "retention_deleted_rows_total",
		Help: "Rows the retention sweep deleted, by table (executions, webhook_deliveries, check_ins)."}, []string{"table"})
	m.loopErrors = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "background_errors_total",
		Help: "Failed passes of a background loop (scheduler, executor, recovery, dispatcher, retention, monitors). Any increase deserves a look at the logs."},
		[]string{"loop"})

	m.checkIns = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "check_ins_total",
		Help: "Check-ins this instance accepted from monitored jobs, by kind (start, success, fail)."}, []string{"kind"})

	m.httpRequests = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "http_requests_total",
		Help: "API requests served, by method, route pattern and status code."}, []string{"method", "route", "code"})
	m.httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: ns, Name: "http_request_duration_seconds",
		Help: "How long API requests took, by method and route pattern.", Buckets: prometheus.DefBuckets}, []string{"method", "route"})

	build := prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "build_info",
		Help: "Always 1; labelled with the running version."}, []string{"version", "goversion"})
	build.WithLabelValues(o.Version, runtime.Version()).Set(1)

	for _, c := range []prometheus.Collector{m.execFinished, m.execDuration, m.execSkipped, m.busy, workers, m.leasesExpired,
		m.enqueued, m.misfires, m.deliveries, m.deliveryDuration, m.retentionDeleted, m.loopErrors, m.checkIns,
		m.httpRequests, m.httpDuration, build,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})} {
		f(c)
	}
	if o.DB != nil {
		f(&dbCollector{db: o.DB, now: o.Now, timeout: o.ScrapeTimeout})
	}
	return m
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError})
}

// Registry exposes the registry, for tests.
func (m *Metrics) Registry() *prometheus.Registry { return m.reg }

// ExecutionFinished records an attempt that ran and was recorded.
func (m *Metrics) ExecutionFinished(application, runner, status string, d time.Duration) {
	if m == nil {
		return
	}
	m.execFinished.WithLabelValues(application, runner, status).Inc()
	m.execDuration.WithLabelValues(runner, status).Observe(d.Seconds())
}

// ExecutionSkipped records a run skipped by concurrency_policy=forbid.
func (m *Metrics) ExecutionSkipped(application string) {
	if m == nil {
		return
	}
	m.execSkipped.WithLabelValues(application).Inc()
}

// WorkerBusy marks one worker as busy until the returned function is called.
func (m *Metrics) WorkerBusy() (done func()) {
	if m == nil {
		return func() {}
	}
	m.busy.Inc()
	return m.busy.Dec
}

// LeasesExpired records executions recovered after their lease expired.
func (m *Metrics) LeasesExpired(n int) {
	if m == nil || n <= 0 {
		return
	}
	m.leasesExpired.Add(float64(n))
}

// RunsEnqueued records scheduled runs queued for an application.
func (m *Metrics) RunsEnqueued(application string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.enqueued.WithLabelValues(application).Add(float64(n))
}

// Misfire records a task found later than the misfire grace.
func (m *Metrics) Misfire(policy string) {
	if m == nil {
		return
	}
	m.misfires.WithLabelValues(policy).Inc()
}

// Delivery records a webhook delivery attempt.
func (m *Metrics) Delivery(outcome string, d time.Duration) {
	if m == nil {
		return
	}
	m.deliveries.WithLabelValues(outcome).Inc()
	m.deliveryDuration.Observe(d.Seconds())
}

// RetentionDeleted records rows deleted by the retention sweep.
func (m *Metrics) RetentionDeleted(table string, n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.retentionDeleted.WithLabelValues(table).Add(float64(n))
}

// BackgroundError records a failed pass of a background loop.
func (m *Metrics) BackgroundError(loop string) {
	if m == nil {
		return
	}
	m.loopErrors.WithLabelValues(loop).Inc()
}

// CheckIn records an accepted check-in.
func (m *Metrics) CheckIn(kind string) {
	if m == nil {
		return
	}
	m.checkIns.WithLabelValues(kind).Inc()
}

// HTTPRequest records a served API request. route is the matched route
// pattern, never the raw path, so IDs do not become label values.
func (m *Metrics) HTTPRequest(method, route string, code int, d time.Duration) {
	if m == nil {
		return
	}
	m.httpRequests.WithLabelValues(method, route, strconv.Itoa(code)).Inc()
	m.httpDuration.WithLabelValues(method, route).Observe(d.Seconds())
}

// dbCollector reads the backlog from the database at scrape time.
type dbCollector struct {
	db      *pgxpool.Pool
	now     func() time.Time
	timeout time.Duration
}

var (
	dbUp = prometheus.NewDesc(ns+"_database_up",
		"1 if the last scrape could query the database, 0 if not. When 0, the backlog gauges are missing from that scrape.", nil, nil)
	execCount = prometheus.NewDesc(ns+"_executions",
		"Executions now queued or running, by application and status. Queued includes runs waiting for a retry backoff.",
		[]string{"application", "status"}, nil)
	execDue = prometheus.NewDesc(ns+"_executions_due",
		"Queued executions that are due now (their run_after has passed) but not running yet, by application.",
		[]string{"application"}, nil)
	execOldest = prometheus.NewDesc(ns+"_oldest_due_execution_age_seconds",
		"How long the oldest due execution has been waiting to start, by application; 0 when nothing is waiting. A steady rise means runs are not being picked up.",
		[]string{"application"}, nil)
	schedLag = prometheus.NewDesc(ns+"_scheduler_lag_seconds",
		"How far behind schedule the most overdue enabled task is; 0 when nothing is overdue. Normally below CLOCKWORK_SCHEDULER_INTERVAL.", nil, nil)
	tasksCount = prometheus.NewDesc(ns+"_tasks",
		"Tasks, by application and whether they are enabled.", []string{"application", "enabled"}, nil)
	whPending = prometheus.NewDesc(ns+"_webhook_deliveries_pending",
		"Webhook deliveries waiting to be sent or retried, to enabled endpoints.", nil, nil)
	whDue = prometheus.NewDesc(ns+"_webhook_deliveries_due",
		"Pending webhook deliveries to enabled endpoints that are due now.", nil, nil)
	whOldest = prometheus.NewDesc(ns+"_oldest_due_webhook_delivery_age_seconds",
		"How long the oldest due webhook delivery has been waiting; 0 when nothing is waiting.", nil, nil)
	monitorsCount = prometheus.NewDesc(ns+"_monitors",
		"Monitors of jobs that run elsewhere, by application and state (new, up, running, late, failed, paused). Alert on late or failed.",
		[]string{"application", "state"}, nil)
	clockSkew = prometheus.NewDesc(ns+"_clock_skew_seconds",
		"How far this instance's clock is ahead of the database's (negative when behind). Instances share leases, so keep every instance within 1 s of the database.", nil, nil)

	poolAcquired = prometheus.NewDesc(ns+"_db_pool_connections",
		"Database pool connections, by state (acquired, idle).", []string{"state"}, nil)
	poolMax = prometheus.NewDesc(ns+"_db_pool_max_connections",
		"The database pool's maximum size.", nil, nil)
	poolWaits = prometheus.NewDesc(ns+"_db_pool_empty_acquires_total",
		"Times a connection had to be waited for because the pool was exhausted.", nil, nil)
	poolWait = prometheus.NewDesc(ns+"_db_pool_acquire_wait_seconds_total",
		"Total time spent waiting for a pool connection.", nil, nil)
)

func (c *dbCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{dbUp, execCount, execDue, execOldest, schedLag, tasksCount,
		whPending, whDue, whOldest, monitorsCount, clockSkew, poolAcquired, poolMax, poolWaits, poolWait} {
		ch <- d
	}
}

func (c *dbCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.db.Stat()
	ch <- prometheus.MustNewConstMetric(poolAcquired, prometheus.GaugeValue, float64(s.AcquiredConns()), "acquired")
	ch <- prometheus.MustNewConstMetric(poolAcquired, prometheus.GaugeValue, float64(s.IdleConns()), "idle")
	ch <- prometheus.MustNewConstMetric(poolMax, prometheus.GaugeValue, float64(s.MaxConns()))
	ch <- prometheus.MustNewConstMetric(poolWaits, prometheus.CounterValue, float64(s.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(poolWait, prometheus.CounterValue, s.AcquireDuration().Seconds())

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	now := c.now().UTC()
	if err := c.collectBacklog(ctx, ch, now); err != nil {
		// The rest of the scrape still succeeds; database_up says what is missing.
		ch <- prometheus.MustNewConstMetric(dbUp, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(dbUp, prometheus.GaugeValue, 1)
}

func age(now time.Time, since *time.Time) float64 {
	if since == nil || !since.Before(now) {
		return 0
	}
	return now.Sub(*since).Seconds()
}

// collectBacklog runs the scrape-time queries. Each one is served by a partial
// index (queued, running, pending deliveries, due tasks), so they stay cheap.
func (c *dbCollector) collectBacklog(ctx context.Context, ch chan<- prometheus.Metric, now time.Time) error {
	rows, err := c.db.Query(ctx, `SELECT application_id,
			count(*) FILTER (WHERE status = 'queued'),
			count(*) FILTER (WHERE status = 'running'),
			count(*) FILTER (WHERE status = 'queued' AND run_after <= $1),
			min(run_after) FILTER (WHERE status = 'queued' AND run_after <= $1)
		FROM executions WHERE status IN ('queued', 'running')
		GROUP BY application_id`, now)
	if err != nil {
		return err
	}
	type backlog struct {
		app                  string
		queued, running, due int64
		oldest               *time.Time
	}
	var bl []backlog
	for rows.Next() {
		var b backlog
		if err := rows.Scan(&b.app, &b.queued, &b.running, &b.due, &b.oldest); err != nil {
			rows.Close()
			return err
		}
		bl = append(bl, b)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	var lagSince *time.Time
	if err := c.db.QueryRow(ctx, `SELECT min(t.next_run_at) FROM tasks t JOIN applications a ON a.id = t.application_id
		WHERE t.enabled AND a.enabled AND t.next_run_at IS NOT NULL AND t.next_run_at <= $1`, now).Scan(&lagSince); err != nil {
		return err
	}

	trows, err := c.db.Query(ctx, `SELECT application_id, enabled, count(*) FROM tasks GROUP BY application_id, enabled`)
	if err != nil {
		return err
	}
	type tcount struct {
		app     string
		enabled bool
		n       int64
	}
	var tc []tcount
	for trows.Next() {
		var t tcount
		if err := trows.Scan(&t.app, &t.enabled, &t.n); err != nil {
			trows.Close()
			return err
		}
		tc = append(tc, t)
	}
	if err := trows.Err(); err != nil {
		return err
	}

	// Mirrors the dispatcher: paused endpoints hold their deliveries on purpose,
	// so they are not a backlog. Test events go out even to paused endpoints.
	var pending, due int64
	var whSince *time.Time
	if err := c.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE w.next_attempt_at <= $1),
			min(w.next_attempt_at) FILTER (WHERE w.next_attempt_at <= $1)
		FROM webhook_deliveries w JOIN webhook_endpoints e ON e.id = w.endpoint_id
		WHERE w.status = 'pending' AND (e.enabled OR w.event_type = 'webhook.test')`, now).Scan(&pending, &due, &whSince); err != nil {
		return err
	}

	mrows, err := c.db.Query(ctx, `SELECT application_id, CASE WHEN enabled THEN state ELSE 'paused' END, count(*)
		FROM monitors GROUP BY 1, 2`)
	if err != nil {
		return err
	}
	type mcount struct {
		app, state string
		n          int64
	}
	var mc []mcount
	for mrows.Next() {
		var x mcount
		if err := mrows.Scan(&x.app, &x.state, &x.n); err != nil {
			mrows.Close()
			return err
		}
		mc = append(mc, x)
	}
	if err := mrows.Err(); err != nil {
		return err
	}

	skew, err := store.ClockSkew(ctx, c.db)
	if err != nil {
		return err
	}

	// Emit only after every query succeeded, so a scrape never mixes fresh and missing values.
	for _, b := range bl {
		ch <- prometheus.MustNewConstMetric(execCount, prometheus.GaugeValue, float64(b.queued), b.app, "queued")
		ch <- prometheus.MustNewConstMetric(execCount, prometheus.GaugeValue, float64(b.running), b.app, "running")
		ch <- prometheus.MustNewConstMetric(execDue, prometheus.GaugeValue, float64(b.due), b.app)
		ch <- prometheus.MustNewConstMetric(execOldest, prometheus.GaugeValue, age(now, b.oldest), b.app)
	}
	ch <- prometheus.MustNewConstMetric(schedLag, prometheus.GaugeValue, age(now, lagSince))
	for _, t := range tc {
		ch <- prometheus.MustNewConstMetric(tasksCount, prometheus.GaugeValue, float64(t.n), t.app, strconv.FormatBool(t.enabled))
	}
	ch <- prometheus.MustNewConstMetric(whPending, prometheus.GaugeValue, float64(pending))
	ch <- prometheus.MustNewConstMetric(whDue, prometheus.GaugeValue, float64(due))
	ch <- prometheus.MustNewConstMetric(whOldest, prometheus.GaugeValue, age(now, whSince))
	for _, x := range mc {
		ch <- prometheus.MustNewConstMetric(monitorsCount, prometheus.GaugeValue, float64(x.n), x.app, x.state)
	}
	ch <- prometheus.MustNewConstMetric(clockSkew, prometheus.GaugeValue, skew.Seconds())
	return nil
}
