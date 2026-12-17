# Running several instances

You can run several Clockwork instances against one Postgres database. If one instance dies or loses the database, the others keep scheduling and running tasks, and the runs it held are retried elsewhere. Several instances also share the work, so you can add workers by adding instances.

There is no leader and nothing to configure for it. Every instance runs everything: the API, the scheduler, the workers, webhook delivery and retention. They coordinate through the database.

## Set it up

1. **Point every instance at the same database**, with the same configuration: the same `CLOCKWORK_ADMIN_TOKEN`, `CLOCKWORK_METRICS_TOKEN`, application limits, retention and runner settings. Instances with different settings would treat the same task differently depending on which one claims it.
2. **Run the same version everywhere.** See [Upgrades](#upgrades) for rolling upgrades.
3. **Put a load balancer in front of the API.** Any instance can answer any request, so no sticky sessions are needed. Use `GET /readyz` as its health check: it answers 503 while an instance can't reach the database, so the load balancer stops sending it requests.
4. **Keep the hosts' clocks in sync** with NTP. See [below](#keep-clocks-in-sync).
5. **Size the database for it.** Each instance opens its own connection pool, so the database sees roughly that many connections times the number of instances.

`CLOCKWORK_WORKERS` is per instance: three instances with 4 workers run up to 12 tasks at once. The [application limits](./configuration#application-limits) are for the whole deployment: with `CLOCKWORK_APP_MAX_RUNNING=2`, an application runs at most two tasks at once across all instances.

## What happens when an instance fails

| What happens | Effect |
| -- | -- |
| An instance crashes or is killed | Its runs hold leases it no longer renews. Within about 45 seconds (the 30 s lease, plus up to 15 s until the next recovery sweep), another instance marks them `interrupted` and retries them if attempts remain. Scheduling never stops: the other instances keep queueing runs. |
| An instance loses the database | It can't renew its leases, so it stops its own runs 25 seconds after the last renewal, 5 seconds before the leases expire. Another instance then recovers and retries them. So the old attempt has stopped before the retry starts. Its `/readyz` answers 503 meanwhile, and it carries on by itself once the database is back. |
| An instance is shut down (SIGTERM) | It stops claiming, lets its runs finish within `CLOCKWORK_SHUTDOWN_TIMEOUT`, then interrupts the rest and queues their retries. Other instances pick those up. |
| Two instances want the same work | Only one gets it. Each scheduled occurrence is queued once, each queued run starts once, and each webhook delivery is sent by one instance at a time. `concurrency_policy: forbid` and `CLOCKWORK_APP_MAX_RUNNING` hold across instances. |

Execution is at least once, as with one instance. A run is retried after a crash only if its task allows more attempts, and a task that was halfway through when its instance died may have had side effects. Make tasks safe to repeat; [Runs and retries](./runs) describes the headers and variables that tell a receiver which attempt it is seeing.

## Keep clocks in sync

Instances write leases with their own clock and check other instances' leases with theirs. An instance that loses the database stops its runs 5 seconds before their leases expire by its own clock. If another instance's clock runs more than about 5 seconds ahead, it could start the retry before the old attempt has stopped.

Ordinary NTP keeps hosts within milliseconds, far inside that margin. Clockwork checks:

- At startup it compares its clock with the database's and logs the difference. Above 1 second it logs a warning: `this host's clock differs from the database's by more than 1s`.
- `clockwork_clock_skew_seconds` keeps measuring it. See [Monitoring](./monitoring) for an alert.

## Upgrades

The first upgraded instance applies any new database migrations at startup, inside a lock, so instances starting together are safe. So far, every migration has only added tables, columns and indexes, so older instances keep working against the upgraded schema during a rolling upgrade. Check the **Upgrading** notes in the [changelog](https://github.com/farhan-hilmy/Clockwork/blob/main/CHANGELOG.md) before a rolling upgrade; a release that can't be rolled will say so there.

To roll: stop one instance (it finishes or hands over its runs, as above), start it on the new version, wait until its `/readyz` answers 200, then do the next one.

## Monitoring several instances

Scrape every instance. Sum the counters across instances, and take the `max` of the gauges read from the database: every instance reports the same shared state. `clockwork_database_up` and `clockwork_clock_skew_seconds` are about one instance, so alert on each instance separately. The [Monitoring](./monitoring) page lists every metric and has example alerts.

## How it was tested

- Postgres tests run several schedulers and several worker pools against one database. They check that each occurrence is queued once, each run starts once, `forbid` and the per-application limit hold across instances, and an instance that can't renew its leases stops its runs before they expire.
- A live test ran two instances, one of them connected through [Entropy](https://github.com/farhan-hilmy/Entropy) so its database connection could be cut. That instance was running a 50-second task when it lost the database for 60 seconds. It stopped the task 25 seconds after its last lease renewal. The other instance recovered it 11 seconds later and started the retry a second after that, which succeeded; the task's endpoint never saw two attempts at once. Meanwhile, 22 runs sent to the healthy instance during and after the outage all succeeded.
