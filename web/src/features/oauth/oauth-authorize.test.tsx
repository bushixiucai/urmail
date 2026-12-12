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
  describe("apps:destructive (MCP destructive app tools)", () => {
    function renderConsent(scope: string) {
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
            `/webmail/oauth/authorize?client_id=cli_3&client_name=AI+Agent&scope=${scope}`,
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
      return fetchMock;
    }
    const approve = () => screen.getByRole("button", { name: "批准授权" });
    const bodyOf = (fetchMock: ReturnType<typeof vi.fn>, call: number) =>
      JSON.parse((fetchMock.mock.calls[call][1] as RequestInit).body as string);

    it("is flagged high-risk, described, and unchecked by default", async () => {
      const fetchMock = renderConsent("apps:read+apps:destructive");
      const destructive = screen.getByRole("checkbox", {
        name: "apps:destructive",
      });
      expect(destructive.getAttribute("data-state")).toBe("unchecked");
      expect(
        screen
          .getByRole("checkbox", { name: "apps:read" })
          .getAttribute("data-state"),
      ).toBe("checked");
      expect(screen.getAllByText("高危权限")).toHaveLength(1);
      expect(screen.getByText(/可请求应用执行破坏性工具调用/)).toBeTruthy();
      // Not selected: no warning, and it is never sent.
      expect(screen.queryByTestId("oauth-destructive-warning")).toBeNull();
      fireEvent.click(approve());
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
      expect(bodyOf(fetchMock, 0).scopes).toEqual(["apps:read"]);
    });

    it("needs an extra acknowledgement before it can be granted", async () => {
      const fetchMock = renderConsent("apps:destructive");
      fireEvent.click(
        screen.getByRole("checkbox", { name: "apps:destructive" }),
      );
      const warning = screen.getByTestId("oauth-destructive-warning");
      expect(warning.textContent).toContain("高风险权限");
      expect(warning.textContent).toContain("无法撤销");
      // Approve stays disabled until the member acknowledges the risk.
      expect((approve() as HTMLButtonElement).disabled).toBe(true);
      fireEvent.click(approve());
      expect(fetchMock).not.toHaveBeenCalled();

      fireEvent.click(screen.getByTestId("oauth-destructive-ack"));
      expect((approve() as HTMLButtonElement).disabled).toBe(false);
      fireEvent.click(approve());
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
      expect(bodyOf(fetchMock, 0).scopes).toEqual(["apps:destructive"]);
    });

    it("drops the acknowledgement when the scope is toggled off and on again", async () => {
      renderConsent("apps:read+apps:destructive");
      const box = screen.getByRole("checkbox", { name: "apps:destructive" });
      fireEvent.click(box);
      fireEvent.click(screen.getByTestId("oauth-destructive-ack"));
      expect((approve() as HTMLButtonElement).disabled).toBe(false);
      // Un-selecting removes the warning and re-enables approval without it.
      fireEvent.click(box);
      expect(screen.queryByTestId("oauth-destructive-warning")).toBeNull();
      expect((approve() as HTMLButtonElement).disabled).toBe(false);
      // Selecting it again requires a fresh acknowledgement.
      fireEvent.click(box);
      expect((approve() as HTMLButtonElement).disabled).toBe(true);
      expect(
        screen.getByTestId("oauth-destructive-ack").getAttribute("data-state"),
      ).toBe("unchecked");
    });
  });
});
