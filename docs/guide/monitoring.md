# Monitoring

Clockwork serves [Prometheus](https://prometheus.io/) metrics at `GET /metrics`. They answer the questions logs answer badly: are runs being picked up, is the scheduler keeping up, are webhooks getting through, and how often do runs fail.

## Turn it on

`/metrics` is off until you set a token for it:

```sh
# .env
CLOCKWORK_METRICS_TOKEN=<openssl rand -hex 32>
```

The token must be at least 16 characters and differ from `CLOCKWORK_ADMIN_TOKEN`. It only opens `/metrics`; the API refuses it. Without it, `/metrics` answers `404`.

Metrics name your applications' IDs and show how busy they are, so the endpoint is never public. Treat the token like any other credential, and keep it out of the scraper's version-controlled config.

## Scrape it

```yaml
# prometheus.yml
scrape_configs:
  - job_name: clockwork
    authorization:
      credentials_file: /etc/prometheus/clockwork-metrics-token
    static_configs:
      - targets: ['clockwork:8080']
```

With the Compose file, the port is bound to `127.0.0.1`. Run Prometheus on the same host, or attach it to the Compose network and use `clockwork:8080`.

Every scrape runs a few small queries, each served by an index. A 15 to 60 second interval is plenty.

## What is measured

There are two kinds of metrics, and they add up differently when you run several instances:

- **Counters and histograms** count what one instance did since it started: runs finished, deliveries sent, API requests. **Sum** them across instances. They reset on restart, which `rate()` and `increase()` handle.
- **Gauges read from the database** describe shared state: the queue, the schedule, pending webhooks. Every instance reports the same values. Use **`max`**, not `sum`. They are what tells "nothing is happening" apart from "something is stuck".

### Runs

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `clockwork_executions` | gauge (DB) | `application`, `status` | Executions now `queued` or `running`. Queued includes retries waiting out their backoff. |
| `clockwork_executions_due` | gauge (DB) | `application` | Queued executions whose `run_after` has passed but that have not started. |
| `clockwork_oldest_due_execution_age_seconds` | gauge (DB) | `application` | How long the oldest due execution has waited to start; 0 when none waits. **The main health signal.** |
| `clockwork_executions_finished_total` | counter | `application`, `runner`, `status` | Attempts finished: `succeeded`, `failed`, `retrying` or `interrupted`. |
| `clockwork_execution_duration_seconds` | histogram | `runner`, `status` | How long attempts ran. |
| `clockwork_executions_skipped_total` | counter | `application` | Runs skipped because the task was still running (`concurrency_policy: forbid`). |
| `clockwork_execution_leases_expired_total` | counter | | Running attempts recovered after their worker crashed or stalled. |
| `clockwork_executor_busy_workers` | gauge | | Executions this instance is running now. |
| `clockwork_executor_workers` | gauge | | `CLOCKWORK_WORKERS` on this instance. |

Runs of an application that is at `CLOCKWORK_APP_MAX_RUNNING` wait on purpose, but they still count as due and their age grows. Read a high age per `application`.

### Scheduling

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `clockwork_scheduler_lag_seconds` | gauge (DB) | | How far behind schedule the most overdue enabled task is; 0 when none is. Normally under `CLOCKWORK_SCHEDULER_INTERVAL`. Tasks of disabled applications are left out. |
| `clockwork_scheduler_runs_enqueued_total` | counter | `application` | Scheduled runs queued. |
| `clockwork_scheduler_misfires_total` | counter | `policy` | Tasks found later than `CLOCKWORK_MISFIRE_GRACE`, by misfire policy. |
| `clockwork_tasks` | gauge (DB) | `application`, `enabled` | Tasks. |

### Webhooks

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `clockwork_webhook_deliveries_pending` | gauge (DB) | | Deliveries waiting to be sent or retried. Deliveries to paused endpoints are held on purpose and left out. |
| `clockwork_webhook_deliveries_due` | gauge (DB) | | Pending deliveries that are due now. |
| `clockwork_oldest_due_webhook_delivery_age_seconds` | gauge (DB) | | How long the oldest due delivery has waited; 0 when none waits. |
| `clockwork_webhook_deliveries_total` | counter | `outcome` | Delivery attempts: `delivered`, `retrying` or `failed` (gave up). |
| `clockwork_webhook_delivery_duration_seconds` | histogram | | How long attempts took. |

### Monitors

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `clockwork_monitors` | gauge (DB) | `application`, `state` | [Monitors](./check-ins) by state: `new`, `up`, `running`, `late`, `failed`, or `paused` for disabled ones. |
| `clockwork_check_ins_total` | counter | `kind` | Check-ins accepted: `start`, `success` or `fail`. |

### Server

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `clockwork_database_up` | gauge | | 1 if this scrape could query the database. At 0, the DB gauges above are missing from the scrape. |
| `clockwork_clock_skew_seconds` | gauge | | How far this instance's clock is ahead of the database's (negative when behind). Per instance: don't aggregate it. Keep it within 1 s when you [run several instances](./several-instances#keep-clocks-in-sync). |
| `clockwork_background_errors_total` | counter | `loop` | Failed passes of `scheduler`, `executor`, `recovery`, `dispatcher`, `retention` or `monitors`. Any increase deserves a look at the logs. |
| `clockwork_retention_deleted_rows_total` | counter | `table` | Rows the [retention](./configuration#execution) sweep deleted. |
| `clockwork_http_requests_total` | counter | `method`, `route`, `code` | API requests. `route` is the route pattern, such as `/api/v1/tasks/{id}`, never the raw path. |
| `clockwork_http_request_duration_seconds` | histogram | `method`, `route` | API request durations. |
| `clockwork_db_pool_connections` | gauge | `state` | Database connections `acquired` and `idle`. |
| `clockwork_db_pool_max_connections` | gauge | | The pool's size. |
| `clockwork_db_pool_empty_acquires_total` | counter | | Times a query waited because every connection was busy. |
| `clockwork_build_info` | gauge | `version`, `goversion` | Always 1. |

Go runtime (`go_*`) and process (`process_*`) metrics are included too.

## Alerts

A starting point. Tune the thresholds to your schedules: a task that runs every minute and one that runs nightly need different patience.

```yaml
groups:
  - name: clockwork
    rules:
      - alert: ClockworkDown
        expr: up{job="clockwork"} == 0
        for: 2m

      # Per instance: with several instances, the others keep working, but this one is out.
      - alert: ClockworkDatabaseUnreachable
        expr: clockwork_database_up == 0
        for: 2m

      - alert: ClockworkClockSkew
        expr: abs(clockwork_clock_skew_seconds) > 1
        for: 10m

      # Runs are due but nothing picks them up: workers stuck, saturated, or the executor failing.
      - alert: ClockworkRunsNotStarting
        expr: max by (application) (clockwork_oldest_due_execution_age_seconds) > 300
        for: 5m

      # The scheduler is not queueing runs on time.
      - alert: ClockworkSchedulerBehind
        expr: max(clockwork_scheduler_lag_seconds) > 120
        for: 5m

      - alert: ClockworkWebhooksBacklogged
        expr: max(clockwork_oldest_due_webhook_delivery_age_seconds) > 600
        for: 10m

      - alert: ClockworkRunsFailing
        expr: sum by (application) (increase(clockwork_executions_finished_total{status="failed"}[15m])) > 0

      # A job that runs elsewhere missed a check-in or reported a failure.
      - alert: ClockworkMonitorAlerting
        expr: max by (application, state) (clockwork_monitors{state=~"late|failed"}) > 0

      - alert: ClockworkBackgroundErrors
        expr: sum by (loop) (increase(clockwork_background_errors_total[10m])) > 0

      - alert: ClockworkWorkersSaturated
        expr: sum(clockwork_executor_busy_workers) / sum(clockwork_executor_workers) > 0.9
        for: 15m
```

`ClockworkRunsFailing` fires on any failed run that has no retries left. If some tasks fail routinely, raise the threshold or filter by `application`.

## Testing failures on purpose

To check that these alerts fire, and that Clockwork recovers by itself, break its dependencies on purpose. [examples/entropy](https://github.com/farhan-hilmy/Clockwork/tree/main/examples/entropy) has [Entropy](https://github.com/farhan-hilmy/Entropy) experiments for a Postgres outage, slow Postgres replies, Postgres dropping connections, and a webhook receiver outage. Each one states what must hold, for example that `/readyz` answers 503 within 3 s while Postgres is down.
