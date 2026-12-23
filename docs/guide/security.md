# Security

::: warning Review status
An internal review of the whole codebase was done on 2026-11-18. It found no break in isolation between applications, and every finding was fixed or is listed under [Not handled by Clockwork](#not-handled-by-clockwork). It was not an external audit: have one done before exposing Clockwork to an untrusted network. The [security review brief](../contributing/security-review) is the starting point for a reviewer.

To report a vulnerability, follow the [security policy](https://github.com/farhan-hilmy/Clockwork/blob/main/SECURITY.md): privately, not in a public issue.
:::

## Tokens

Every API call requires a token. The admin token has full access: treat it like a root password. Application API keys only reach their own application, and are stored as SHA-256 hashes.

Compose binds the port to `127.0.0.1`. Put a TLS-terminating reverse proxy in front before exposing Clockwork to a network.

## Check-in URLs

[Check-in URLs](./check-ins) are the one part of the API that needs no bearer token: the secret in the path is the credential.

- The token has 256 random bits and is stored as a SHA-256 hash.
- An answer never describes the monitor, so a leaked URL lets someone add check-ins to one monitor and nothing more.
- Request logs keep only the token's first 10 characters.
- Each monitor accepts 30 check-ins a minute. Bodies are capped at 4 KiB and messages at 1 KiB.

If AI providers or other hosts must reach Clockwork from the internet, expose **only** `/api/v1/check-ins/`, as the [tunnel recipe](./check-ins#reaching-clockwork-from-the-internet) does, and keep the UI and the rest of the API private.

## Shell tasks

Shell tasks run arbitrary commands as the Clockwork process user, with access to anything that user can reach.

- They are disabled unless `CLOCKWORK_ENABLE_SHELL=true`.
- Only the default `app_clockwork` application can have them: an application can never own, trigger or reschedule a shell task, even one the admin creates. The executor checks this again before each run.
- When a command ends, its whole process group is killed.
- The Docker image runs as an unprivileged user (uid 10001).

## Outbound HTTP

HTTP tasks can reach anything the server can reach, including internal services and cloud metadata endpoints.

- **Application tasks and webhook endpoints** are refused loopback, link-local, private and other non-public targets by default, including IPv6 ranges that can reach IPv4 (6to4, Teredo, NAT64). An application can read its executions' output, so without this restriction an API key would be a way to read internal services. Set `CLOCKWORK_APP_HTTP_ALLOW_PRIVATE=true` only if your applications are trusted to reach your internal network.
- **Operator tasks** may reach private targets, unless `CLOCKWORK_HTTP_DENY_PRIVATE=true`, which refuses them for every task.
- Both checks run on the resolved address at connect time, so DNS names pointing inward are refused too. Outbound proxies are not used.
- **Redirects are followed only within the same scheme, host and port.** A redirect to another origin is recorded as the response and not followed, so a target cannot steer a request, its headers or its body elsewhere. Webhook deliveries follow no redirects.

## Secrets

Secrets in task headers, query parameters and shell environment are stored in plain text in Postgres, and masked as `********` in API responses.

- Sending the mask back keeps the stored value only while the URL's scheme, host and port stay the same; changing them requires entering the secret again.
- Secrets placed in a URL path or request body are not masked: put them in headers.
- Response bodies and command output are stored as excerpts, so don't have tasks print secrets.

## Limits

Applications are limited so one cannot exhaust the server: `CLOCKWORK_APP_MAX_TASKS`, `CLOCKWORK_APP_MAX_WEBHOOKS`, `CLOCKWORK_APP_MAX_TIMEOUT`, `CLOCKWORK_APP_MAX_RUNNING` and `CLOCKWORK_APP_MAX_MONITORS` (see [Configuration](./configuration#application-limits)). The operator's default application is exempt.

## Web UI

The web UI is served with a strict Content-Security-Policy (same-origin scripts and styles only, no framing), which limits what any future injection bug could do with the admin token kept in the browser.

## AI agents

`clockwork-mcp` refuses the admin token and marks run output, error messages and check-in messages as untrusted. See [AI agents (MCP)](./mcp#run-output-is-untrusted).

## Not handled by Clockwork

- **Request rate limiting.** Apply it in your reverse proxy, for example on `POST /api/v1/tasks/{id}/run`.
- **`setsid`.** A shell command that detaches itself with `setsid` escapes the process-group cleanup. Shell tasks are admin-only.
- **Masking by name.** Only secret-looking names are masked; see [Secrets](./tasks#secrets) for the rule. A secret under an unusual name, such as `X-Sig`, is returned as is.
