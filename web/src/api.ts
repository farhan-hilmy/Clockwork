// Typed client for the Clockwork /api/v1 endpoints.

export type RunnerType = "http" | "shell";

export interface HttpConfig {
  method: string;
  url: string;
  headers?: Record<string, string>;
  query?: Record<string, string>;
  body?: string;
  expected_status?: number[];
}

export interface ShellConfig {
  command: string;
  working_dir?: string;
  env?: Record<string, string>;
}

export interface Schedule {
  cron: string;
  timezone: string;
  misfire_policy: "skip" | "run_once";
  concurrency_policy: "forbid" | "allow";
}

export interface RetryPolicy {
  max_attempts: number;
  backoff_initial_seconds: number;
  backoff_max_seconds: number;
}

export interface Task {
  id: string;
  application_id: string;
  name: string;
  description: string;
  runner: { type: RunnerType; config: HttpConfig | ShellConfig };
  schedule: Schedule | null;
  timeout_seconds: number;
  retry: RetryPolicy;
  enabled: boolean;
  next_run_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface TaskInput {
  application_id?: string;
  name: string;
  description: string;
  runner: { type: RunnerType; config: HttpConfig | ShellConfig };
  schedule: Schedule | null;
  timeout_seconds: number;
  retry: RetryPolicy;
  enabled: boolean;
}

export interface Application {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  task_count: number;
  created_at: string;
  updated_at: string;
}

/** An application's API key. The key itself is only returned once, as NewApiKey.key. */
export interface ApiKey {
  id: string;
  application_id: string;
  name: string;
  prefix: string;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

export interface NewApiKey extends ApiKey {
  key: string;
}

export const DEFAULT_APP_ID = "app_clockwork";

export const webhookEventTypes = [
  "execution.started",
  "execution.succeeded",
  "execution.failed",
  "execution.retrying",
  "execution.interrupted",
  "execution.skipped",
  "monitor.late",
  "monitor.failed",
  "monitor.recovered",
  "webhook.test",
] as const;
export type WebhookEventType = (typeof webhookEventTypes)[number];

export interface WebhookEndpoint {
  id: string;
  application_id: string;
  url: string;
  description: string;
  events: WebhookEventType[]; // empty: every event
  enabled: boolean;
  created_at: string;
  updated_at: string;
  secret?: string; // only on create and rotate
}

export interface WebhookDelivery {
  id: string;
  endpoint_id: string;
  event_id: string;
  event_type: WebhookEventType;
  status: "pending" | "delivered" | "failed";
  attempts: number;
  next_attempt_at: string | null;
  last_attempt_at: string | null;
  last_status_code: number | null;
  last_error: string | null;
  last_response: string | null;
  delivered_at: string | null;
  created_at: string;
}

export type MonitorState = "new" | "up" | "running" | "late" | "failed";
export type CheckInKind = "start" | "success" | "fail";

/** A job that runs outside Clockwork and checks in; late when a check-in does not arrive in time. */
export interface Monitor {
  id: string;
  application_id: string;
  name: string;
  description: string;
  cron: string | null;
  timezone: string;
  interval_seconds: number | null;
  grace_seconds: number;
  max_runtime_seconds: number;
  enabled: boolean;
  state: MonitorState;
  token_prefix: string;
  last_check_in_at: string | null;
  last_kind: CheckInKind | null;
  last_message: string | null;
  deadline_at: string | null; // null while paused
  created_at: string;
  updated_at: string;
  token?: string; // only on create and rotate
  check_in_url?: string; // only on create and rotate
}

export interface MonitorInput {
  application_id?: string;
  name: string;
  description: string;
  cron: string | null;
  timezone: string;
  interval_seconds: number | null;
  grace_seconds?: number;
  max_runtime_seconds?: number;
}

export interface CheckIn {
  id: string;
  monitor_id: string;
  kind: CheckInKind;
  message: string;
  duration_ms: number | null;
  source: "url" | "api";
  created_at: string;
}

export interface Meta {
  version: string;
  shell_enabled: boolean;
  runners: RunnerType[];
  principal: { type: "admin" } | { type: "application"; application_id: string; application_name: string };
  /** Admin only: days of finished history kept (CLOCKWORK_RETENTION); null = forever. */
  retention_days?: number | null;
}

export interface TaskPage {
  tasks: Task[];
  next_cursor?: string;
}

export type ExecutionStatus = "queued" | "running" | "succeeded" | "failed" | "retrying" | "interrupted" | "canceled" | "skipped";
export const executionStatuses: ExecutionStatus[] = ["queued", "running", "succeeded", "failed", "retrying", "interrupted", "canceled", "skipped"];

export interface Execution {
  id: string;
  task_id: string;
  task_name: string;
  application_id: string;
  trigger: "scheduled" | "manual" | "api";
  status: ExecutionStatus;
  attempt: number;
  scheduled_for: string | null;
  output: unknown;
  error: unknown;
  created_at: string;
  run_after: string;
  started_at: string | null;
  finished_at: string | null;
  duration_ms: number | null;
}

export type StatsWindow = "1h" | "24h" | "7d" | "30d";

export interface ExecutionStats {
  since: string;
  total: number;
  by_status: Partial<Record<ExecutionStatus, number>>;
  /** succeeded / (succeeded + failed); null when neither happened. */
  success_rate: number | null;
  avg_duration_ms: number | null;
  p95_duration_ms: number | null;
}

/** executions.error: why an attempt failed, and when the next attempt runs if it was retried. */
export interface ExecutionError {
  kind: string;
  message: string;
  retryable: boolean;
  retry_at?: string;
}

/** executions.output for HTTP tasks. */
export interface HttpOutput {
  status_code: number;
  content_type?: string;
  body: string;
  body_truncated: boolean;
  body_bytes: number;
}

/** executions.output for shell tasks. */
export interface ShellOutput {
  exit_code: number;
  stdout: string;
  stdout_truncated: boolean;
  stderr: string;
  stderr_truncated: boolean;
}

export interface ExecutionPage {
  executions: Execution[];
  next_cursor?: string;
}

function query(params: Record<string, string | number | boolean | undefined>): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") qs.set(k, String(v));
  const s = qs.toString();
  return s ? `?${s}` : "";
}

/** Error returned by the API, carrying per-field validation details when present. */
export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public details: Record<string, string> = {},
  ) {
    super(message);
  }
}

