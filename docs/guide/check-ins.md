# Check-ins

Some jobs run outside Clockwork: a ChatGPT or Claude scheduled task, a Claude Code routine, cron on another machine, a CI job. A **monitor** lets Clockwork watch them anyway. The job calls a secret **check-in URL** when it runs, and Clockwork alerts you when a check-in is late or reports a failure.

Clockwork doesn't need to trust the job to report its own problems. A job that never starts, crashes, or loses its network sends nothing, and that missing check-in is what raises the alert.

## Create a monitor

In the web UI, open **Monitors** and click **New monitor**. Or use the API:

```sh
curl -X POST http://localhost:8080/api/v1/monitors \
  -H "Authorization: Bearer $CLOCKWORK_API_KEY" -H "Content-Type: application/json" \
  -d '{"name": "Nightly report (ChatGPT task)", "cron": "0 9 * * *", "timezone": "Europe/Berlin"}'
```

The answer includes `check_in_url`, for example `https://clockwork.example.com/api/v1/check-ins/cki_…`. **It is shown only once.** Clockwork stores a hash of the token, not the token itself. If you lose the URL, use **New URL** (`POST /monitors/{id}/rotate-token`) to get a new one. The old URL stops working immediately.

Set [`CLOCKWORK_PUBLIC_URL`](./configuration#server) to the address the job will use to reach Clockwork. Without it, `check_in_url` is only the path, and you add the host yourself.

### When the job is expected

Give exactly one of these:

| Field | Use it for |
|---|---|
| `cron` + `timezone` | Jobs that run at fixed times, such as `0 9 * * 1-5`. Uses the same cron syntax and DST rules as [tasks](./tasks). |
| `interval_seconds` | Jobs that run about every N seconds (1 minute to 35 days), whose exact time drifts. ChatGPT tasks are an example. |

Two more settings:

- `grace_seconds` (default 10 minutes, 1 minute to 7 days): how late a check-in may arrive before the monitor goes late. AI schedulers are not punctual, and a model run can take minutes, so be generous.
- `max_runtime_seconds` (default 1 hour): after a `start` check-in, how long the job may run before it counts as late.

A new monitor is counted from its creation, as if it had just checked in. If the job never calls the URL, you hear about it.

## Check in

| Request | Means |
|---|---|
| `GET` or `POST /api/v1/check-ins/{token}` | The job succeeded. |
| `GET` or `POST /api/v1/check-ins/{token}/start` | The job started. Optional: it lets Clockwork notice a job that starts and then hangs. |
| `GET` or `POST /api/v1/check-ins/{token}/fail` | The job failed. Clockwork alerts at once. |

No `Authorization` header is needed: the token in the URL is the credential. The answer is `{"ok": true}` and never says anything about the monitor.

You can attach a short message (up to 1 KiB, kept as plain text) and a duration:

```sh
# A POST body becomes the message.
curl -fsS -m 10 --retry 3 --data-raw "42 rows exported" https://clockwork.example.com/api/v1/check-ins/cki_…

# Or as JSON.
curl -fsS -m 10 -H "Content-Type: application/json" \
  -d '{"message": "quota exceeded", "duration_ms": 5400}' https://clockwork.example.com/api/v1/check-ins/cki_…/fail

# GET works for tools that can only open a URL.
curl -fsS "https://clockwork.example.com/api/v1/check-ins/cki_…?msg=done"
```

When a `start` came first, Clockwork measures the duration itself.

A job that already has an application [API key](./applications) can check in with `POST /api/v1/monitors/{id}/check-ins` and a body like `{"kind": "fail", "message": "…"}` instead.

### Recipes

**A shell job.** Report success only if the job succeeded, and report failure otherwise:

```sh
URL=https://clockwork.example.com/api/v1/check-ins/cki_…
curl -fsS -m 10 "$URL/start"
if ./backup.sh > /tmp/backup.log 2>&1; then
  curl -fsS -m 10 --retry 3 "$URL"
else
  tail -c 1000 /tmp/backup.log | curl -fsS -m 10 --retry 3 --data-binary @- "$URL/fail"
fi
```

**A ChatGPT scheduled task.** End the task's instructions with a step like this:

> When you have finished, open this link exactly once: https://clockwork.example.com/api/v1/check-ins/cki_…?msg=done
> If you could not complete the task, open https://clockwork.example.com/api/v1/check-ins/cki_…/fail?msg=REASON instead, with REASON replaced by a few words.

Use an interval monitor with a generous grace period, because the time of a ChatGPT task drifts. Check in the first runs: if the model can't open links in your setup, the monitor goes late, which is the right signal.

**A Claude Code routine or a scheduled Claude task.** Add a final step to the prompt:

> As the last step, run `curl -fsS -m 10 --retry 3 https://clockwork.example.com/api/v1/check-ins/cki_…` if everything succeeded, or `curl -fsS -m 10 --data-raw "<what went wrong>" https://clockwork.example.com/api/v1/check-ins/cki_…/fail` if it did not.

The routine's environment must allow outbound requests to your Clockwork host.

## States and alerts

| State | Meaning |
|---|---|
| `new` | Created, no check-in yet. |
| `up` | The last check-in was a success, and the next one is not overdue. |
| `running` | A `start` arrived; waiting for success or failure. |
| `late` | The deadline passed with no check-in. |
| `failed` | The last check-in was a failure. |

A paused monitor (`enabled: false`) never alerts, and refuses check-ins with `409`.

Alerts are [webhook](./webhooks) events, sent to the monitor's application:

| Event | When |
|---|---|
| `monitor.late` | The deadline passed without a check-in: a missed run (`reason: missed`), or a run that started and never finished (`reason: unfinished`). Sent once per incident. |
| `monitor.failed` | A `fail` check-in arrived. |
| `monitor.recovered` | A success arrived while the monitor was late or failed. |

`data` carries the `monitor`, the `check_in` that caused the event (when there was one), and `previous_state`. Prometheus can alert as well: see [Monitoring](./monitoring#monitors).

## Reaching Clockwork from the internet

ChatGPT and Claude run in their providers' clouds, so they can only reach a Clockwork with a public address. **Expose only the check-in path**, `/api/v1/check-ins/`. Keep the UI and the rest of the API private.

The rest of the API is protected by tokens, but Clockwork has not had an external security review (see [Security](./security)). Making only the check-in path public keeps that surface small.

### With a Cloudflare Tunnel

A tunnel needs no open port on your machine. Assuming your domain is on Cloudflare and Clockwork listens on `localhost:8080`:

```sh
cloudflared tunnel login                      # once, in your browser
cloudflared tunnel create clockwork
cloudflared tunnel route dns clockwork clockwork.example.com
```

`~/.cloudflared/config.yml`:

```yaml
tunnel: clockwork
credentials-file: /home/you/.cloudflared/<tunnel-id>.json
ingress:
  # Only check-ins pass. Everything else answers 404 at Cloudflare's edge.
  - hostname: clockwork.example.com
    path: ^/api/v1/check-ins/
    service: http://localhost:8080
  - service: http_status:404
```

```sh
cloudflared tunnel run clockwork
```

Then set `CLOCKWORK_PUBLIC_URL=https://clockwork.example.com` and restart Clockwork. Check the result:

```sh
curl -i https://clockwork.example.com/api/v1/tasks              # 404 from the tunnel
curl -i https://clockwork.example.com/api/v1/check-ins/cki_nope  # 404 from Clockwork: unknown token
```

### With a reverse proxy

The same rule in nginx:

```nginx
location /api/v1/check-ins/ {
    proxy_pass http://127.0.0.1:8080;
    limit_except GET POST { deny all; }
}
location / { return 404; }
```

## Keeping URLs secret

- Anyone with the URL can send check-ins for that one monitor. They can't read or change anything.
- Don't paste the URL into chats, tickets or documents that generate link previews. A previewer that opens the URL would record a false success.
- Requests to Clockwork log only the first characters of the token.
- Each monitor accepts at most 30 check-ins a minute. More are answered with `429`.
- Rotate the URL if it leaks.

## Limits

- An application can have at most [`CLOCKWORK_APP_MAX_MONITORS`](./configuration#application-limits) monitors (100 by default). The default application has no limit.
- Check-in history is deleted with the rest of the history under [`CLOCKWORK_RETENTION`](./configuration#execution).
- Monitors of a [disabled application](./applications) are not checked, and their check-ins answer `403`.
