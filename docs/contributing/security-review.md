# Security review brief

This page is for an external security reviewer. It describes what Clockwork is, who it trusts, what it claims to guarantee, where to look, and how to set up a test instance. Version under review: [v0.2.0](https://github.com/farhan-hilmy/Clockwork/releases/tag/v0.2.0).

## What we are asking for

- **A review of the server and `clockwork-mcp`** against the properties listed under [What Clockwork claims](#what-clockwork-claims). We want to know where any of them can be broken, and anything else that lets one party gain access it should not have.
- **Code review and testing against a local instance.** All the code is in this repository.
- **Findings** with a severity, the affected version, reproduction steps or a proof of concept, and a suggested fix where you have one.
- **A retest** of the fixes we make.

Report findings privately, as described in the [security policy](https://github.com/farhan-hilmy/Clockwork/blob/main/SECURITY.md). Do not open public issues for them.

## The system

Clockwork is a self-hosted task scheduler. It runs HTTP requests and shell commands on cron schedules, records every attempt, and sends signed webhooks about them.

| Component | What it is |
|---|---|
| `clockwork` server | One Go binary: the REST API under `/api/v1`, the scheduler, the executor that runs tasks, the webhook dispatcher and the retention sweep. It also serves the built web UI. |
| PostgreSQL | All state: tasks, executions, applications and key hashes, webhook endpoints, deliveries. Trusted. |
| Web UI | A React single-page app, served by the server from the same origin. It keeps the admin token in `localStorage`. |
| `clockwork-mcp` | A separate binary that runs on an AI agent's machine, speaks MCP over stdio, and calls the REST API with one application's API key. |
| Task targets | Any HTTP endpoint a task calls. Untrusted: their responses are stored and shown. |
| Webhook receivers | Endpoints that receive signed events. Untrusted. |

[Architecture](../reference/architecture) describes the design, and [Endpoints](../reference/endpoints) lists every API operation.

## Who is trusted with what

| Actor | Credential | Trusted to |
|---|---|---|
| **Operator** | The admin token (`CLOCKWORK_ADMIN_TOKEN`) | Everything: all applications, shell tasks (when enabled), private network targets. Equivalent to a shell on the host when shell tasks are enabled. |
| **Application** | An API key (`cwk_…`), stored as a SHA-256 hash | Its own tasks, executions and webhook endpoints, and nothing else. Not trusted with the server's network position, the host, or other applications. |
| **AI agent** | An application key, through `clockwork-mcp` | The same as that application. Run output and error messages it reads are attacker-controllable, and the agent may be manipulated by them. |
| **Task target or webhook receiver** | None | Nothing. It controls response bodies, headers, status codes, redirects, timing, TLS errors and DNS answers for its own names. |
| **Network attacker** | None | Nothing. Clockwork itself does not terminate TLS: a reverse proxy is expected in front. |

The most important boundary is **application vs. everything else**. An application is an outside party holding an API key. The main things it must never reach are other applications' data, the host, and the server's internal network.

## What Clockwork claims

Each property is something we believe holds and want tested. The tests that cover them are in the `security_test.go` files of each package.

1. **Authentication.** Every `/api/v1` route except `GET /api/v1/openapi.json` needs the admin token or a valid, unrevoked key of an enabled application. `/healthz` and `/readyz` are public and reveal nothing beyond liveness. `/metrics` exists only when `CLOCKWORK_METRICS_TOKEN` is set, and then needs that token, which is refused everywhere else.
2. **Isolation between applications.** An application cannot read, change, run or delete another application's tasks, executions, webhook endpoints or deliveries, or learn that they exist: they answer `404`. This includes list filters, cursors, idempotency keys and statistics.
3. **No shell for applications.** An application can never own, create, trigger or reschedule a shell task, even one the admin created under it. The executor refuses to run one at run time as well.
4. **Applications reach only public addresses.** Application tasks and webhook endpoints cannot connect to loopback, private, link-local, CGNAT, multicast or other non-public addresses, including IPv4-mapped, 6to4, Teredo and NAT64 forms. The check runs on the resolved address at connect time, so DNS names and rebinding should not get around it. Proxy environment variables are ignored. (The operator can switch this off with `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true`, which is out of scope.)
5. **Redirects stay on the same origin.** A task follows redirects only to the same scheme, host and port. Webhook deliveries follow none.
6. **Secrets stay with their origin.** Secret-looking headers, query parameters and environment variables are returned as `********`. Sending the mask back keeps the stored value only if the URL's scheme, host and port are unchanged, so nobody can move a stored secret to a host they control.
7. **Applications cannot exhaust the server.** Request bodies are capped at 1 MiB. Response bodies, headers and error messages are cut off. Per-application limits cover tasks, webhook endpoints, task timeouts and concurrent runs (`CLOCKWORK_APP_MAX_*`). A hanging webhook receiver holds one delivery slot, not the dispatcher.
8. **Webhooks are authentic.** Every delivery is signed with HMAC-SHA256 over `"<t>.<body>"`, keyed with the endpoint's secret, which is returned once. Receivers can reject replays by timestamp and deduplicate on the signed event `id`.
9. **The web UI resists injection.** It is served with a strict Content-Security-Policy (`script-src 'self'`, no inline scripts, `frame-ancestors 'none'`). Task output and other untrusted text is rendered as text.
10. **`clockwork-mcp` cannot act as the admin.** It refuses the admin token. It returns run output and error messages marked as untrusted (`output_untrusted`, `message_untrusted`). Its tool hints mark task creation and changes as open-world or destructive, so MCP clients ask the user. It has no delete tool.

## Where to look

| Area | Code |
|---|---|
| Authentication and the `Principal` | `internal/httpapi/auth.go`, `internal/apps/apps.go` (`Authenticate`, key hashing) |
| Ownership checks per resource | `internal/httpapi/tasks.go`, `executions.go`, `webhooks.go`, `applications.go` (the `owned` helpers and list filters) |
| Validation, secret masking and restoring | `internal/tasks/runnerconfig.go`, `internal/tasks/service.go` |
| Outbound HTTP: address checks, redirects, limits | `internal/runners/http.go` (`isPublic`, `denyPrivateAddr`, `CheckRedirect`) |
| Shell runner and process cleanup | `internal/runners/shell.go`, `shell_unix.go` |
| Run-time checks, claiming, limits | `internal/executor/executor.go` |
| Webhook signing and delivery | `internal/webhooks/webhooks.go`, `dispatcher.go` |
| HTTP server, headers, CSP, request logging | `internal/httpapi/server.go`, `respond.go`, `cmd/clockwork/main.go` |
| SQL | `internal/*/postgres.go` (pgx with parameters throughout) |
| MCP server | `internal/mcpserver/`, `cmd/clockwork-mcp/` |
| Web UI | `web/src/` (`api.ts` holds the token) |
| Deployment defaults | `Dockerfile`, `docker-compose.yml`, `.env.example` |

## Questions we would most like answered

1. **Can an application reach an internal address anyway?** For example through unusual IP notations, IPv6 transition ranges we missed, DNS rebinding between resolution and connect, redirect chains, HTTP/2 or connection reuse, or the webhook path instead of the task path.
2. **Can an application see or touch another application's data** through any endpoint, filter, cursor, idempotency key, statistics query, webhook delivery or redelivery, or by naming an `application_id` in a request body?
3. **Can a stored secret leave its origin**, for example through the URL, a redirect, the response excerpt, an error message, a webhook payload or logs?
4. **Can untrusted text become code** in the web UI, or instructions an AI agent follows despite the untrusted marking?
5. **Can an application exhaust the server** despite the limits: memory, connections, goroutines, database rows or worker slots?
6. **Is anything weak in authentication**, such as timing, key generation, revocation, or the disabled-application check?

## Known gaps and accepted risks

These are documented on the [Security](../guide/security) page. We know about them, so they do not need to be reported, unless you find they are worse than described.

- **No rate limiting.** It is expected in the reverse proxy.
- **Secrets are stored in plain text** in Postgres: task secrets, and webhook signing secrets, which are needed to sign.
- **Masking is name-based.** Secrets in a URL path, a request body, or under a name the rule does not recognise (such as `X-Sig`) are returned in plain text. The rule is deliberately broad; see [Secrets](../guide/tasks#secrets). Before 0.1.2 it missed a plain `key`.
- **The admin token comparison** is constant-time only for tokens of the right length, so its length may be measurable.
- **`setsid`** lets a shell command escape the process-group cleanup. Shell tasks are admin-only.
- **The admin token in `localStorage`** is readable by any script on the origin, which the CSP is meant to prevent.
- **Delivery is at-least-once**, so a task or webhook can run twice.

## Out of scope

- An operator abusing the admin token, or enabling shell tasks and running commands with it.
- Deployments that set `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true`, run without TLS in front, or expose Postgres.
- Denial of service by volume of requests, which is the reverse proxy's job.
- GitHub, GitHub Pages, GHCR and the CI infrastructure. Do not test against them, or against anyone else's Clockwork instance.

## Setting up a test instance

Requires Docker with Compose v2, `curl` and `jq`.

```sh
git clone https://github.com/farhan-hilmy/Clockwork.git && cd Clockwork
git checkout v0.2.0
cp .env.example .env
# In .env: set CLOCKWORK_ADMIN_TOKEN and POSTGRES_PASSWORD (openssl rand -hex 32).
# Optional, to test the shell boundary: CLOCKWORK_ENABLE_SHELL=true
docker compose up -d --build
export CW=http://localhost:8080 ADMIN=<your admin token>
```

Create two applications, each with a key. Each key is shown only once:

```sh
for name in alice bob; do
  id=$(curl -s $CW/api/v1/applications -H "Authorization: Bearer $ADMIN" \
        -H "Content-Type: application/json" -d "{\"name\":\"$name\"}" | jq -r .id)
  curl -s $CW/api/v1/applications/$id/keys -H "Authorization: Bearer $ADMIN" \
       -H "Content-Type: application/json" -d '{"name":"review"}' | jq -r '"\(.application_id) \(.key)"'
done
```

Then, for example, create a task as `alice` and try to read it as `bob`, or point an `alice` task at `http://127.0.0.1:8080/healthz` or `http://169.254.169.254/` and look at the execution's `error`:

```sh
curl -s $CW/api/v1/tasks -H "Authorization: Bearer $ALICE_KEY" -H "Content-Type: application/json" \
  -d '{"name":"probe","runner":{"type":"http","config":{"url":"http://127.0.0.1:8080/healthz"}}}'
curl -s -X POST $CW/api/v1/tasks/<task id>/run -H "Authorization: Bearer $ALICE_KEY"
curl -s "$CW/api/v1/executions?task_id=<task id>" -H "Authorization: Bearer $ALICE_KEY" | jq '.executions[0].error'
```

Useful extras:

- **Logs:** `docker compose logs -f clockwork`. Set `CLOCKWORK_LOG_LEVEL=debug` for more.
- **Database:** `docker compose exec db psql -U clockwork clockwork`.
- **Tests:** the [Development](./development#tests) page shows how to run the unit and Postgres tests, including the existing security tests.
- **Build the MCP binary:** `go build ./cmd/clockwork-mcp`. It reads `CLOCKWORK_URL` and `CLOCKWORK_API_KEY`. See [AI agents (MCP)](../guide/mcp).

## What was done before

An internal review of the whole codebase was done on 2026-11-18, by reading every package against the boundaries above. It found no break in isolation between applications. Its fixes are in [v0.1.0](https://github.com/farhan-hilmy/Clockwork/releases/tag/v0.1.0):

- shell tasks limited to the default application, checked when saved and before each run;
- secrets restored only to the same origin;
- redirects followed only within the same origin;
- header and error-message limits;
- per-application limits;
- a webhook dispatcher that a hanging receiver cannot stall;
- blocked-address errors that no longer reveal the resolved address;
- more non-public IPv6 ranges;
- process-group cleanup after a shell command ends;
- tighter MCP tool hints and untrusted error messages;
- `POSTGRES_PASSWORD` required in Compose;
- the Content-Security-Policy.

Each fix has a test. No external review has been done yet: yours would be the first.
