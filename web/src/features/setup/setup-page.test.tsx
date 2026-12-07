import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { SetupPage } from "./setup-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("SetupPage", () => {
  it("redirects to /login when system is already initialized", async () => {
    const fetcher = vi
      .fn()
      .mockResolvedValue(
        new Response(JSON.stringify({ initialized: true }), { status: 200 }),
      );
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/setup"]}>
        <Routes>
          <Route path="/setup" element={<SetupPage />} />
          <Route path="/login" element={<div>Login Destination</div>} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Login Destination")).toBeTruthy();
    });
    expect(fetcher).toHaveBeenCalledWith(
      "/api/v1/setup/status",
      expect.objectContaining({ method: "GET" }),
    );
  });

  it("submits X-Setup-Token and bootstrap payload, then displays TOTP secret and /login link", async () => {
    const fetcher = vi.fn(async (url: string, _init?: RequestInit) => {
      if (url === "/api/v1/setup/status") {
        return new Response(JSON.stringify({ initialized: false }), {
          status: 200,
        });
      }
      if (url === "/api/v1/setup/bootstrap") {
        return new Response(
          JSON.stringify({
            initialized: true,
            domain: "acme.test",
            email: "admin@acme.test",
            totp_secret: "JBSWY3DPEHPK3PXP",
            otpauth_url:
              "otpauth://totp/Acme:admin@acme.test?secret=JBSWY3DPEHPK3PXP",
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 404 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/setup"]}>
        <Routes>
          <Route path="/setup" element={<SetupPage />} />
          <Route path="/login" element={<div>Login Destination</div>} />
        </Routes>
      </MemoryRouter>,
    );

    const tokenInput = await screen.findByLabelText(
      "setup.bootstrap.token_label",
    );
    fireEvent.change(tokenInput, { target: { value: "one-time-tok-123" } });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.brand_label"), {
      target: { value: "Acme Workspace" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.domain_label"), {
      target: { value: "acme.test" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.email_label"), {
      target: { value: "admin@acme.test" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.password_label"), {
      target: { value: "VeryStrongPass123!" },
    });

    fireEvent.click(
      screen.getByRole("button", { name: "setup.bootstrap.submit" }),
    );

    const secretEl = await screen.findByTestId("setup-totp-secret");
    expect(secretEl.textContent).toBe("JBSWY3DPEHPK3PXP");

    const loginLink = screen.getByRole("link", {
      name: "setup.bootstrap.go_to_login",
    });
    expect(loginLink.getAttribute("href")).toBe("/login");

    const bootstrapCall = fetcher.mock.calls.find(
      ([url]) => url === "/api/v1/setup/bootstrap",
    );
    expect(bootstrapCall).toBeTruthy();
    const init = bootstrapCall?.[1] as RequestInit;
    expect((init.headers as Record<string, string>)["X-Setup-Token"]).toBe(
      "one-time-tok-123",
    );
    expect(JSON.parse(String(init.body))).toEqual({
      domain: "acme.test",
      email: "admin@acme.test",
      password: "VeryStrongPass123!",
      brand_name: "Acme Workspace",
    });
  });

  it("shows error when bootstrap fails with invalid token", async () => {
    const fetcher = vi.fn(async (url: string, _init?: RequestInit) => {
      if (url === "/api/v1/setup/status") {
        return new Response(JSON.stringify({ initialized: false }), {
          status: 200,
        });
      }
      return new Response(
        JSON.stringify({
          error: { code: "UNAUTHORIZED", message: "error.UNAUTHORIZED" },
        }),
        { status: 401 },
      );
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/setup"]}>
        <Routes>
          <Route path="/setup" element={<SetupPage />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(
      await screen.findByLabelText("setup.bootstrap.token_label"),
      { target: { value: "bad-token" } },
    );
    fireEvent.change(screen.getByLabelText("setup.bootstrap.brand_label"), {
      target: { value: "Acme" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.domain_label"), {
      target: { value: "acme.test" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.email_label"), {
      target: { value: "admin@acme.test" },
    });
    fireEvent.change(screen.getByLabelText("setup.bootstrap.password_label"), {
      target: { value: "VeryStrongPass123!" },
    });

    fireEvent.click(
      screen.getByRole("button", { name: "setup.bootstrap.submit" }),
    );

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("error.UNAUTHORIZED");
  });
});
