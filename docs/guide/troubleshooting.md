# Troubleshooting

## Starting the server

| Symptom | Fix |
|---|---|
| `required variable CLOCKWORK_ADMIN_TOKEN is missing` | Set it in `.env` (see `.env.example`). |
| `required variable POSTGRES_PASSWORD is missing a value` | Set it in `.env`. An existing database created before 2026-11-18 used `clockwork`: see [Upgrading](./upgrading#upgrading-past-the-2026-11-18-security-fixes). |
| `configuration: CLOCKWORK_ADMIN_TOKEN must be at least 16 characters` | Use a longer token, such as `openssl rand -hex 32`. |
| `CLOCKWORK_METRICS_TOKEN must differ from CLOCKWORK_ADMIN_TOKEN` | Give the scraper its own token, such as `openssl rand -hex 32`. |
| `/metrics` returns 404 | `CLOCKWORK_METRICS_TOKEN` is not set. See [Monitoring](./monitoring). |
| `/readyz` returns 503 | The database is unreachable. Check `docker compose logs db` and `CLOCKWORK_DATABASE_URL`. |
| Port 8080 already in use | Set `CLOCKWORK_PORT` in `.env`. |

## Signing in

| Symptom | Fix |
|---|---|
| UI keeps asking for the token | The token changed on the server. Sign in again with the new value. |
| The UI says "That is an application API key" | Sign in with the admin token. API keys are for applications calling the API. |
| `403 application_disabled` | The application for that API key is disabled. Enable it under **Integrations**. |

## Tasks and runs

| Symptom | Fix |
|---|---|
| "shell tasks are disabled on this server" | Expected by default. Set `CLOCKWORK_ENABLE_SHELL=true` only if you accept the risk. |
| Execution failed with `config: the shell runner is not enabled on this server` | The task was created while shell was enabled. Re-enable it, or change the task to an HTTP runner. |
| Execution failed with `config: shell tasks can only run in the default application` | The task belongs to an application. Move it to the default application or make it an HTTP task. |
| Execution failed with `blocked: the destination is not a public address` | The URL resolves to an internal address. Tasks owned by applications need `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true` for that; with `CLOCKWORK_HTTP_DENY_PRIVATE=true` no task may. |
| `409 limit_reached` | The application hit one of the [application limits](./configuration#application-limits). |
| Runs stay `queued` | Check the logs for `executor started` and for claim errors, and that the task's `run_after` has passed. An application's runs also wait while it already has `CLOCKWORK_APP_MAX_RUNNING` runs going. |
| Many runs are `skipped` | Runs of that task last longer than its schedule interval, and its `concurrency_policy` is `forbid`. Lengthen the interval, shorten the run, or set `allow`. |
| A run shows `interrupted` with "lease expired" | The instance running it crashed, was killed, stalled for over 30 seconds, or lost the database for over 25 seconds (it then stops its runs itself; its log says "lease could not be renewed"). It is retried if attempts remain. |
| Warning "clock differs from the database's by more than 1s" | This host's clock is off. With several instances, sync every host with NTP; see [Running several instances](./several-instances#keep-clocks-in-sync). `clockwork_clock_skew_seconds` shows the current value. |

## Webhooks

| Symptom | Fix |
|---|---|
| Deliveries stay `pending` | The endpoint is paused, or failing. Check `last_error` in its delivery log, or send a test event. |
| Receiver rejects the signature | Verify the raw body bytes before parsing them, use the current secret (rotation takes effect immediately), and check the receiver's clock. |
