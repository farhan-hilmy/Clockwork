# Changelog

All notable changes to Clockwork. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/). Until 1.0, a minor version may contain breaking changes; they are always listed under **Upgrading**.

## [Unreleased]

### Added

- Check-ins: monitors for jobs that run outside Clockwork, such as ChatGPT and Claude scheduled tasks, Claude Code routines, or cron on another machine. The job calls a secret check-in URL when it starts, succeeds or fails, and Clockwork alerts when a check-in is late or reports a failure. See [Check-ins](https://farhan-hilmy.github.io/Clockwork/guide/check-ins).
  - API: `/api/v1/monitors` for managing monitors, and `/api/v1/check-ins/{token}` (plus `/start` and `/fail`) for the jobs. GET is accepted for tools that can only open a URL.
  - Webhook events `monitor.late`, `monitor.failed` and `monitor.recovered`.
  - A **Monitors** page in the web UI, and a monitors count on the dashboard.
  - MCP tools `list_monitors`, `get_monitor`, `create_monitor` and `check_in`.
  - Metrics `clockwork_monitors{application,state}` and `clockwork_check_ins_total{kind}`.
  - Settings `CLOCKWORK_PUBLIC_URL` (the base of check-in URLs) and `CLOCKWORK_APP_MAX_MONITORS` (default 100).
  - The guide shows how to expose only the check-in path to the internet with a Cloudflare Tunnel or a reverse proxy.

### Upgrading

- One database migration (`00007_monitors`), which only adds tables. It runs at startup. Older instances ignore the new tables, so a rolling upgrade is safe, but only upgraded instances detect late monitors.
- Webhook endpoints with an empty `events` list receive every event, so they start receiving `monitor.*` events once an application creates monitors. Receivers that don't switch on `type` should ignore types they don't know.
- `CLOCKWORK_RETENTION` now also deletes check-ins older than the retention period.

## [0.3.0] - 2026-12-17

### Added

- Running several instances against one database is now supported and documented: see [Running several instances](https://farhan-hilmy.github.io/Clockwork/guide/several-instances). There is no leader; if one instance dies or loses the database, the others keep scheduling and running tasks and retry its runs.
- `clockwork_clock_skew_seconds`, and a startup log line comparing the host's clock with the database's. It is a warning above 1 s, since instances share leases.
- [examples/entropy](https://github.com/farhan-hilmy/Clockwork/tree/main/examples/entropy): chaos experiments with Entropy for a Postgres outage, slow Postgres, Postgres dropping connections, and a webhook receiver outage, with a probe program that checks runs and webhook deliveries end to end.

### Changed

- A worker that cannot renew its lease (its instance lost the database) now stops the run 25 seconds after the last renewal, before the lease expires, and leaves the attempt to lease recovery. Before, it kept running, and once the lease expired another instance could start the retry while the first attempt was still going.

### Fixed

- `CLOCKWORK_APP_MAX_RUNNING` could be exceeded when several instances claimed runs of one application at the same moment. Claims for a capped application are now serialised with an advisory lock.

### Upgrading

- No database migrations and no new settings, so 0.2.0 and 0.3.0 instances can run side by side during a rolling upgrade.
- One behaviour change, even with a single instance: a run whose instance loses the database for more than 25 seconds is now stopped and retried by lease recovery, instead of carrying on while its lease expires. If a database outage outlasts a task's attempts, that run ends `interrupted`.

## [0.2.0] - 2026-12-14

### Added

- Prometheus metrics at `/metrics`, enabled by setting `CLOCKWORK_METRICS_TOKEN`: runs finished, retried, skipped and recovered; queued and due runs and how long the oldest has waited; scheduler lag and misfires; webhook deliveries and backlog; retention deletions; background loop errors; API requests by route; database pool usage. See [Monitoring](https://farhan-hilmy.github.io/Clockwork/guide/monitoring) for the metric list, scrape config and example alerts.

### Upgrading

- Nothing to do: there are no database migrations, and `/metrics` answers 404 until `CLOCKWORK_METRICS_TOKEN` is set. The metrics token must be at least 16 characters and differ from the admin token, or the server refuses to start.

## [0.1.2] - 2026-11-30

### Security

- Header, query parameter and environment variable names containing `key` are now masked as `********` in API responses. Before, only `api-key`, `apikey` and `api_key` were, so values such as `STRIPE_KEY` or `X-Signing-Key` were returned in plain text to anyone who could read the task: the operator, or the application that owns it. The docs had wrongly said `*key*` names were masked.

### Added

- `SECURITY.md`: how to report a vulnerability privately.
- A [security review brief](https://farhan-hilmy.github.io/Clockwork/contributing/security-review) for external reviewers: trust boundaries, the properties Clockwork claims, where to look, and how to set up a test instance.

### Upgrading

- More values are masked, including harmless ones such as `Idempotency-Key`. Clients that read a task, change it and send it back keep working: a value sent back as `********` keeps the stored one. As before, changing a task's URL to another host requires entering its masked values again.

## [0.1.1] - 2026-11-30

Maintenance release. The server and `clockwork-mcp` are unchanged from 0.1.0.

### Changed

- CI, docs and release workflows use the current major versions of their GitHub Actions, which run on Node.js 24. GitHub is retiring Node.js 20 for actions.
- The documentation site shows Clockwork's clock icon as its favicon and logo, and uses the brand colour.

## [0.1.0] - 2026-11-30

The first release.

### Scheduling and execution

- HTTP and shell tasks, on 5-field cron schedules in any IANA timezone, or on demand with **Run now**.
- Misfire policy (`skip`, `run_once`) and concurrency policy (`forbid`, `allow`); daylight saving time handled.
- Retries with exponential backoff; timeouts; every attempt recorded with its status, duration and an output excerpt.
- At-least-once execution on Postgres: `SKIP LOCKED` claiming, 30-second leases with recovery, graceful shutdown that records interrupted runs and retries them.

### Integration

- Applications with their own `cwk_` API keys, stored as SHA-256 hashes. An application only sees its own tasks, runs and webhooks.
- `Idempotency-Key` on **Run now**; OpenAPI 3.1 document at `GET /api/v1/openapi.json`.
- Signed webhooks (HMAC-SHA256) for every run event, from a transactional outbox, retried for up to a day, with a delivery log and redelivery.
- `clockwork-mcp`: an MCP server that lets AI agents manage an application's tasks, using the application's key. Run output is marked as untrusted.

### Operating

- Web UI: dashboard with run statistics, task editor, run history with filters, integrations (applications, keys, webhooks), settings.
- `CLOCKWORK_RETENTION`: optional deletion of old run history and webhook deliveries.
- Security: shell tasks off by default and limited to the operator; application tasks limited to public addresses; same-origin redirects only; per-application limits (`CLOCKWORK_APP_MAX_*`); strict Content-Security-Policy. An internal review was done; see [Security](https://farhan-hilmy.github.io/Clockwork/guide/security).
- Docker image for `linux/amd64` and `linux/arm64`, running as a non-root user; Docker Compose setup.
- Documentation at <https://farhan-hilmy.github.io/Clockwork/>.

### Upgrading

Nothing to do for a fresh install. If you ran Clockwork from source before 2026-11-18, read [Upgrading past the 2026-11-18 security fixes](https://farhan-hilmy.github.io/Clockwork/guide/upgrading#upgrading-past-the-2026-11-18-security-fixes).

[Unreleased]: https://github.com/farhan-hilmy/Clockwork/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/farhan-hilmy/Clockwork/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/farhan-hilmy/Clockwork/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/farhan-hilmy/Clockwork/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/farhan-hilmy/Clockwork/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/farhan-hilmy/Clockwork/releases/tag/v0.1.0
