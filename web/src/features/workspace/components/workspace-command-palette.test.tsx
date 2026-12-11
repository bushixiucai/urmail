import { useState } from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { WorkspaceCommandPalette } from "./workspace-command-palette";
import type { NormalizedWorkspaceAppItem } from "@/features/workspace/apps/workspace-apps-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
  }),
}));

afterEach(() => {
  cleanup();
});

function LocationProbe() {
  const location = useLocation();
  return (
    <div data-testid="current-location">
      {location.pathname + location.search}
    </div>
  );
}

function PaletteHarness({
  initialOpen = false,
  apps = [],
  isAdmin = false,
}: {
  initialOpen?: boolean;
  apps?: NormalizedWorkspaceAppItem[];
  isAdmin?: boolean;
}) {
  const [open, setOpen] = useState(initialOpen);
  return (
    <div>
      <input data-testid="outside-input" />
      <textarea data-testid="outside-textarea" />
      <div
        data-testid="outside-editable"
        contentEditable
        suppressContentEditableWarning
      />
      <LocationProbe />
      <WorkspaceCommandPalette
        open={open}
        onOpenChange={setOpen}
        apps={apps}
        isAdmin={isAdmin}
      />
    </div>
  );
}

const sampleApps: NormalizedWorkspaceAppItem[] = [
  {
    plugin_id: "urmail/ai-assistant",
    name: "AI Assistant",
    connected: true,
    publisher: "urMail",
  },
  {
    plugin_id: "telegram-bot",
    name: "Telegram Bot",
    connected: false,
  },
];

describe("WorkspaceCommandPalette", () => {
  it("toggles on Cmd+K / Ctrl+K, ignores editable targets, and closes on Escape", () => {
    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness />
      </MemoryRouter>,
    );

    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    // Ignored when target is an input, textarea, or contentEditable
    const input = screen.getByTestId("outside-input");
    fireEvent.keyDown(input, { key: "k", metaKey: true });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    const textarea = screen.getByTestId("outside-textarea");
    fireEvent.keyDown(textarea, { key: "k", ctrlKey: true });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    const editable = screen.getByTestId("outside-editable");
    fireEvent.keyDown(editable, { key: "k", metaKey: true });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    // Opens on window Cmd+K
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    expect(screen.getByTestId("workspace-command-palette")).toBeTruthy();

    // Toggles closed on Cmd+K even when focus is inside the palette input
    const paletteInput = screen.getByTestId("workspace-command-input");
    fireEvent.keyDown(paletteInput, { key: "k", metaKey: true });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    // Re-open and close on Escape
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    expect(screen.getByTestId("workspace-command-palette")).toBeTruthy();
    fireEvent.keyDown(screen.getByTestId("workspace-command-input"), {
      key: "Escape",
    });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();
  });

  it("renders core modules, quick actions, connected apps only, and admin console conditionally", () => {
    const { unmount } = render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness initialOpen apps={sampleApps} isAdmin={false} />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("workspace-command-item-mod-home")).toBeTruthy();
    expect(screen.getByTestId("workspace-command-item-mod-mail")).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-mod-calendar"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-mod-contacts"),
    ).toBeTruthy();
    expect(screen.getByTestId("workspace-command-item-mod-tasks")).toBeTruthy();
    expect(screen.getByTestId("workspace-command-item-mod-notes")).toBeTruthy();
    expect(screen.getByTestId("workspace-command-item-mod-apps")).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-mod-notifications"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-mod-settings"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-compose"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-new-task"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-new-note"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-new-event"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-app-urmail/ai-assistant"),
    ).toBeTruthy();
    expect(
      screen.queryByTestId("workspace-command-item-app-telegram-bot"),
    ).toBeNull();
    expect(
      screen.queryByTestId("workspace-command-item-admin-console"),
    ).toBeNull();

    unmount();

    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness initialOpen apps={sampleApps} isAdmin={true} />
      </MemoryRouter>,
    );
    expect(
      screen.getByTestId("workspace-command-item-admin-console"),
    ).toBeTruthy();
  });

  it("supports filtering, arrow up/down, and Enter navigation", () => {
    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route
            path="*"
            element={<PaletteHarness initialOpen apps={sampleApps} />}
          />
        </Routes>
      </MemoryRouter>,
    );

    const input = screen.getByTestId("workspace-command-input");
    fireEvent.change(input, { target: { value: "New " } });

    expect(
      screen.getByTestId("workspace-command-item-act-new-task"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-new-note"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("workspace-command-item-act-new-event"),
    ).toBeTruthy();

    // First item ("New task") is active initially; ArrowDown twice moves to "New event", ArrowUp once moves to "New note"
    const scrollSpy = vi.fn();
    Element.prototype.scrollIntoView = scrollSpy;
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "ArrowUp" });
    expect(scrollSpy).toHaveBeenCalledWith({ block: "nearest" });
    expect(
      screen
        .getByTestId("workspace-command-item-act-new-note")
        .getAttribute("data-active"),
    ).toBe("true");

    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();
    expect(screen.getByTestId("current-location").textContent).toBe(
      "/workspace/notes?new=1",
    );
  });

  it("navigates to encoded plugin route on click and shows empty state when no match", () => {
    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness initialOpen apps={sampleApps} />
      </MemoryRouter>,
    );

    const input = screen.getByTestId("workspace-command-input");
    fireEvent.change(input, { target: { value: "zzzz-no-match" } });
    expect(screen.getByTestId("workspace-command-empty")).toBeTruthy();

    fireEvent.change(input, { target: { value: "AI Assistant" } });
    fireEvent.click(
      screen.getByTestId("workspace-command-item-app-urmail/ai-assistant"),
    );

    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();
    expect(screen.getByTestId("current-location").textContent).toBe(
      "/workspace/apps/urmail%2Fai-assistant",
    );
  });

  it("ignores legacy command_actions declared on apps", () => {
    const appsWithLegacyActions = [
      {
        ...sampleApps[0],
        command_actions: [
          {
            id: "summarize-inbox",
            label_key: "Summarize Inbox",
            action: "open_route",
            route: "/workspace/apps/urmail%2Fai-assistant?tab=triage",
          },
        ],
      },
    ] as unknown as NormalizedWorkspaceAppItem[];

    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness initialOpen apps={appsWithLegacyActions} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByTestId("workspace-command-input"), {
      target: { value: "triage" },
    });
    expect(screen.getByTestId("workspace-command-empty")).toBeTruthy();
  });

  it("navigates connected settings-only apps directly to workspace settings tab", () => {
    const appsWithSettingsOnly: NormalizedWorkspaceAppItem[] = [
      {
        plugin_id: "telegram-bot",
        name: "Telegram Bot",
        connected: true,
        user_settings_schema: {
          type: "object",
          properties: { chat: { type: "string" } },
        },
      },
    ];

    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <PaletteHarness initialOpen apps={appsWithSettingsOnly} />
      </MemoryRouter>,
    );

    const input = screen.getByTestId("workspace-command-input");
    fireEvent.change(input, { target: { value: "Telegram Bot" } });
    fireEvent.click(
      screen.getByTestId("workspace-command-item-app-telegram-bot"),
    );

    expect(screen.getByTestId("current-location").textContent).toBe(
      "/workspace/settings?tab=plugin%3Atelegram-bot",
    );
  });
});
