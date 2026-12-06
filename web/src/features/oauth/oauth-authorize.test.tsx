import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { ConsoleOAuthAuthorizePage } from "./console-oauth-authorize-page";
import { WebmailOAuthAuthorizePage } from "./webmail-oauth-authorize-page";
import {
  clearMailboxSession,
  setMailboxSession,
} from "@/features/webmail/mailbox-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (k: string, opts?: { defaultValue?: string }) => opts?.defaultValue ?? k,
    i18n: { exists: () => false },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useAuth: () => ({
    user: {
      id: 1,
      email: "admin@example.test",
      display_name: "Admin",
      locale: "zh-CN",
    },
    domainScope: "selected",
    allowedDomainIds: [10, 20],
  }),
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  clearMailboxSession();
});

describe("ConsoleOAuthAuthorizePage", () => {
  it("renders app name, trust level, RBAC scopes and domain_scope, and submits approval", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          code: "code-123",
          expires_at: "2099-01-01T00:00:00Z",
        }),
        { status: 200 },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(
      <MemoryRouter
        initialEntries={[
          "/console/oauth/authorize?client_id=cli_1&client_name=Acme+Console&trusted=false&scope=domains:read+mailboxes:write&code_challenge=abc",
        ]}
      >
        <Routes>
          <Route
            path="/console/oauth/authorize"
            element={<ConsoleOAuthAuthorizePage />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("oauth-app-name").textContent).toBe(
      "Acme Console",
    );
    expect(screen.getByText("未审核")).toBeTruthy();
    expect(screen.getByText("domains:read")).toBeTruthy();
    expect(screen.getByText("mailboxes:write")).toBeTruthy();
    expect(screen.getByTestId("oauth-domain-scope").textContent).toContain(
      "指定域名",
    );

    fireEvent.click(screen.getByRole("button", { name: "批准授权" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/open/v1/oauth/authorize");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("include");
    expect(JSON.parse(init.body as string)).toMatchObject({
      client_id: "cli_1",
      scopes: ["domains:read", "mailboxes:write"],
      code_challenge: "abc",
    });
  });
});

describe("WebmailOAuthAuthorizePage", () => {
  it("redirects to /webmail/login when no mailbox session exists", async () => {
    render(
      <MemoryRouter
        initialEntries={[
          "/webmail/oauth/authorize?client_id=cli_2&scope=mail:read+mail:send",
        ]}
      >
        <Routes>
          <Route
            path="/webmail/oauth/authorize"
            element={<WebmailOAuthAuthorizePage />}
          />
          <Route
            path="/webmail/login"
            element={<div data-testid="webmail-login-redirect" />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("webmail-login-redirect")).toBeTruthy();
  });

  it("leaves high-risk mail:send and mail:delete unchecked by default until explicitly confirmed", async () => {
    setMailboxSession({
      token: "mb-tok",
      address: "alice@example.test",
      expires_at: "2099-01-01T00:00:00Z",
    });

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          code: "mb-code",
          expires_at: "2099-01-01T00:00:00Z",
        }),
        { status: 200 },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(
      <MemoryRouter
        initialEntries={[
          "/webmail/oauth/authorize?client_id=cli_2&client_name=Mail+Sync&trusted=true&scope=mail:read+mail:send+mail:delete",
        ]}
      >
        <Routes>
          <Route
            path="/webmail/oauth/authorize"
            element={<WebmailOAuthAuthorizePage />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("已审核")).toBeTruthy();
    const readBox = screen.getByRole("checkbox", { name: "mail:read" });
    const sendBox = screen.getByRole("checkbox", { name: "mail:send" });
    const deleteBox = screen.getByRole("checkbox", { name: "mail:delete" });

    expect(readBox.getAttribute("data-state")).toBe("checked");
    expect(sendBox.getAttribute("data-state")).toBe("unchecked");
    expect(deleteBox.getAttribute("data-state")).toBe("unchecked");

    // Submit without checking high-risk scopes: only mail:read is sent.
    fireEvent.click(screen.getByRole("button", { name: "批准授权" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const firstBody = JSON.parse(
      (fetchMock.mock.calls[0][1] as RequestInit).body as string,
    );
    expect(firstBody.scopes).toEqual(["mail:read"]);

    // Explicitly check mail:send and submit again.
    fireEvent.click(sendBox);
    expect(sendBox.getAttribute("data-state")).toBe("checked");
    fireEvent.click(screen.getByRole("button", { name: "批准授权" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    const secondBody = JSON.parse(
      (fetchMock.mock.calls[1][1] as RequestInit).body as string,
    );
    expect(secondBody.scopes).toEqual(["mail:read", "mail:send"]);
  });
});
