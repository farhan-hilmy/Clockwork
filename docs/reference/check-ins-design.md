# Design note: check-ins (M13)

Status: **accepted and built** in M13. Linear: CLK-22. The user guide is [Check-ins](../guide/check-ins).

## Problem

People schedule work outside Clockwork: ChatGPT scheduled tasks, claude.ai and Claude Code scheduled tasks, cron on some other machine, CI jobs. They want one place that shows whether those jobs ran and warns them when they didn't.

The providers don't help:

| Source | What it exposes |
|---|---|
| ChatGPT scheduled tasks | No API, no outbound webhooks. Notifications go to the user only (push, email). |
| claude.ai scheduled tasks | Same. |
| Claude Code routines | Can be started over HTTP; no documented status API or webhooks. |
| Anthropic Managed Agents scheduled deployments | Signed webhooks for `deployment_run.started/succeeded/failed` and a run list endpoint. |

What every source *can* do is make an HTTP request as part of the job. So the job reports to Clockwork, and Clockwork alerts when a report is missing or says the job failed. This is a check-in monitor, also called a dead man's switch.

The important property: Clockwork does not have to trust any single report. A job that never runs, crashes or loses its network sends nothing, and the missing check-in is what raises the alert.

## Concepts

- **Monitor**: a job Clockwork expects to hear from. It belongs to one application, like a task. It has a name, an expected schedule, a grace period, and a secret check-in URL.
- **Check-in**: one report from the job: `start`, `success` or `fail`, with an optional short message.

### Expected schedule

One of:

- `cron` + `timezone`: the job runs at those times. Uses the existing `schedule` package, so DST behaves as for tasks.
- `interval_seconds`: the job runs about every N seconds (60 s to 35 days). For jobs whose exact time drifts, such as ChatGPT tasks.

`grace_seconds` (default 10 minutes, at most 7 days) is how long after the expected time Clockwork waits before calling the monitor late. AI schedulers are imprecise: an Anthropic scheduled deployment alone can fire up to 9 minutes late, and a model run can take several minutes, so the default is generous.

### States

| State | Meaning |
|---|---|
| `new` | Created, no check-in yet. |
| `up` | The last check-in was `success`, and the next one isn't overdue. |
| `running` | A `start` arrived; waiting for `success` or `fail`. |
| `late` | The deadline passed with no check-in. |
| `failed` | The last check-in was `fail`. |
| `paused` | Disabled by the user; never alerts. |

Deadlines:

- After a `success` or `fail` at time *t*: the next expected time is the next cron occurrence after *t* (or *t* + interval). The deadline is that time + grace.
- After `start` at time *t*: the deadline is *t* + `max_runtime_seconds` (default 1 hour). If no `success` or `fail` comes by then, the monitor is late, which catches a job that started and died.
- A `new` monitor's deadline is counted from its creation, as if it had checked in then. A job that was never wired up, or whose prompt never reaches the check-in step, therefore alerts too. *(Healthchecks.io waits for the first ping instead. Alerting is the more useful default here, since "the AI never actually calls it" is a likely failure.)*

### Events

New webhook event types, delivered through the existing outbox and dispatcher, signed the same way:

| Event | When |
|---|---|
| `monitor.late` | The deadline passed with no check-in. Sent once per incident, not repeated. |
| `monitor.failed` | A `fail` check-in arrived. |
| `monitor.recovered` | A `success` arrived while the monitor was `late` or `failed`. |

The payload carries a snapshot of the monitor and, if any, the check-in that caused the event. As with executions, the event is written in the same transaction as the state change.

**Compatibility:** an endpoint with an empty event filter receives every event, so existing endpoints will start receiving `monitor.*` once an application creates monitors. The guide already says receivers should switch on `type`; the changelog repeats it under *Upgrading*.

## Check-in API

### By secret URL (no bearer token)

```
POST /api/v1/check-ins/{token}            success (default)
POST /api/v1/check-ins/{token}/start
POST /api/v1/check-ins/{token}/fail
GET  same paths                           same effect
```

- `token` is `cki_` + 256 random bits, shown once at creation, like API keys, and stored as a SHA-256 hash. Rotate replaces it.
- Optional body (POST) or `?msg=` (GET): a message up to 1 KiB, kept as plain text. Optional `duration_ms`.
- Answers `200 {"ok": true}` (or `404` for an unknown or rotated token, `409` for a paused monitor). It never returns monitor details, so a leaked token reveals nothing beyond the ability to send check-ins.
- **Why GET:** some tools can only fetch a URL. A ChatGPT task with browsing, for example, can open a link but cannot send a POST. GET with a side effect is unusual, but Healthchecks.io and Cronitor do the same for this reason. The risk is that link previewers or prefetchers send a false `success`; the docs will say not to paste the URL into chats or documents that unfurl links. *(Decided: GET is kept.)*
- Rate limit per monitor: at most 30 check-ins a minute; more answer `429` with `Retry-After`, so a looping job can't flood the history.
- The route sits under `/api/v1` but outside bearer auth, like `openapi.json`.

### Authenticated

```
GET    /api/v1/monitors                         list (own application's, or all for admin)
POST   /api/v1/monitors                         create; response includes the check-in URL once
GET    /api/v1/monitors/{id}
PATCH  /api/v1/monitors/{id}                    name, schedule, grace, max runtime, enabled
DELETE /api/v1/monitors/{id}
POST   /api/v1/monitors/{id}/rotate-token
POST   /api/v1/monitors/{id}/check-ins          check in with an API key instead of the secret URL
GET    /api/v1/monitors/{id}/check-ins          history, cursor pagination
```

