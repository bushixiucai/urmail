import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { MonitoringAccessPage } from "./monitoring-access";
import { grafanaEntry, monitoringTarget } from "./monitoring-target";
import { setSessionToken } from "@/lib/api/client";
import { setMailboxSession } from "@/features/webmail/mailbox-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

function LoginDestination() {
  const { search } = useLocation();
  return <output>{new URLSearchParams(search).get("returnTo")}</output>;
}
function visit(target = "/dashboard/") {
  return render(
    <MemoryRouter initialEntries={[target]}>
      <Routes>
        <Route path="/dashboard/*" element={<MonitoringAccessPage />} />
        <Route path="/login" element={<LoginDestination />} />
      </Routes>
    </MemoryRouter>,
  );
}
const response = (status: number, value: unknown = {}) =>
  new Response(JSON.stringify(value), { status });
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("MonitoringAccessPage", () => {
  it("shows the check before redirecting an anonymous visitor with the original target", async () => {
    const fetcher = vi.fn().mockResolvedValue(response(401));
    vi.stubGlobal("fetch", fetcher);
    const target = "/dashboard/d/urmail-queue/queue?from=now-6h#panel";
    visit(target);
    expect(screen.getByText("monitoring.checking")).toBeTruthy();
    expect(await screen.findByText(target)).toBeTruthy();
    expect(fetcher).toHaveBeenCalledWith(
      "/api/v1/auth/dashboard",
      expect.objectContaining({ credentials: "include", headers: {} }),
    );
  });

  it("offers Webmail to a platform member", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response(403)));
    visit();
    expect(await screen.findByText("monitoring.denied")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "monitoring.webmail" })
        .getAttribute("href"),
    ).toBe("/webmail");
  });

  it("recognizes a validated mailbox separately when the panel session expired", async () => {
    setSessionToken("stale-panel");
    setMailboxSession(
      {
        token: "mailbox-fixture",
        address: "user@example.test",
        expires_at: "2099-01-01T00:00:00Z",
      },
      false,
    );
    const fetcher = vi
      .fn()
      .mockResolvedValueOnce(response(401))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetcher);
    visit();
    expect(await screen.findByText("monitoring.mailbox")).toBeTruthy();
    expect(fetcher.mock.calls[1]).toMatchObject([
      "/api/v1/mailbox/session",
      { method: "HEAD", headers: { Authorization: "Bearer mailbox-fixture" } },
    ]);
    expect(
      screen
        .getByRole("link", { name: "monitoring.webmail" })
        .getAttribute("href"),
    ).toBe("/webmail");
  });

  it("sends expired mailbox credentials to platform login", async () => {
    setMailboxSession({
      token: "expired",
      address: "user@example.test",
      expires_at: "2099-01-01T00:00:00Z",
    });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response(401)));
    visit();
    expect(await screen.findByText("/dashboard/")).toBeTruthy();
  });

  it("offers sign-in when the admin browser cookie is missing", async () => {
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(response(200, { browser_session_ready: false })),
    );
    visit();
    expect(await screen.findByText("monitoring.relogin")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "monitoring.sign_in" })
        .getAttribute("href"),
    ).toBe("/login?returnTo=%2Fdashboard%2F");
  });

  it("stops after a denied Grafana continuation even when the next check succeeds", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(response(200, { browser_session_ready: true })),
    );
    visit("/dashboard/?__urmail_enter=1");
    expect(await screen.findByText("monitoring.relogin")).toBeTruthy();
  });

  it("recovers from an unavailable role check without losing the panel token", async () => {
    setSessionToken("panel-fixture", false);
    const fetcher = vi
      .fn()
      .mockResolvedValueOnce(response(503, { error: { code: "DB_ERROR" } }))
      .mockResolvedValueOnce(response(403));
    vi.stubGlobal("fetch", fetcher);
    visit();
    fireEvent.click(
      await screen.findByRole("button", { name: "monitoring.retry" }),
    );
    expect(await screen.findByText("monitoring.denied")).toBeTruthy();
    expect(fetcher.mock.calls[1][1].headers.Authorization).toBe(
      "Bearer panel-fixture",
    );
  });

  it("aborts a timed-out check and retries with a fresh signal", async () => {
    vi.useFakeTimers();
    const fetcher = vi
      .fn()
      .mockImplementationOnce(
        (_url: string, init: RequestInit) =>
          new Promise((_resolve, reject) =>
            init.signal?.addEventListener("abort", () =>
              reject(new Error("aborted")),
            ),
          ),
      )
      .mockResolvedValueOnce(response(403));
    vi.stubGlobal("fetch", fetcher);
    visit();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(screen.getByText("monitoring.failed")).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "monitoring.retry" }));
    });
    expect(screen.getByText("monitoring.denied")).toBeTruthy();
    expect(fetcher.mock.calls[0][1].signal.aborted).toBe(true);
    expect(fetcher.mock.calls[1][1].signal.aborted).toBe(false);
  });
});

describe("monitoringTarget", () => {
  it("preserves the document path, query and fragment and strips the continuation flag", () => {
    expect(monitoringTarget("/dashboard/alerting/list")).toBe(
      "/dashboard/alerting/list",
    );
    const deep = "/dashboard/d/urmail-smtp/smtp?from=now-1h&var-a=2#panel";
    expect(monitoringTarget(grafanaEntry(deep))).toBe(deep);
    expect(monitoringTarget("/dashboard/dashboards/f/mail/overview")).toBe(
      "/dashboard/dashboards/f/mail/overview",
    );
  });
  it.each([
    "",
    "/login",
    "https://elsewhere.test",
    "//elsewhere.test",
    "/dashboard/../login",
    "/dashboard/%2e%2e/login",
    "/dashboard/%2Felsewhere.test",
    "/dashboard/\\elsewhere.test",
    "/dashboard/api/search",
    "/dashboard/public/build/app.js",
    "/dashboard/?x=\nwrong",
  ])("falls back for %j", (value) => {
    expect(monitoringTarget(value)).toBe("/dashboard/");
  });
});
