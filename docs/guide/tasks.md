# Tasks and schedules

A task is an automation Clockwork runs for you: an HTTP request or a shell command, with an optional schedule, a timeout and a retry policy. Create tasks in the web UI or with `POST /api/v1/tasks`.

## Fields

| Field | Default | Description |
|---|---|---|
| `name` | required | Up to 100 characters, unique per application. |
| `description` | empty | Up to 2,000 characters. |
| `runner` | required | What to run: `{"type": "http" \| "shell", "config": {…}}`. See below. |
| `schedule` | none | When to run. Without a schedule, the task only runs when you trigger it. |
| `timeout_seconds` | `30` | 1 to 86,400. For [application](./applications) tasks, at most `CLOCKWORK_APP_MAX_TIMEOUT`. |
| `retry` | 1 attempt | `max_attempts` (1 to 20), `backoff_initial_seconds` (default 10), `backoff_max_seconds` (default 300). See [Runs and retries](./runs). |
| `enabled` | `true` | A paused task is not scheduled, but can still be run by hand. |
| `application_id` | `app_clockwork` | Admin only: which application owns the task. An application's own tasks always belong to it. |

## HTTP runner

```json
{"type": "http", "config": {
  "method": "POST",
  "url": "https://api.example.com/jobs/nightly",
  "headers": {"Authorization": "Bearer abc"},
  "query": {"full": "true"},
  "body": "{\"dry_run\": false}",
  "expected_status": [200, 202]
}}
```

| Config | Default | Description |
|---|---|---|
| `url` | required | An absolute `http` or `https` URL, up to 2,048 characters. |
| `method` | `GET` | `GET`, `POST`, `PUT`, `PATCH` or `DELETE`. |
| `headers`, `query` | none | String maps. Secret-looking values are masked in responses: see [Secrets](#secrets). |
| `body` | empty | Sent as is, up to 256 KiB. |
| `expected_status` | any 2xx | The status codes that count as success. |

Every request carries `X-Clockwork-Execution-Id` and `X-Clockwork-Attempt`, so the receiver can recognise a retry. Which addresses a task may reach is described under [Security](./security).

## Shell runner

```json
{"type": "shell", "config": {"command": "pg_dump mydb > /backups/mydb.sql", "working_dir": "/srv", "env": {"PGPASSWORD": "…"}}}
```

Shell tasks run arbitrary commands, so they are off unless the server sets `CLOCKWORK_ENABLE_SHELL=true`, and only the operator's default application can have them. Commands run with `sh -c` and see only the task's `env`, plus `PATH`, `CLOCKWORK_EXECUTION_ID`, `CLOCKWORK_TASK_ID` and `CLOCKWORK_ATTEMPT`. Read [Security](./security) before enabling them.

## Schedules

```json
"schedule": {"cron": "0 2 * * *", "timezone": "Asia/Jakarta", "misfire_policy": "run_once", "concurrency_policy": "forbid"}
```

- Standard 5-field cron (`minute hour day-of-month month day-of-week`), plus `@hourly`, `@daily`, `@weekly`, `@monthly` and `@yearly`. Seconds and `@every` are not supported.
- `timezone` is an IANA name such as `Asia/Jakarta` and defaults to `UTC`. Cron fields are evaluated in that timezone.
- Daylight saving time:
  - A local time that doesn't exist on the day clocks spring forward is skipped.
  - A job pinned to a specific hour runs once on the day clocks fall back.
  - Interval jobs such as `*/5` keep running through the repeated hour.
- `misfire_policy` decides what happens to runs missed while Clockwork was down (more than `CLOCKWORK_MISFIRE_GRACE` late): `skip` (default) drops them, `run_once` queues a single catch-up run. Either way, the schedule then continues from now.
- `concurrency_policy` decides what happens when a run is about to start while another run of the same task is still going: `forbid` (default) records it as `skipped`, `allow` runs both. This covers scheduled runs, **Run now** and retries alike. Tasks without a schedule always use `forbid`.
- Editing a task's name, runner or retry settings keeps its pending run. Changing the cron or timezone, or resuming a paused task, recomputes the next run from now. Runs missed while a task was paused are not owed.

The exact semantics are in [Architecture](../reference/architecture#3-scheduling-and-execution-semantics).

## Changing a task

- `PATCH /api/v1/tasks/{id}` is a partial update: send only the fields to change. Send `"schedule": null` to remove the schedule.
- `POST /api/v1/tasks/{id}/disable` and `/enable` pause and resume it.
- `POST /api/v1/tasks/{id}/run` queues a run now, even if the task is paused or unscheduled.
- `DELETE /api/v1/tasks/{id}` deletes the task and its history.

## Secrets

Secret-looking headers, query parameters and environment variables are returned as `********`. A name counts as secret-looking if it is `Authorization`, `Proxy-Authorization`, `Cookie` or `Set-Cookie`, or if it contains, in any case, `token`, `secret`, `password`, `passwd`, `key`, `auth`, `credential` or `private`. So `X-Api-Key`, `STRIPE_KEY` and `PGPASSWORD` are masked, and so are a few harmless names such as `Idempotency-Key`: masking only hides the value in responses.

Before 0.1.2, a plain `key` was not on the list, and values such as `STRIPE_KEY` were returned as is.

To keep a stored secret when you update a task, send `********` back unchanged. That only works while the URL keeps the same scheme, host and port: if you point the task elsewhere, enter the secret again, so a changed URL can never carry the old secret to a new host.

Secrets are stored in plain text in Postgres. Secrets placed in a URL path or a request body are not masked: put them in headers.

## Validation errors

A `422` lists every invalid field at once:

```json
{"error": {"code": "validation_failed", "message": "one or more fields are invalid",
           "details": {"schedule.cron": "invalid cron expression: ...", "runner.config.url": "must be an absolute http or https URL"}}}
```
