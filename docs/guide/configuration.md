# Configuration

All configuration comes from environment variables. The server refuses to start if a value is missing or invalid. With Compose, set them in `.env`; `.env.example` lists them all.

## Server

| Variable | Default | Description |
|---|---|---|
| `CLOCKWORK_DATABASE_URL` | required | PostgreSQL connection URL. Compose sets this for you. |
| `CLOCKWORK_ADMIN_TOKEN` | required | Bearer token for the UI and API, at least 16 characters. |
| `CLOCKWORK_METRICS_TOKEN` | empty | Bearer token for [Prometheus metrics](./monitoring) at `/metrics`: at least 16 characters, different from the admin token. Empty disables `/metrics`. |
| `CLOCKWORK_HTTP_ADDR` | `:8080` | Listen address. |
| `CLOCKWORK_PUBLIC_URL` | empty | The address jobs use to reach Clockwork, such as `https://clockwork.example.com`: an absolute `http` or `https` URL without a query. It is used to build [check-in URLs](./check-ins). Empty: check-in URLs are paths only. |
| `CLOCKWORK_WEB_DIR` | empty | Directory with the built UI. Set in the Docker image. |
| `CLOCKWORK_LOG_FORMAT` | `json` | `json` or `text`. |
| `CLOCKWORK_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `CLOCKWORK_SHUTDOWN_TIMEOUT` | `30s` | On SIGTERM, how long in-flight HTTP requests and running executions may continue. Executions still running after it are recorded as `interrupted` and retried if attempts remain. |

Compose also reads `POSTGRES_PASSWORD` (required) and `CLOCKWORK_PORT` (the host port, `8080` by default) from `.env`.

## Execution

| Variable | Default | Description |
|---|---|---|
| `CLOCKWORK_WORKERS` | `4` | How many executions may run at once (1 to 256). |
| `CLOCKWORK_SCHEDULER_INTERVAL` | `1s` | How often the scheduler looks for due tasks (100ms to 1m). |
| `CLOCKWORK_MISFIRE_GRACE` | `1m` | How late a run can be queued and still count as on time (1s to 24h). Later runs are misfires and follow the task's `misfire_policy`. |
| `CLOCKWORK_RETENTION` | `off` | Delete finished run history, webhook deliveries and [check-ins](./check-ins) older than this, for example `90d` (days) or `36h`; at least `24h`. Runs that are queued or running, and deliveries still pending, are never deleted. `off` keeps everything forever. See [Upgrading](./upgrading#retention). |

## Security

| Variable | Default | Description |
|---|---|---|
| `CLOCKWORK_ENABLE_SHELL` | `false` | Allow shell tasks. See [Security](./security). |
| `CLOCKWORK_HTTP_DENY_PRIVATE` | `false` | Refuse every HTTP task whose target resolves to a loopback, link-local or private address. |
| `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE` | `false` | Let HTTP tasks owned by applications reach private addresses. Off by default: see [Security](./security). Cannot be combined with `CLOCKWORK_HTTP_DENY_PRIVATE=true`. |

## Application limits

These keep one [application](./applications) from exhausting the server. The operator's default application is exempt.

| Variable | Default | Description |
|---|---|---|
| `CLOCKWORK_APP_MAX_TASKS` | `500` | Most tasks one application may own. |
| `CLOCKWORK_APP_MAX_WEBHOOKS` | `20` | Most webhook endpoints one application may register. |
| `CLOCKWORK_APP_MAX_MONITORS` | `100` | Most [monitors](./check-ins) one application may have. |
| `CLOCKWORK_APP_MAX_TIMEOUT` | `5m` | Longest timeout an application task may have (1s to 24h). Also applied at run time to tasks saved earlier. |
| `CLOCKWORK_APP_MAX_RUNNING` | `2` | Most executions of one application running at once; the rest wait while other applications' runs proceed. The limit is for the whole deployment, not per instance: [several instances](./several-instances) share it. |

Requests over a limit answer `409` with the error code `limit_reached`.
