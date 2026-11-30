# Clockwork

Transcend Beyond the Clock.

Clockwork is a lightweight, self-hosted automation and task scheduling platform for developers. Define an automation once, schedule it, and let Clockwork run it reliably, whether the task belongs to Clockwork itself or to an external application.

**Documentation: <https://farhan-hilmy.github.io/Clockwork/>** (sources in [docs/](docs))

- Runs **HTTP and shell tasks** on cron schedules in any timezone, or on demand.
- **Retries** failures with backoff, survives crashes, and records every attempt with its output.
- Other services integrate as **applications** with their own API keys, isolated from each other and held to limits.
- Sends **signed webhooks** for every run event, and lets **AI agents** manage tasks through an MCP server.
- One Go binary with an embedded web UI, on PostgreSQL.

> **Status: MVP complete, plus MCP, retention and a security pass.** All 16 points of the [definition of done](docs/contributing/definition-of-done.md) pass. Clockwork has had an internal security review but not an external one: read [Security](docs/guide/security.md) before exposing it.

## Quick start

Requires Docker with Compose v2.

```sh
cp .env.example .env
# In .env, set CLOCKWORK_ADMIN_TOKEN and POSTGRES_PASSWORD, for example with:
#   openssl rand -hex 32
docker compose up -d --build
```

Open <http://localhost:8080> and sign in with your admin token.

## Documentation

| | |
|---|---|
| [Install and run](docs/guide/getting-started.md) | Quick start, first task, acceptance check |
| [Configuration](docs/guide/configuration.md) | Every environment variable |
| [Upgrading](docs/guide/upgrading.md) | Migrations, breaking changes, retention |
| [Tasks and schedules](docs/guide/tasks.md) | Runners, cron, timezones, misfires, secrets |
| [Runs and retries](docs/guide/runs.md) | Statuses, retries, at-least-once delivery |
| [Applications and API keys](docs/guide/applications.md) | Integrating another service |
| [Webhooks](docs/guide/webhooks.md) | Events, signatures, retries |
| [AI agents (MCP)](docs/guide/mcp.md) | `clockwork-mcp` setup and tools |
| [Security](docs/guide/security.md) | What Clockwork protects against, and what it doesn't |
| [Troubleshooting](docs/guide/troubleshooting.md) | Common errors and fixes |
| [API overview](docs/reference/api.md) | Authentication, endpoints, errors. Full reference: `GET /api/v1/openapi.json` |
| [Architecture](docs/reference/architecture.md) | Design, semantics, milestones |
| [Development](docs/contributing/development.md) | Running from source, tests, CI, these docs |

## License

[Apache License 2.0](LICENSE). Changes are listed in the [changelog](CHANGELOG.md).
