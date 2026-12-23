import { useState, type FormEvent } from "react";
import { api, ApiError, DEFAULT_APP_ID, type Application, type Monitor, type MonitorState } from "../api";
import { formatDateTime, formatDuration, localTimezone, relativeTime } from "../format";
import { useAsync } from "../hooks";
import { Badge, Button, Card, ConfirmDialog, EmptyState, ErrorState, Field, PageHeader, Spinner, inputClass } from "../ui";
import { OneTimeSecret } from "./Webhooks";

export const monitorTone: Record<MonitorState, "ok" | "danger" | "info" | "warn" | "neutral"> = {
  new: "neutral",
  up: "ok",
  running: "info",
  late: "danger",
  failed: "danger",
};

/** Describes a monitor's expected schedule in a few words. */
export function scheduleSummary(m: Pick<Monitor, "cron" | "timezone" | "interval_seconds">): string {
  if (m.cron) return `${m.cron}${m.timezone && m.timezone !== "UTC" ? ` (${m.timezone})` : " (UTC)"}`;
  const s = m.interval_seconds ?? 0;
  if (s % 86400 === 0) return `every ${s / 86400}d`;
  if (s % 3600 === 0) return `every ${s / 3600}h`;
  return `every ${Math.round(s / 60)}m`;
}

/** Jobs that run elsewhere (AI scheduled tasks, cron on other machines) and check in. */
export function Monitors() {
  const monitors = useAsync(() => api.listMonitors(), []);
  const apps = useAsync(() => api.applications(), []);
  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<{ label: string; url: string } | null>(null);
  const appName = (id: string) => (apps.status === "ready" ? apps.data.find((a) => a.id === id)?.name : undefined) ?? id;

  return (
    <>
      <PageHeader
        title="Monitors"
        subtitle="Jobs that run outside Clockwork, such as ChatGPT or Claude scheduled tasks and cron on other machines. Each one calls its check-in URL when it runs; Clockwork alerts when a check-in is late or reports a failure."
        actions={
          !creating && (
            <Button variant="primary" onClick={() => setCreating(true)}>
              + New monitor
            </Button>
          )
        }
      />
      {secret && <CheckInUrl label={secret.label} url={secret.url} onDismiss={() => setSecret(null)} />}
      {creating && (
        <NewMonitor
          apps={apps.status === "ready" ? apps.data : []}
          onCreated={(m) => {
            setCreating(false);
            setSecret({ label: `Check-in URL for ${m.name}.`, url: m.check_in_url ?? "" });
            monitors.reload();
          }}
          onCancel={() => setCreating(false)}
        />
      )}
      {monitors.status === "loading" && <Spinner />}
      {monitors.status === "error" && <ErrorState error={monitors.error} onRetry={monitors.reload} />}
      {monitors.status === "ready" && monitors.data.length === 0 && !creating && (
        <Card>
          <EmptyState
            title="No monitors yet"
            body="Create a monitor for a job that runs somewhere else. You get a secret URL; the job calls it when it finishes, and Clockwork tells you when it does not."
            action={
              <Button variant="primary" onClick={() => setCreating(true)}>
                + New monitor
              </Button>
            }
          />
        </Card>
      )}
      {monitors.status === "ready" &&
        monitors.data.map((m) => (
          <MonitorCard
            key={m.id}
            monitor={m}
            appName={appName(m.application_id)}
            onChange={monitors.reload}
            onRotated={(r) => setSecret({ label: `New check-in URL for ${r.name}. The old one no longer works.`, url: r.check_in_url ?? "" })}
          />
        ))}
    </>
  );
}

/** Shows a new check-in URL once, with ready-to-paste snippets. */
function CheckInUrl({ label, url, onDismiss }: { label: string; url: string; onDismiss: () => void }) {
  return (
    <div className="flex flex-col gap-2">
      <OneTimeSecret label={label} value={url} onDismiss={onDismiss} />
      <div className="rounded-md border border-line px-3 py-2 text-xs text-fg-2">
        <p className="mb-1">Call it when the job finishes (GET or POST; a POST body becomes the message):</p>
        <code className="block break-all font-mono text-[11px]">curl -fsS -m 10 --retry 3 {url}</code>
        <p className="mt-2 mb-1">Optional: {"/start"} when it begins and {"/fail"} when it fails.</p>
        <code className="block break-all font-mono text-[11px]">curl -fsS -m 10 {url}/start</code>
        <code className="block break-all font-mono text-[11px]">curl -fsS -m 10 --data-raw "what went wrong" {url}/fail</code>
      </div>
    </div>
  );
}

