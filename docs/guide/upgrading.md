# Upgrading

Pull the new version and run `docker compose up -d --build`. Back up the database first.

Database migrations run automatically at startup, inside a lock, so several instances starting together are safe. All migrations so far only add tables, columns and indexes:

| Migration | Adds |
|---|---|
| `00001_init` | applications, tasks, executions |
| `00002_execution_run_after` | `executions.run_after`, for retry backoff |
| `00003_app_credentials` | application API keys |
| `00004_webhooks` | webhook endpoints and the delivery outbox |
| `00005_retention_indexes` | indexes for the retention sweep |
| `00006_running_by_application` | an index for the per-application running limit |

## Upgrading past the 2026-11-18 security fixes

- **`POSTGRES_PASSWORD` must now be set in `.env`.** Compose no longer falls back to `clockwork`. If your database was created with that default, set `POSTGRES_PASSWORD=clockwork` to keep using it, then change the password in Postgres when convenient.
- **Shell tasks owned by an application stop running.** They fail with a `config` error. Move them to the default application, or turn them into HTTP tasks.
- **Application tasks with a timeout above `CLOCKWORK_APP_MAX_TIMEOUT`** (5 minutes by default) are cut off at that limit, and have to be lowered before they can be edited.

## Retention

Run history and webhook deliveries are kept forever unless you set `CLOCKWORK_RETENTION`, for example `90d`. With it set, a background sweep deletes finished history older than that, a minute after startup and then hourly, in batches of 1,000 rows. The setting is off by default, so upgrading never deletes data on its own. Once old runs are deleted, their `Idempotency-Key` values can be used again.
