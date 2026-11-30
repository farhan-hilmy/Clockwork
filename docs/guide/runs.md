# Runs and retries

Each attempt to run a task is one **execution**. Executions are listed under **Runs** in the web UI and by `GET /api/v1/executions`.

## Statuses

- `queued`, `running`, `succeeded` or `failed`.
- `retrying`: failed, and the next attempt is queued.
- `interrupted`: Clockwork shut down mid-run, or the worker running it crashed or stalled. It is retried like a retryable failure.
- `skipped`: not run, because another run of the task was active and its `concurrency_policy` is `forbid`.

## Success, failure and retries

| Runner | Succeeds when | Retried (up to `retry.max_attempts`) | Not retried | `output` |
|---|---|---|---|---|
| `http` | status is in `expected_status`, or any 2xx when it is empty | timeout, connection error, status 5xx, 429, 408 | any other unexpected status, blocked target | `status_code`, `content_type`, first 8 KiB of `body`, `body_bytes` |
| `shell` | exit code 0 | timeout, non-zero exit | command could not start | `exit_code`, first 16 KiB of `stdout` and `stderr` |

- The wait before attempt *n*+1 is `backoff_initial_seconds × 2^(n-1)`, capped at `backoff_max_seconds`. A failed attempt's `error.retry_at` says when the next one may start.
- A failed attempt's `error` has a `kind`, a `message` and whether it is `retryable`. The kinds are `timeout`, `connection` (DNS, connect, TLS or transport), `http_status`, `exit_code`, `config` (invalid stored config, or the runner is unavailable), `blocked` (the target address is not allowed), `interrupted` and `internal`.
- On timeout, a shell command's whole process group is killed.

## At-least-once delivery

Clockwork runs every due attempt at least once. A run that was interrupted after its HTTP request or command already took effect will run again on retry. Make your endpoints and commands idempotent: HTTP requests carry `X-Clockwork-Execution-Id` and `X-Clockwork-Attempt`, and shell commands get `CLOCKWORK_EXECUTION_ID` and `CLOCKWORK_ATTEMPT`, so a receiver can recognise a re-delivery.

## Filtering and statistics

- `GET /api/v1/executions?task_id=&status=&application_id=&since=&until=` filters runs. `since` and `until` are RFC 3339 times. Results are newest first and paginated with `limit` and `cursor`.
- `GET /api/v1/stats?window=24h` returns runs by status, the success rate, and the average and p95 duration over `1h`, `24h`, `7d` or `30d`. The dashboard shows the same numbers.

To be told about runs instead of polling for them, use [webhooks](./webhooks).