function NewMonitor({ apps, onCreated, onCancel }: { apps: Application[]; onCreated: (m: Monitor) => void; onCancel: () => void }) {
  const [appId, setAppId] = useState(DEFAULT_APP_ID);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [kind, setKind] = useState<"cron" | "interval">("cron");
  const [cron, setCron] = useState("0 9 * * *");
  const [timezone, setTimezone] = useState(localTimezone());
  const [intervalMinutes, setIntervalMinutes] = useState("60");
  const [graceMinutes, setGraceMinutes] = useState("10");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    setBusy(true);
    setErrors({});
    try {
      onCreated(
        await api.createMonitor({
          application_id: appId,
          name: name.trim(),
          description: description.trim(),
          cron: kind === "cron" ? cron.trim() : null,
          timezone: kind === "cron" ? timezone.trim() : "UTC",
          interval_seconds: kind === "interval" ? Math.round(Number(intervalMinutes) * 60) : null,
          grace_seconds: Math.round(Number(graceMinutes) * 60),
        }),
      );
    } catch (ex) {
      setErrors(ex instanceof ApiError && ex.status === 422 ? ex.details : { form: (ex as Error).message });
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card title="New monitor">
      <form onSubmit={submit} className="flex flex-col gap-4 border-t border-line px-4 py-4" noValidate>
        <div className="grid gap-4 md:grid-cols-2">
          <Field label="Name" error={errors.name}>
            <input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} placeholder="Nightly report (ChatGPT task)" autoFocus aria-invalid={!!errors.name} />
          </Field>
          <Field label="Description" error={errors.description}>
            <input className={inputClass} value={description} onChange={(e) => setDescription(e.target.value)} placeholder="What the job does and where it runs" />
          </Field>
          {apps.length > 1 && (
            <Field label="Application" hint="Its webhooks receive this monitor's alerts." error={errors.application_id}>
              <select className={inputClass} value={appId} onChange={(e) => setAppId(e.target.value)}>
                {apps.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name}
                  </option>
                ))}
              </select>
            </Field>
          )}
        </div>
        <fieldset className="flex flex-wrap gap-4 text-[13px]">
          <legend className="mb-1 text-xs font-medium text-fg-2">Expected</legend>
          <label className="flex items-center gap-2">
            <input type="radio" name="kind" checked={kind === "cron"} onChange={() => setKind("cron")} className="accent-[var(--color-brass)]" />
            On a cron schedule
          </label>
          <label className="flex items-center gap-2">
            <input type="radio" name="kind" checked={kind === "interval"} onChange={() => setKind("interval")} className="accent-[var(--color-brass)]" />
            Every so often
          </label>
        </fieldset>
        <div className="grid gap-4 md:grid-cols-3">
          {kind === "cron" ? (
            <>
              <Field label="Cron" hint="When the job runs, e.g. 0 9 * * 1-5." error={errors.cron}>
                <input className={`${inputClass} font-mono`} value={cron} onChange={(e) => setCron(e.target.value)} aria-invalid={!!errors.cron} />
              </Field>
              <Field label="Timezone" error={errors.timezone}>
                <input className={inputClass} value={timezone} onChange={(e) => setTimezone(e.target.value)} aria-invalid={!!errors.timezone} />
              </Field>
            </>
          ) : (
            <Field label="Interval (minutes)" hint="At least one check-in this often." error={errors.interval_seconds}>
              <input className={inputClass} type="number" min={1} value={intervalMinutes} onChange={(e) => setIntervalMinutes(e.target.value)} aria-invalid={!!errors.interval_seconds} />
            </Field>
          )}
          <Field label="Grace (minutes)" hint="How late a check-in may be before an alert." error={errors.grace_seconds}>
            <input className={inputClass} type="number" min={1} value={graceMinutes} onChange={(e) => setGraceMinutes(e.target.value)} aria-invalid={!!errors.grace_seconds} />
          </Field>
        </div>
        {errors.form && (
          <p role="alert" className="text-sm text-danger">
            {errors.form}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" disabled={busy || name.trim() === ""}>
            {busy ? "Creating…" : "Create monitor"}
          </Button>
        </div>
      </form>
    </Card>
  );
}

