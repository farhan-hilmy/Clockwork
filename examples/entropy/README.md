# Chaos experiments with Entropy

[Entropy](https://github.com/farhan-hilmy/Entropy) breaks a service's dependencies on purpose and checks how the service copes. This folder holds an Entropy config with four experiments for Clockwork, and `probe`, a small Go program (standard library only) the experiments use to check Clockwork end to end.

Entropy runs a proxy in front of each dependency and Clockwork connects through it, so Entropy can cut, slow or flap the connection:

```
Clockwork ──> 127.0.0.1:15432 (Entropy) ──> Postgres on 5432
Clockwork ──> 127.0.0.1:19100 (Entropy) ──> probe receiver on 9100   (webhooks)
```

## The experiments

| Experiment | Fault | What must hold |
| -- | -- | -- |
| `postgres-outage-clockwork` | Postgres refuses connections for 30 s | `/readyz` answers 503 within 3 s; `/healthz` stays 200; a run succeeds again within 30 s of Postgres coming back, with no restart |
| `postgres-latency-clockwork` | every Postgres reply delayed 5 s, for 30 s | `/readyz` gives up after its 2 s timeout and answers 503 instead of hanging; `/healthz` stays 200; runs succeed once the delay is gone |
| `postgres-flap-clockwork` | Postgres drops every 5 s, for 40 s | `/healthz` stays 200 throughout; runs succeed afterwards: the pool replaces the cut connections |
| `receiver-outage-clockwork` | the webhook receiver refuses connections for 30 s | a test event sent meanwhile is kept and retried, and is delivered once the receiver is back. Nothing is lost |

`probe` has one subcommand per check. Each prints what it saw and exits 0 only when Clockwork behaved:

- `probe run` creates the task `entropy-probe` if it doesn't exist (an HTTP task that calls Clockwork's own `/healthz`), runs it now, and waits up to 25 s for it to succeed. This covers the API, the database, a worker and the runner in one go.
- `probe webhook-send` creates the webhook `entropy-probe` if it doesn't exist, pointing at the receiver's proxy, and queues a `webhook.test` event to it.
- `probe webhook-deliver` does the same, then waits until that event is delivered. It also prints how long the send itself took (`send: (204) - 13 ms`), from the dispatcher picking up the delivery to the receiver's answer. Before each run, Entropy checks that Clockwork really goes through the proxy by timing a trigger with and without 1.5 s of extra latency. It compares that printed time, because the command's total time also counts `go run`'s startup and the dispatcher's 1 s polling, which would hide the latency.
- `probe webhook-check` lists that webhook's deliveries and exits 0 when none is pending or failed. While a delivery is waiting for a retry it prints `still retrying`.
- `probe receiver` is the webhook receiver: it answers 204 to every event.

## Run it

You need Go, Docker (or Podman), and Entropy (`entropy.exe` or `entropy`, built from its repository). The commands below are for a POSIX shell; on Windows use `set` or `$env:` for the environment variables.

1. Start Postgres with its port published on the host:

   ```sh
   docker run -d --name clockwork-chaos-pg -e POSTGRES_PASSWORD=dev -e POSTGRES_DB=clockwork -p 5432:5432 postgres:17
   ```

   If 5432 is taken, publish another port and change `upstream: auto:5432` in `entropy.yaml` to match.

2. Start Entropy from this folder. The probe commands inherit its environment, so it needs the admin token:

   ```sh
   cd examples/entropy
   export CLOCKWORK_ADMIN_TOKEN=$(openssl rand -hex 32)
   entropy up -config entropy.yaml       # UI at http://127.0.0.1:7400
   ```

3. In a second terminal, from the repository root, start the webhook receiver:

   ```sh
   go run ./examples/entropy/probe receiver
   ```

4. In a third terminal, from the repository root, start Clockwork pointed at the **proxy** address, with the same admin token:

   ```sh
   export CLOCKWORK_ADMIN_TOKEN=...   # the same value as in step 2
   CLOCKWORK_DATABASE_URL="postgres://postgres:dev@127.0.0.1:15432/clockwork?sslmode=disable" \
   CLOCKWORK_HTTP_ADDR=127.0.0.1:18090 \
   go run ./cmd/clockwork
   ```

   The webhook points at `127.0.0.1`, which only the default application may use. The probe uses the admin token, so its webhook belongs to the default application.

5. Run the experiments in the Entropy UI (**Experiments → Run**), or ask an AI agent that has Entropy's MCP server to run them. Each takes one to three minutes, and the run page shows every request and its result on a timeline.

You can try a probe by hand first (from `examples/entropy`, with `CLOCKWORK_ADMIN_TOKEN` and `CLOCKWORK_URL=http://127.0.0.1:18090` set):

```sh
go run ./probe run            # run succeeded: exe_... in 775 ms
go run ./probe webhook-send   # test event queued: dlv_...
go run ./probe webhook-check  # deliveries: delivered=1 pending=0 failed=0
```

## Results

All four experiments passed against Clockwork 0.2.0 (Windows 11, Postgres 17 in Podman):

| Experiment | What happened |
| -- | -- |
| `postgres-outage-clockwork` | all 5 `/readyz` checks answered 503 within 3 s; all 5 `/healthz` checks answered 200 within 1 s; the first run after the outage succeeded straight away |
| `postgres-latency-clockwork` | all 5 `/readyz` checks answered 503 within 3 s (the 2 s timeout), none hung; `/healthz` stayed 200; the first run afterwards succeeded |
| `postgres-flap-clockwork` | all 8 `/healthz` checks answered 200 within 1 s while connections were cut every 5 s; the first run afterwards succeeded, with no restart |
| `receiver-outage-clockwork` | the test event sent during the outage was still `pending` with a failed attempt 12 s later; it was delivered within 20 s of the receiver coming back, on its third attempt (sent, then retried after 10 s and 30 s) |

Entropy's route checks confirmed each fault reached Clockwork. With 1.5 s of latency on the proxy, `/readyz` took 1503 ms instead of 6 ms, and a webhook send took 1537 ms instead of 10 ms.

## Notes

- A fault applies to every program on the machine that connects through the proxy, not only to Clockwork. Faults are timed and removed afterwards; **Stop all faults** in the Entropy UI ends them at once.
- `probe` leaves the task and the webhook in place, so runs and deliveries add up in their history. Delete them in the UI when you are done.
- To watch the same failures from the outside, set `CLOCKWORK_METRICS_TOKEN` and scrape `/metrics` during a run: `clockwork_database_up` drops to 0 during the Postgres outage, and `clockwork_webhook_deliveries_total{outcome="retrying"}` goes up during the receiver outage. See [Monitoring](https://farhan-hilmy.github.io/Clockwork/guide/monitoring).