const TOKEN_KEY = "clockwork.adminToken";

export function getToken(): string {
  try {
    return localStorage.getItem(TOKEN_KEY) ?? "";
  } catch {
    return "";
  }
}

export function setToken(token: string): void {
  try {
    if (token) localStorage.setItem(TOKEN_KEY, token);
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    /* storage unavailable: token lives only for this page load */
  }
  window.dispatchEvent(new Event("clockwork:auth"));
}

async function request<T>(method: string, path: string, body?: unknown, tokenOverride?: string): Promise<T> {
  const headers: Record<string, string> = { Authorization: `Bearer ${tokenOverride ?? getToken()}` };
  if (body !== undefined) headers["Content-Type"] = "application/json";

  let res: Response;
  try {
    res = await fetch(`/api/v1${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "network", "Cannot reach the Clockwork server.");
  }

  if (res.status === 401) {
    // A stored token that stops working signs the user out; a candidate token being verified does not.
    if (tokenOverride === undefined) setToken("");
    throw new ApiError(401, "unauthorized", "Your admin token was rejected.");
  }
  if (res.status === 204) return undefined as T;

  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const e = data?.error ?? {};
    throw new ApiError(res.status, e.code ?? "error", e.message ?? `Request failed (${res.status})`, e.details ?? {});
  }
  return data as T;
}

export const api = {
  meta: () => request<Meta>("GET", "/meta"),
  /** Checks a candidate token without storing it. */
  verifyToken: (token: string) => request<Meta>("GET", "/meta", undefined, token),
  applications: () => request<{ applications: Application[] }>("GET", "/applications").then((r) => r.applications),
  createApplication: (input: { name: string; description: string }) => request<Application>("POST", "/applications", input),
  updateApplication: (id: string, input: Partial<Pick<Application, "name" | "description" | "enabled">>) =>
    request<Application>("PATCH", `/applications/${encodeURIComponent(id)}`, input),
  deleteApplication: (id: string) => request<void>("DELETE", `/applications/${encodeURIComponent(id)}`),
  listKeys: (appId: string) => request<{ keys: ApiKey[] }>("GET", `/applications/${encodeURIComponent(appId)}/keys`).then((r) => r.keys),
  createKey: (appId: string, name: string) => request<NewApiKey>("POST", `/applications/${encodeURIComponent(appId)}/keys`, { name }),
  listWebhooks: (appId: string) =>
    request<{ webhooks: WebhookEndpoint[] }>("GET", `/webhooks${query({ application_id: appId })}`).then((r) => r.webhooks),
  createWebhook: (input: { application_id: string; url: string; description: string; events: WebhookEventType[] }) =>
    request<WebhookEndpoint>("POST", "/webhooks", input),
  updateWebhook: (id: string, input: Partial<Pick<WebhookEndpoint, "url" | "description" | "events" | "enabled">>) =>
    request<WebhookEndpoint>("PATCH", `/webhooks/${encodeURIComponent(id)}`, input),
  deleteWebhook: (id: string) => request<void>("DELETE", `/webhooks/${encodeURIComponent(id)}`),
  rotateWebhookSecret: (id: string) => request<WebhookEndpoint>("POST", `/webhooks/${encodeURIComponent(id)}/rotate-secret`),
  testWebhook: (id: string) => request<WebhookDelivery>("POST", `/webhooks/${encodeURIComponent(id)}/test`),
  listDeliveries: (id: string) =>
    request<{ deliveries: WebhookDelivery[] }>("GET", `/webhooks/${encodeURIComponent(id)}/deliveries?limit=20`).then((r) => r.deliveries),
  redeliver: (id: string, deliveryId: string) =>
    request<WebhookDelivery>("POST", `/webhooks/${encodeURIComponent(id)}/deliveries/${encodeURIComponent(deliveryId)}/redeliver`),
  listMonitors: (appId?: string) =>
    request<{ monitors: Monitor[] }>("GET", `/monitors${query({ application_id: appId })}`).then((r) => r.monitors),
  createMonitor: (input: MonitorInput) => request<Monitor>("POST", "/monitors", input),
  updateMonitor: (id: string, input: Partial<Omit<MonitorInput, "application_id">> & { enabled?: boolean }) =>
    request<Monitor>("PATCH", `/monitors/${encodeURIComponent(id)}`, input),
  deleteMonitor: (id: string) => request<void>("DELETE", `/monitors/${encodeURIComponent(id)}`),
  rotateMonitorToken: (id: string) => request<Monitor>("POST", `/monitors/${encodeURIComponent(id)}/rotate-token`),
  listCheckIns: (id: string) =>
    request<{ check_ins: CheckIn[] }>("GET", `/monitors/${encodeURIComponent(id)}/check-ins?limit=20`).then((r) => r.check_ins),
  revokeKey: (appId: string, keyId: string) =>
    request<void>("DELETE", `/applications/${encodeURIComponent(appId)}/keys/${encodeURIComponent(keyId)}`),
  listTasks: (params: { q?: string; enabled?: boolean; application_id?: string; runner?: RunnerType | ""; cursor?: string; limit?: number } = {}) =>
    request<TaskPage>("GET", `/tasks${query(params)}`),
  getTask: (id: string) => request<Task>("GET", `/tasks/${encodeURIComponent(id)}`),
  createTask: (input: TaskInput) => request<Task>("POST", "/tasks", input),
  updateTask: (id: string, input: Partial<TaskInput>) => request<Task>("PATCH", `/tasks/${encodeURIComponent(id)}`, input),
  setEnabled: (id: string, enabled: boolean) =>
    request<Task>("POST", `/tasks/${encodeURIComponent(id)}/${enabled ? "enable" : "disable"}`),
  deleteTask: (id: string) => request<void>("DELETE", `/tasks/${encodeURIComponent(id)}`),
  /** Queues an immediate run of a task. */
  runTask: (id: string) => request<Execution>("POST", `/tasks/${encodeURIComponent(id)}/run`),
  listExecutions: (
    params: { task_id?: string; status?: ExecutionStatus | ""; application_id?: string; since?: string; until?: string; cursor?: string; limit?: number } = {},
  ) => request<ExecutionPage>("GET", `/executions${query(params)}`),
  stats: (window: StatsWindow = "24h") => request<{ window: StatsWindow; executions: ExecutionStats }>("GET", `/stats?window=${window}`),
};
