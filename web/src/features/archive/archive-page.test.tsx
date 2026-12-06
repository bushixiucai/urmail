import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ArchivePage } from "./archive-page";

const authState = vi.hoisted(() => ({
  permissions: [
    "archive:read",
    "archive:content",
    "archive:manage",
  ] as string[],
}));

const mockRequest = vi.hoisted(() => vi.fn());

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasPermission: (p: string) => authState.permissions.includes(p),
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mockRequest,
  getSessionToken: () => "tok",
  parseApiErrorPayload: () => null,
  ApiRequestError: class extends Error {},
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "REQUEST_FAILED",
}));

vi.mock("@/components/ui/toast", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

vi.mock("./investigations", () => ({
  ArchiveInvestigations: ({ archiveRevision }: { archiveRevision: number }) => (
    <div data-testid="archive-investigations">
      Investigations:{archiveRevision}
    </div>
  ),
}));

vi.mock("./recall-workspace", () => ({
  RecallWorkspace: ({ entries }: { entries: unknown[] }) => (
    <div data-testid="recall-workspace">Recall:{entries.length}</div>
  ),
}));

const sampleEntries = [
  {
    id: 42,
    subject: "Quarterly Compliance Report",
    message_id: "<qcr@acme.example>",
    from_addr: "cfo@acme.example",
    received_at: "2026-12-06T01:00:00Z",
    size_bytes: 2048,
    legal_hold: false,
  },
];

const sampleContent = {
  id: 42,
  body_text: "Plain text body for compliance review",
  body_html: "<p>HTML body for compliance review</p>",
  extraction_error: "",
  raw_sha256: "deadbeef1234567890",
  attachments: [
    {
      index: 0,
      name: "report.pdf",
      media_type: "application/pdf",
      size: 1024,
      sha256: "abc123",
    },
  ],
};

function renderArchive(initialEntry = "/console/archive") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <ArchivePage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("ArchivePage", () => {
  beforeEach(() => {
    authState.permissions = [
      "archive:read",
      "archive:content",
      "archive:manage",
    ];
    mockRequest.mockReset();
    mockRequest.mockImplementation((path: string) => {
      if (path.startsWith("/api/v1/archive/retention")) {
        return Promise.resolve({
          active: false,
          configured_active: false,
          can_manage: true,
        });
      }
      if (path === "/api/v1/archive/42/content") {
        return Promise.resolve(sampleContent);
      }
      if (path.startsWith("/api/v1/archive")) {
        return Promise.resolve({ entries: sampleEntries });
      }
      return Promise.resolve({});
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("renders all 4 tabs and switches between search, investigations, recall, and retention", async () => {
    renderArchive();

    await screen.findByText("Quarterly Compliance Report");

    const searchTab = screen.getByRole("tab", { name: "归档检索" });
    const investigationsTab = screen.getByRole("tab", { name: "合规调查" });
    const recallTab = screen.getByRole("tab", { name: "邮件追回" });
    const retentionTab = screen.getByRole("tab", { name: "archive.retention" });

    expect(searchTab.getAttribute("aria-selected")).toBe("true");

    fireEvent.click(investigationsTab);
    expect(investigationsTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("archive-investigations")).toBeTruthy();

    fireEvent.click(recallTab);
    expect(recallTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("recall-workspace").textContent).toBe("Recall:1");

    fireEvent.click(retentionTab);
    expect(retentionTab.getAttribute("aria-selected")).toBe("true");
    expect(
      screen.getByRole("heading", { name: "archive.retention" }),
    ).toBeTruthy();
  });

  it("previews archive content inside DetailDrawer with plain text, HTML toggle, attachments, and SHA-256", async () => {
    renderArchive();

    await screen.findByText("Quarterly Compliance Report");

    fireEvent.click(
      screen.getByRole("button", { name: "archive.preview_content" }),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/v1/archive/42/content",
        expect.objectContaining({ signal: expect.any(AbortSignal) }),
      );
    });

    expect(
      await screen.findByText("Plain text body for compliance review"),
    ).toBeTruthy();
    expect(screen.getByText(/report\.pdf/)).toBeTruthy();
    expect(screen.getByText("SHA-256: deadbeef1234567890")).toBeTruthy();

    // Toggle safe HTML iframe
    fireEvent.click(screen.getByRole("button", { name: "archive.safe_html" }));
    const iframe = screen.getByTitle("archive.safe_html");
    expect(iframe.getAttribute("sandbox")).toBe("");
    expect(iframe.getAttribute("srcdoc")).toContain(
      "<p>HTML body for compliance review</p>",
    );
  });

  it("enforces RBAC gating for tabs and entry actions", async () => {
    // Metadata-only reader: only search tab, no content or manage actions
    authState.permissions = ["archive:read"];
    renderArchive();

    await screen.findByText("Quarterly Compliance Report");

    expect(screen.getByRole("tab", { name: "归档检索" })).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "合规调查" })).toBeNull();
    expect(screen.queryByRole("tab", { name: "邮件追回" })).toBeNull();
    expect(screen.queryByRole("tab", { name: "archive.retention" })).toBeNull();

    expect(
      screen.queryByRole("button", { name: "archive.preview_content" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "archive.export" })).toBeNull();
    expect(screen.queryByRole("button", { name: "archive.hold" })).toBeNull();
    expect(screen.queryByRole("button", { name: "archive.delete" })).toBeNull();

    cleanup();

    // Content reader without manage: search + investigations tabs, preview/export visible, hold/delete hidden
    authState.permissions = ["archive:read", "archive:content"];
    renderArchive();

    await screen.findByText("Quarterly Compliance Report");

    expect(screen.getByRole("tab", { name: "归档检索" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "合规调查" })).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "邮件追回" })).toBeNull();
    expect(screen.queryByRole("tab", { name: "archive.retention" })).toBeNull();

    expect(
      screen.getByRole("button", { name: "archive.preview_content" }),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "archive.export" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "archive.hold" })).toBeNull();
    expect(screen.queryByRole("button", { name: "archive.delete" })).toBeNull();
  });
});
