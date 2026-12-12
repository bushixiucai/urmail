import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DAVSource } from "../dav-sources";
import { isSourceWritable } from "../dav-sources";
import { SyncLinkPanel, deriveLayerStatuses } from "./sync-link-panel";
import { buildSyncConsent } from "./sync-api";
import { sha256Hex } from "./sha256";
import type { SyncBlock } from "./sync-types";

const h = vi.hoisted(() => ({ mailboxRequest: vi.fn() }));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/features/webmail/mailbox-api")>()),
  mailboxRequest: h.mailboxRequest,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts && Object.keys(opts).length > 0
        ? `${key}|${JSON.stringify(opts)}`
        : key,
    i18n: { language: "en" },
  }),
}));

function source(sync: Partial<SyncBlock>, extra: Partial<DAVSource> = {}) {
  return {
    id: 5,
    name: "Work <calendar>",
    kind: "calendar",
    endpoint: "provider://acme/cal",
    collection_id: 9,
    sync: {
      direction: "pull",
      conflict_policy: "lww",
      delete_policy: "propagate",
      state: "active",
      writable_blocked_reason: "",
      capabilities: { can_write: true },
      counts: { pending: 0, failed: 0, held: 0, conflicts: 0 },
      ...sync,
    },
    ...extra,
  } as DAVSource;
}

function renderPanel(src: DAVSource, safeMode = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <SyncLinkPanel source={src} safeMode={safeMode} />
    </QueryClientProvider>,
  );
}

beforeEach(() => h.mailboxRequest.mockReset());
afterEach(() => cleanup());

describe("SyncLinkPanel", () => {
  it("shows why write-back is blocked and keeps the switch disabled (admin cannot enable for the member)", () => {
    renderPanel(source({ writable_blocked_reason: "TENANT" }));
    const sw = screen.getByRole("switch");
    expect(sw).toHaveProperty("disabled", true);
    expect(screen.getByTestId("sync-writable-help-5").textContent).toBe(
      "workspace.sync.blocked.TENANT",
    );
    const layers = within(screen.getByTestId("sync-layers-5"));
    expect(layers.getAllByRole("listitem")).toHaveLength(4);
    // 第 1 层已满足、第 2 层未满足、其后待定
    const items = layers.getAllByRole("listitem").map((li) => li.textContent);
    expect(items[0]).toContain("status_ok");
    expect(items[1]).toContain("status_blocked");
    expect(items[2]).toContain("status_pending");
    expect(items[3]).toContain("status_pending");
    expect(h.mailboxRequest).not.toHaveBeenCalled();
  });

  it("consent flow: agree is required, PATCH carries version + a 64-hex digest", async () => {
    h.mailboxRequest.mockResolvedValue({});
    renderPanel(source({}));
    fireEvent.click(screen.getByRole("switch"));
    const confirm = await screen.findByTestId("sync-consent-confirm");
    expect(confirm).toHaveProperty("disabled", true);
    fireEvent.click(screen.getByTestId("sync-consent-agree"));
    await waitFor(() => expect(confirm).toHaveProperty("disabled", false));
    fireEvent.click(confirm);
    await waitFor(() => expect(h.mailboxRequest).toHaveBeenCalled());
    const [path, options] = h.mailboxRequest.mock.calls[0];
    expect(path).toBe("/api/v1/workspace/dav-sources/5/sync");
    expect(options.method).toBe("PATCH");
    expect(options.body.direction).toBe("both");
    expect(options.body.consent.version).toBe("m5-v1");
    expect(options.body.consent.sha256).toMatch(/^[0-9a-f]{64}$/);
    expect(options.body.consent).toEqual(buildSyncConsent());
    // 来源名按文本渲染（转义），不会变成节点
    expect(document.querySelector("calendar")).toBeNull();
  });

  it("turning write-back off sends direction=pull without a consent dialog", async () => {
    h.mailboxRequest.mockResolvedValue({});
    renderPanel(source({ direction: "both" }));
    fireEvent.click(screen.getByRole("switch"));
    await waitFor(() => expect(h.mailboxRequest).toHaveBeenCalled());
    expect(h.mailboxRequest.mock.calls[0][1].body).toEqual({
      direction: "pull",
    });
    expect(screen.queryByTestId("sync-consent-dialog")).toBeNull();
  });

  it("needs-attention guidance names the reason and the next step", () => {
    renderPanel(
      source({
        direction: "both",
        state: "needs_attention",
        state_reason: "AUTH_FAILED",
      }),
    );
    const box = screen.getByTestId("sync-attention-5");
    expect(box.textContent).toContain("workspace.sync.reason.AUTH_FAILED");
    expect(box.textContent).toContain("workspace.sync.hint.AUTH_FAILED");
  });

  it("post-restore reconcile is surfaced as needs-attention too", () => {
    renderPanel(
      source({
        direction: "both",
        state: "needs_attention",
        state_reason: "RESTORE_RECONCILE",
      }),
    );
    expect(screen.getByTestId("sync-attention-5").textContent).toContain(
      "workspace.sync.hint.RESTORE_RECONCILE",
    );
  });

  it("safe mode disables the switch with an explanation", () => {
    renderPanel(source({}), true);
    expect(screen.getByRole("switch")).toHaveProperty("disabled", true);
    expect(screen.getByTestId("sync-writable-help-5").textContent).toBe(
      "workspace.sync.writable.safe_mode",
    );
  });

  it("renders nothing for old backends that expose no sync block", () => {
    const src = source({});
    delete (src as { sync?: unknown }).sync;
    const { container } = renderPanel(src);
    expect(container.textContent).toBe("");
  });
});

describe("helpers", () => {
  it("isSourceWritable needs push/both, can_write, no blocker and not suspended", () => {
    expect(isSourceWritable(source({ direction: "both" }))).toBe(true);
    expect(isSourceWritable(source({ direction: "pull" }))).toBe(false);
    expect(
      isSourceWritable(
        source({ direction: "both", writable_blocked_reason: "SCOPE" }),
      ),
    ).toBe(false);
    expect(
      isSourceWritable(source({ direction: "both", state: "suspended" })),
    ).toBe(false);
    expect(
      isSourceWritable(
        source({ direction: "both", capabilities: { can_write: false } }),
      ),
    ).toBe(false);
  });

  it("member layer stays pending while the source is a read-only mirror", () => {
    const layers = deriveLayerStatuses(source({ direction: "pull" }));
    expect(layers.member).toBe("pending");
    expect(deriveLayerStatuses(source({ direction: "both" })).member).toBe(
      "ok",
    );
  });

  it("sha256 matches known vectors", () => {
    expect(sha256Hex("")).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
    expect(sha256Hex("abc")).toBe(
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
    );
  });
});