Ownership works exactly as for tasks: other applications' monitors answer 404. A new limit `CLOCKWORK_APP_MAX_MONITORS` (default 100) answers `409 limit_reached`.

## Detection loop

A new `monitors` package, with a loop like the retention sweep:

- Every 15 seconds: `SELECT … FROM monitors WHERE enabled AND state IN ('new','up','running','failed') AND deadline_at < $now FOR UPDATE SKIP LOCKED LIMIT 100`, set `state = 'late'`, write `monitor.late` to the outbox, commit. A `failed` monitor that then misses its next run also goes late. Monitors of a disabled application are not swept.
- Several instances can run it at once: `SKIP LOCKED` hands each overdue monitor to one of them, and the state change makes the second pass a no-op. This is the same pattern M12 relies on.
- Check-ins update the monitor row in one transaction (`state`, `last_check_in_at`, `deadline_at`, and an outbox row if the state changed). A check-in racing with the sweep is serialised by the row lock, so a monitor is never both recovered and late from the same moment.
- Time comes from the instance clock, as everywhere else in Clockwork. M12 already measures skew against the database (`clockwork_clock_skew_seconds`), and grace periods are minutes long, so a few seconds of skew does not matter.

## Data model

```sql
monitors (
  id                  text primary key,          -- mon_…
  application_id      text not null references applications on delete cascade,
  name                text not null,
  cron                text, timezone text,       -- either cron+timezone …
  interval_seconds    int,                       -- … or interval
  grace_seconds       int not null,
  max_runtime_seconds int not null,
  enabled             bool not null default true,
  state               text not null,             -- new|up|running|late|failed
  token_hash          bytea not null unique,
  token_prefix        text not null,             -- for display, like API keys
  last_check_in_at    timestamptz,
  deadline_at         timestamptz not null,
  created_at, updated_at
)
-- partial index on deadline_at where enabled and state in ('new','up','running')

check_ins (
  id             text primary key,               -- chk_…
  monitor_id     text not null references monitors on delete cascade,
  kind           text not null,                  -- start|success|fail
  message        text not null default '',       -- ≤ 1 KiB
  duration_ms    bigint,
  source         text not null,                  -- url|api
  created_at     timestamptz not null
)
```

`paused` is derived from `enabled = false`. The caller's address is not stored: it adds personal data without helping to answer "did the job run?". Check-in history is deleted by the existing retention sweep under `CLOCKWORK_RETENTION`.

## Everywhere else

- **Metrics:** `clockwork_monitors{state}` gauge (read at scrape time, like the backlog gauges) and `clockwork_check_ins_total{kind}` counter. Suggested alert: `clockwork_monitors{state=~"late|failed"} > 0`.
- **UI:** a *Monitors* page with state, last check-in, next deadline, history, and a copy button for the URL, shown only when a monitor is created or its token is rotated. The dashboard counts late and failed monitors.
- **MCP:** tools `list_monitors`, `get_monitor`, `create_monitor` and `check_in`. Check-in messages are untrusted text and are marked as such in tool output, like run output.
- **Docs:** a *Check-ins* guide with copy-paste snippets: curl in a shell job, a final instruction for a ChatGPT task or a Claude routine, and how to use `start` + `success`/`fail`.

## Security

| Risk | Mitigation |
|---|---|
| Guessing a check-in URL | 256-bit token, looked up by hash, so guessing is not feasible. An unknown token answers 404. |
| A leaked URL | It can only add check-ins to one monitor. Rotate it. The response reveals nothing. |
| Flooding | Rate limit per token, body cap of 4 KiB, message cap of 1 KiB. |
| Prompt injection through messages | Messages are stored and shown as plain text, never interpreted. MCP output marks them as untrusted. |
| Exposing Clockwork to the internet | ChatGPT and Claude run in their providers' clouds, so they can only reach a public Clockwork. The guide will suggest exposing only `/api/v1/check-ins/` through a reverse proxy or a tunnel. The rest of the API stays private. The note in *Security* that Clockwork has not had an external review still applies. |

## Not in M13

- **Remote MCP (HTTP transport).** ChatGPT and claude.ai connectors need a remote MCP server; `clockwork-mcp` speaks stdio only. Until then, those tools use the check-in URL. A good candidate for M14.
- **Anthropic Managed Agents adapter.** Polling the run list with an API key turns finished runs into check-ins for a linked monitor. Polling is preferred over receiving Anthropic's webhooks, because it needs no public endpoint and catches runs a dropped webhook would miss. It feeds the same monitors, so it can come later without a model change.
- Notification channels other than webhooks (email, Slack). Webhooks and Prometheus alerts cover it for now.

## Exit criteria

- Postgres tests: each state transition; deadlines for cron (including a DST day) and interval; a `new` monitor goes late; `start` without an end goes late after the max runtime; recovery emits `monitor.recovered` once.
- With two detection loops on one database, each late monitor produces exactly one `monitor.late`.
- Token: unknown, rotated and other-application cases; the rate limit; applications cannot see each other's monitors.
- A live test: a Claude Code routine or a ChatGPT task checks in through a tunnel, then stops, and the late webhook arrives.
- OpenAPI lists the new routes (existing test); docs build with no dead links; CI green.

## Decisions

1. `GET` check-ins are allowed, for tools that can only fetch a URL.
2. A `new` monitor alerts if it never checks in.
3. The names are *monitors* and *check-ins*.
4. The reference setup for the live test exposes only `^/api/v1/check-ins/` at `clockwork.rech-it.com` through a Cloudflare Tunnel.
