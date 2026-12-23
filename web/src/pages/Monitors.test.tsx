// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, type Monitor } from "../api";
import { Monitors, scheduleSummary } from "./Monitors";

const monitor: Monitor = {
  id: "mon_1", application_id: "app_clockwork", name: "Nightly report", description: "", cron: "0 9 * * *", timezone: "UTC",
  interval_seconds: null, grace_seconds: 600, max_runtime_seconds: 3600, enabled: true, state: "late", token_prefix: "cki_ABCDEF",
  last_check_in_at: "2026-12-20T09:01:00Z", last_kind: "success", last_message: "<b>done</b>", deadline_at: "2026-12-21T09:10:00Z",
  created_at: "2026-12-01T10:00:00Z", updated_at: "2026-12-01T10:00:00Z",
};

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("scheduleSummary", () => {
  it("describes cron and interval schedules", () => {
    expect(scheduleSummary({ cron: "0 9 * * *", timezone: "Europe/Berlin", interval_seconds: null })).toBe("0 9 * * * (Europe/Berlin)");
    expect(scheduleSummary({ cron: null, timezone: "UTC", interval_seconds: 7200 })).toBe("every 2h");
    expect(scheduleSummary({ cron: null, timezone: "UTC", interval_seconds: 90 * 60 })).toBe("every 90m");
    expect(scheduleSummary({ cron: null, timezone: "UTC", interval_seconds: 86400 })).toBe("every 1d");
  });
});

describe("Monitors", () => {
  it("creates an interval monitor and shows its check-in URL once", async () => {
    vi.spyOn(api, "listMonitors").mockResolvedValue([]);
    vi.spyOn(api, "applications").mockResolvedValue([]);
    const create = vi.spyOn(api, "createMonitor").mockResolvedValue({
      ...monitor, state: "new", cron: null, interval_seconds: 3600, token: "cki_SECRET", check_in_url: "https://cw.example.com/api/v1/check-ins/cki_SECRET",
    });
    render(<Monitors />);

    fireEvent.click((await screen.findAllByRole("button", { name: "+ New monitor" }))[0]!);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: " Nightly report " } });
    fireEvent.click(screen.getByLabelText("Every so often"));
    fireEvent.change(screen.getByLabelText(/Interval/), { target: { value: "60" } });
    fireEvent.click(screen.getByRole("button", { name: "Create monitor" }));

    expect(await screen.findByText("https://cw.example.com/api/v1/check-ins/cki_SECRET")).toBeTruthy();
    expect(screen.getByText(/cki_SECRET\/fail/)).toBeTruthy();
    expect(create).toHaveBeenCalledWith({
      application_id: "app_clockwork", name: "Nightly report", description: "", cron: null, timezone: "UTC", interval_seconds: 3600, grace_seconds: 600,
    });
  });

  it("shows field errors from the server", async () => {
    vi.spyOn(api, "listMonitors").mockResolvedValue([]);
    vi.spyOn(api, "applications").mockResolvedValue([]);
    const { ApiError } = await import("../api");
    vi.spyOn(api, "createMonitor").mockRejectedValue(new ApiError(422, "validation_failed", "invalid", { cron: "not a valid cron expression" }));
    render(<Monitors />);

    fireEvent.click((await screen.findAllByRole("button", { name: "+ New monitor" }))[0]!);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "x" } });
    fireEvent.click(screen.getByRole("button", { name: "Create monitor" }));
    expect(await screen.findByText("not a valid cron expression")).toBeTruthy();
  });

  it("lists monitors with their state, shows messages as text, pauses and shows history", async () => {
    const list = vi.spyOn(api, "listMonitors").mockResolvedValue([monitor]);
    vi.spyOn(api, "applications").mockResolvedValue([]);
    const update = vi.spyOn(api, "updateMonitor").mockResolvedValue({ ...monitor, enabled: false });
    vi.spyOn(api, "listCheckIns").mockResolvedValue([
      { id: "chk_1", monitor_id: "mon_1", kind: "fail", message: "quota exceeded", duration_ms: 2400, source: "url", created_at: "2026-12-20T09:01:00Z" },
    ]);
    render(<Monitors />);

    expect(await screen.findByText("late")).toBeTruthy();
    expect(screen.getByText("<b>done</b>")).toBeTruthy(); // escaped, not rendered as markup
    fireEvent.click(screen.getByRole("button", { name: "Check-ins" }));
    expect(await screen.findByText("quota exceeded")).toBeTruthy();
    expect(screen.getByText("2.4 s")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith("mon_1", { enabled: false }));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
  });
});
