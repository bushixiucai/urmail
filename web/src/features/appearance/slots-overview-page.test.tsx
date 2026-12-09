import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { SlotsOverviewPage } from "./slots-overview-page";
import * as appearanceApi from "./api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (
      _key: string,
      opts?: {
        defaultValue?: string;
        occupied?: number;
        total?: number;
        count?: number;
      },
    ) => {
      let text = opts?.defaultValue ?? _key;
      if (typeof opts?.occupied === "number") {
        text = text.replace("{{occupied}}", String(opts.occupied));
      }
      if (typeof opts?.total === "number") {
        text = text.replace("{{total}}", String(opts.total));
      }
      if (typeof opts?.count === "number") {
        text = text.replace("{{count}}", String(opts.count));
      }
      return text;
    },
  }),
}));

vi.mock("@/app/console-context", () => ({
  useConsoleBreadcrumb: vi.fn(),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "Error",
}));

vi.mock("./api", () => ({
  getAppearanceSlots: vi.fn(),
}));

describe("SlotsOverviewPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
  });

  it("groups supported UI slots by area and links mounted plugins to /console/plugins/:id", async () => {
    vi.mocked(appearanceApi.getAppearanceSlots).mockResolvedValue({
      theme_id: "builtin-vellum",
      supported_ui_slots: [
        "workspace.sidebar.nav@1",
        "home.widgets@1",
        "mail.compose.toolbar@1",
        "calendar.event.sidebar@1",
        "tasks.detail.panel@1",
        "notes.editor.toolbar@1",
        "contacts.card.actions@1",
        "settings.account.panel@1",
        "console.plugin.settings@1",
      ],
      slots: {
        "workspace.sidebar.nav@1": [
          {
            plugin_id: "urmail-ai",
            plugin_name: "urMail AI",
            version: "1.0.0",
            slot: "workspace.sidebar.nav@1",
            kind: "nav_item",
          },
        ],
        "mail.compose.toolbar@1": [
          {
            plugin_id: "telegram-bot",
            plugin_name: "Telegram Bot",
            version: "2.1.0",
            slot: "mail.compose.toolbar@1",
          },
        ],
      },
    });

    render(
      <MemoryRouter>
        <SlotsOverviewPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("slots-overview-grid")).toBeTruthy();
    });

    expect(screen.getByTestId("slot-area-workspace")).toBeTruthy();
    expect(screen.getByTestId("slot-area-home")).toBeTruthy();
    expect(screen.getByTestId("slot-area-mail")).toBeTruthy();
    expect(screen.getByTestId("slot-area-calendar")).toBeTruthy();
    expect(screen.getByTestId("slot-area-tasks")).toBeTruthy();
    expect(screen.getByTestId("slot-area-notes")).toBeTruthy();
    expect(screen.getByTestId("slot-area-contacts")).toBeTruthy();
    expect(screen.getByTestId("slot-area-settings")).toBeTruthy();
    expect(screen.getByTestId("slot-area-console")).toBeTruthy();

    const aiLink = screen.getByRole("link", { name: /urMail AI/ });
    expect(aiLink.getAttribute("href")).toBe("/console/plugins/urmail-ai");

    const tgLink = screen.getByRole("link", { name: /Telegram Bot/ });
    expect(tgLink.getAttribute("href")).toBe("/console/plugins/telegram-bot");
  });

  it("strips workspace. prefix when grouping feature area slots", async () => {
    vi.mocked(appearanceApi.getAppearanceSlots).mockResolvedValue({
      theme_id: "builtin-vellum",
      supported_ui_slots: [
        "workspace.shell.nav@1",
        "workspace.home.widgets@1",
        "workspace.mail.compose.toolbar@1",
        "workspace.calendar.event.sidebar@1",
        "workspace.tasks.detail.panel@1",
        "workspace.notes.editor.toolbar@1",
        "workspace.contacts.card.actions@1",
        "workspace.settings.account.panel@1",
      ],
      slots: {},
    });

    render(
      <MemoryRouter>
        <SlotsOverviewPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("slots-overview-grid")).toBeTruthy();
    });

    expect(screen.getByTestId("slot-area-workspace").textContent).toContain(
      "workspace.shell.nav@1",
    );
    expect(screen.getByTestId("slot-area-home").textContent).toContain(
      "workspace.home.widgets@1",
    );
    expect(screen.getByTestId("slot-area-mail").textContent).toContain(
      "workspace.mail.compose.toolbar@1",
    );
    expect(screen.getByTestId("slot-area-calendar").textContent).toContain(
      "workspace.calendar.event.sidebar@1",
    );
    expect(screen.getByTestId("slot-area-tasks").textContent).toContain(
      "workspace.tasks.detail.panel@1",
    );
    expect(screen.getByTestId("slot-area-notes").textContent).toContain(
      "workspace.notes.editor.toolbar@1",
    );
    expect(screen.getByTestId("slot-area-contacts").textContent).toContain(
      "workspace.contacts.card.actions@1",
    );
    expect(screen.getByTestId("slot-area-settings").textContent).toContain(
      "workspace.settings.account.panel@1",
    );
  });
});
