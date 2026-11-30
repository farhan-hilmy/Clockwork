# Install and run

Clockwork is one container and a Postgres database. Docker Compose runs both.

::: warning Read the security page first
Clockwork has not had an external security review. Read [Security](./security) before exposing it to a network.
:::

## Quick start

Requires Docker with Compose v2.

```sh
git clone https://github.com/farhan-hilmy/Clockwork.git
cd Clockwork
cp .env.example .env
# In .env, set CLOCKWORK_ADMIN_TOKEN and POSTGRES_PASSWORD, for example with:
#   openssl rand -hex 32
docker compose up -d --build
```

Open <http://localhost:8080> and sign in with your admin token.

Compose binds the port to `127.0.0.1` only. To reach Clockwork from other machines, put a TLS-terminating reverse proxy in front of it.

## Released images

Each release publishes a Docker image for `linux/amd64` and `linux/arm64`:

```sh
docker pull ghcr.io/farhan-hilmy/clockwork:0.1.2
```

Tags are the exact version (`0.1.2`), the minor version (`0.1`, which follows patch releases) and `latest`. Compose builds from source by default. To run a released image with it instead, replace the `build:` block of the `clockwork` service in `docker-compose.yml` with `image: ghcr.io/farhan-hilmy/clockwork:0.1.2`. What changed in each release is in the [changelog](https://github.com/farhan-hilmy/Clockwork/blob/main/CHANGELOG.md).

## Where data lives

Task definitions and history live in the `pgdata` volume, so they survive restarts and `docker compose down`. Only `docker compose down -v` deletes them.

Run history and webhook deliveries are kept forever unless you set [`CLOCKWORK_RETENTION`](./configuration).

## Your first task

In the web UI, choose **New task**. Or create one with the API:

```sh
curl -s localhost:8080/api/v1/tasks \
  -H "Authorization: Bearer $CLOCKWORK_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "health-check-api",
    "runner": {"type": "http", "config": {"method": "GET", "url": "https://api.example.com/healthz",
               "headers": {"Authorization": "Bearer abc"}, "expected_status": [200]}},
    "schedule": {"cron": "*/5 * * * *", "timezone": "Asia/Jakarta"},
    "timeout_seconds": 10,
    "retry": {"max_attempts": 3, "backoff_initial_seconds": 5, "backoff_max_seconds": 60}
  }'
```

The task runs every five minutes. Each attempt shows up under **Runs**, with the response status, an excerpt of the body and how long it took. [Tasks and schedules](./tasks) explains every field.

## Check an install end to end

The acceptance check runs the [definition of done](../contributing/definition-of-done#running-the-acceptance-check) against a running server. It needs Go:

```sh
CLOCKWORK_ADMIN_TOKEN=... go run ./scripts/acceptance
```

## Next steps

- [Configuration](./configuration): every environment variable.
- [Applications and API keys](./applications): let another service schedule its own tasks.
- [Webhooks](./webhooks): get notified when runs succeed or fail.
