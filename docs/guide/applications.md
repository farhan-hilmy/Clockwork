# Applications and API keys

Other services integrate with Clockwork as **applications**. Each application has its own API keys, and only ever sees its own tasks, executions and webhooks. The operator's tasks belong to the built-in default application, `app_clockwork`.

## Two kinds of token

Every `/api/v1` request needs `Authorization: Bearer <token>`. The token is either:

- **the admin token** (`CLOCKWORK_ADMIN_TOKEN`): full access, used by the web UI and operators;
- **an application API key** (`cwk_…`): access to that application's own tasks and executions only.

## Integrating an application

1. **Register it and create a key**, in the UI under **Integrations** or with the admin token (`POST /api/v1/applications`, then `POST /api/v1/applications/{id}/keys`). The key is shown once. Clockwork stores only its SHA-256 hash.
2. **Call the API** with `Authorization: Bearer cwk_…`. The application's tasks always belong to it, so it omits `application_id`.
3. **Retry safely.** To retry `POST /tasks/{id}/run` after a timeout, send an `Idempotency-Key` header (up to 255 printable ASCII characters, unique per application). A repeat returns the original execution with `200` and `Idempotent-Replayed: true`. The same key on a different task answers `409`. Task names are unique per application, so a retried create answers `409` rather than creating a duplicate.
4. **Rotate keys** by creating a new one, deploying it, then revoking the old one.

[examples/integration](https://github.com/farhan-hilmy/Clockwork/tree/main/examples/integration) is a small client that follows these patterns.

## What an application can and cannot do

- It sees only its own tasks and executions. Anything else answers `404`, as if it did not exist.
- It cannot use the shell runner, or call the `/applications` endpoints (`403`).
- Its HTTP tasks and webhook endpoints may only reach public addresses, unless `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true`.
- It is held to the [application limits](./configuration#application-limits): number of tasks and webhooks, task timeout, and runs at once.

## Disabling an application

Disabling an application refuses its keys (`403 application_disabled`) and stops scheduling its tasks until it is re-enabled. Deleting it requires that it owns no tasks.

## AI agents

[clockwork-mcp](./mcp) gives an AI agent an application's view of Clockwork, using that application's API key.