function MonitorCard({ monitor: m, appName, onChange, onRotated }: { monitor: Monitor; appName: string; onChange: () => void; onRotated: (m: Monitor) => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [showHistory, setShowHistory] = useState(false);
  const [confirm, setConfirm] = useState<"delete" | "rotate" | null>(null);

  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (ex) {
      setError((ex as Error).message);
    } finally {
      setBusy(false);
      setConfirm(null);
    }
  }

  return (
    <Card
      title={
        <span className="flex flex-wrap items-center gap-2.5">
          {m.name}
          {m.enabled ? <Badge tone={monitorTone[m.state]}>{m.state}</Badge> : <Badge tone="warn">paused</Badge>}
          {m.application_id !== DEFAULT_APP_ID && <span className="font-mono text-[11px] font-normal text-fg-3">{appName}</span>}
        </span>
      }
    >
      <div className="flex flex-col gap-2 border-t border-line px-4 py-3 text-[13px]">
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1 text-fg-2">
          <span className="font-mono text-xs">{scheduleSummary(m)}</span>
          <span>grace {formatDuration(m.grace_seconds * 1000)}</span>
          <span title={m.last_check_in_at ?? undefined}>
            {m.last_check_in_at ? `last check-in ${relativeTime(m.last_check_in_at)} (${m.last_kind})` : "never checked in"}
          </span>
          {m.enabled && m.deadline_at && (m.state === "late" ? <span className="text-danger">due {formatDateTime(m.deadline_at)}</span> : <span title={m.deadline_at}>next due {relativeTime(m.deadline_at)}</span>)}
          <span className="font-mono text-xs text-fg-3">{m.token_prefix}…</span>
        </div>
        {m.description && <p className="text-xs text-fg-3">{m.description}</p>}
        {m.last_message && (
          // A job's own words: shown as plain text, never as markup.
          <p className="break-words rounded border border-line bg-canvas px-2 py-1 font-mono text-xs text-fg-2">{m.last_message}</p>
        )}
        {error && (
          <p role="alert" className="text-xs text-danger">
            {error}
          </p>
        )}
      </div>
      <div className="flex flex-wrap gap-1 border-t border-line px-2 py-1">
        <Button variant="ghost" onClick={() => setShowHistory((s) => !s)}>
          {showHistory ? "Hide check-ins" : "Check-ins"}
        </Button>
        <Button variant="ghost" disabled={busy} onClick={() => act(() => api.updateMonitor(m.id, { enabled: !m.enabled }).then(onChange))}>
          {m.enabled ? "Pause" : "Resume"}
        </Button>
        <Button variant="ghost" disabled={busy} onClick={() => setConfirm("rotate")}>
          New URL
        </Button>
        <Button variant="ghost" className="hover:text-danger" disabled={busy} onClick={() => setConfirm("delete")}>
          Delete
        </Button>
      </div>
      {showHistory && <History monitorId={m.id} />}
      <ConfirmDialog
        open={confirm === "delete"}
        title={`Delete "${m.name}"?`}
        body="The monitor and its check-in history are removed. Its URL stops working."
        confirmLabel="Delete monitor"
        busy={busy}
        onConfirm={() => act(() => api.deleteMonitor(m.id).then(onChange))}
        onCancel={() => setConfirm(null)}
      />
      <ConfirmDialog
        open={confirm === "rotate"}
        title="Replace the check-in URL?"
        body="The old URL stops working immediately. Update the job right away, or the monitor goes late."
        confirmLabel="Replace URL"
        busy={busy}
        onConfirm={() =>
          act(async () => {
            onRotated(await api.rotateMonitorToken(m.id));
            onChange();
          })
        }
        onCancel={() => setConfirm(null)}
      />
    </Card>
  );
}

const kindTone = { start: "info", success: "ok", fail: "danger" } as const;

function History({ monitorId }: { monitorId: string }) {
  const log = useAsync(() => api.listCheckIns(monitorId), [monitorId]);
  return (
    <div className="border-t border-line px-4 py-2">
      {log.status === "loading" && <Spinner label="Loading check-ins…" />}
      {log.status === "error" && <ErrorState error={log.error} onRetry={log.reload} />}
      {log.status === "ready" && log.data.length === 0 && <p className="py-2 text-xs text-fg-3">No check-ins yet.</p>}
      {log.status === "ready" && log.data.length > 0 && (
        <ul className="flex flex-col">
          {log.data.map((c) => (
            <li key={c.id} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 border-t border-line py-1.5 text-xs first:border-t-0">
              <Badge tone={kindTone[c.kind]}>{c.kind}</Badge>
              <span className="text-fg-3" title={c.created_at}>
                {formatDateTime(c.created_at)}
              </span>
              {c.duration_ms != null && <span className="text-fg-3">{formatDuration(c.duration_ms)}</span>}
              <span className="text-fg-3">{c.source === "api" ? "via API" : "via URL"}</span>
              {c.message && <span className="min-w-0 flex-1 break-words font-mono text-fg-2">{c.message}</span>}
            </li>
          ))}
        </ul>
      )}
      <div className="flex justify-end">
        <Button variant="ghost" onClick={log.reload}>
          Refresh
        </Button>
      </div>
    </div>
  );
}
