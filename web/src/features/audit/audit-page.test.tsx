import { act, cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AuditPage } from "./audit-page";

const state = vi.hoisted(() => ({
  request: vi.fn(),
  permissions: new Set<string>(["audit:read"]),
  t: (key: string) => key,
  i18n: { exists: () => true },
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: state.t, i18n: state.i18n }),
}));
vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasPermission: (perm: string) => state.permissions.has(perm),
    hasAnyPermission: (...perms: string[]) =>
      perms.some((p) => state.permissions.has(p)),
  }),
}));
vi.mock("@/lib/api/client", async (original) => ({
  ...(await original<typeof import("@/lib/api/client")>()),
  request: state.request,
}));
const settle = async () => {
  await act(async () => {
    for (let i = 0; i < 8; i++) await Promise.resolve();
  });
};
beforeEach(() => {
  state.permissions = new Set(["audit:read"]);
  state.request.mockImplementation(() =>
    Promise.resolve({
      logs: [
        {
          id: 9,
          action: "POST /domains",
          created_at: "2026-10-24T00:00:00Z",
          detail: { status: 409, outcome: "failed" },
        },
      ],
      next_cursor: "opaque-next",
    }),
  );
});
afterEach(() => {
  cleanup();
  state.request.mockReset();
});

it("binds filters and page cursors to explicit navigation without ContentGrants", async () => {
  const view = render(<AuditPage />);
  await settle();
  expect(state.request).toHaveBeenCalledTimes(1);
  expect(view.getByText(/page.audit.outcome_failed/)).toBeTruthy();
  fireEvent.change(view.getByLabelText("page.audit.filter_action"), {
    target: { value: "POST /domains" },
  });
  fireEvent.click(view.getByRole("button", { name: "page.audit.apply" }));
  await settle();
  const path = state.request.mock.calls.at(-1)?.[0] as string;
  expect(new URL(path, "https://example.test").searchParams.get("action")).toBe(
    "POST /domains",
  );
  fireEvent.click(view.getByRole("button", { name: "page.audit.next" }));
  await settle();
  expect(
    new URL(
      state.request.mock.calls.at(-1)?.[0] as string,
      "https://example.test",
    ).searchParams.get("cursor"),
  ).toBe("opaque-next");
  fireEvent.click(view.getByRole("button", { name: "page.audit.previous" }));
  await settle();
  expect(
    new URL(
      state.request.mock.calls.at(-1)?.[0] as string,
      "https://example.test",
    ).searchParams.has("cursor"),
  ).toBe(false);
  expect(view.queryByText("page.audit.grants_title")).toBeNull();
  expect(view.queryByRole("button", { name: "page.audit.export" })).toBeNull();
});

it("shows export button only when audit:export permission is granted", async () => {
  state.permissions = new Set(["audit:read", "audit:export"]);
  const view = render(<AuditPage />);
  await settle();
  expect(view.getByRole("button", { name: "page.audit.export" })).toBeTruthy();
});
