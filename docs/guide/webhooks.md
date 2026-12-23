# Webhooks

An application, or the operator for any application, registers endpoints that receive its events as signed JSON `POST`s. Manage them in the UI under **Integrations**, or with `/api/v1/webhooks`.

## Events

| Event | When |
|---|---|
| `execution.started` | A worker starts an attempt. |
| `execution.succeeded` | An attempt succeeded. |
| `execution.retrying` | An attempt failed and the next one is queued. |
| `execution.failed` | An attempt failed and no attempt follows. |
| `execution.interrupted` | Shutdown or a lost worker interrupted an attempt. It may be retried. |
| `execution.skipped` | A run was skipped: `concurrency_policy=forbid` and another run was active. |
| `monitor.late` | A [monitor](./check-ins) missed its deadline: no check-in arrived, or a started run never finished. |
| `monitor.failed` | A monitored job checked in with `fail`. |
| `monitor.recovered` | A monitored job succeeded again after being late or failed. |
| `webhook.test` | You asked for one with `POST /webhooks/{id}/test`. |

An endpoint with an empty `events` list gets every event, including event types added in later versions, so switch on `type` and ignore types you don't handle. Pausing an endpoint holds its deliveries until it is resumed.

## The request

```http
POST /your/endpoint HTTP/1.1
Content-Type: application/json
Clockwork-Event: execution.failed
Clockwork-Event-Id: evt_…
Clockwork-Delivery: dlv_…
Clockwork-Signature: t=1763452800,v1=5d41402abc4b2a76b9719d911017c592…

{"id": "evt_…", "type": "execution.failed", "created_at": "…", "application_id": "…", "data": {"execution": {…}}}
```

For `execution.*` events, `data.execution` is the execution as the API returns it, at the moment of the event. For `monitor.*` events, `data` has `monitor`, `previous_state`, the `check_in` that caused the event (for `failed` and `recovered`), and for `late` the missed `deadline` and a `reason` (`missed` or `unfinished`).

## Verifying the signature

The signing secret is returned once, when you create the endpoint. `POST /webhooks/{id}/rotate-secret` replaces it, effective immediately.

1. Read `t` and `v1` from `Clockwork-Signature`.
2. Compute HMAC-SHA256 of `"<t>.<raw body>"`, keyed with the endpoint's secret, as lowercase hex.
3. Compare it with `v1` in constant time, and reject timestamps older than a few minutes.
4. Only then parse the body.

**Deduplicate on the event `id` in the body**, which the signature covers. The headers are informational and not signed. [examples/webhook-receiver](https://github.com/farhan-hilmy/Clockwork/tree/main/examples/webhook-receiver) is a complete receiver in Go.

## Retries

- Any answer other than 2xx, a redirect, or no answer within 10 seconds is a failure.
- Failures are retried after 10s, 30s, 2m, 10m, 30m, 1h, 3h, 6h and 15h, for 10 attempts, then the delivery is marked `failed`.
- The delivery log records every attempt's status code, error and the start of the response. Any delivery can be sent again with `POST /webhooks/{id}/deliveries/{deliveryID}/redeliver`.

## Ordering and duplicates

Delivery is at-least-once and not ordered. Use `data.execution.status` and timestamps, not arrival order.

## Address rules

Endpoints follow the same rule as HTTP tasks: application endpoints must be public addresses unless `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true`. See [Security](./security).
