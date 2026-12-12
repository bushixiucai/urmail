import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as api from "@/features/webmail/mailbox-pipeline-api";
import {
  AppRulesSection,
  coerceParam,
  defaultParams,
} from "./app-rules-section";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string) =>
      typeof fallback === "string" ? fallback : key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@urmail/i18n", () => ({
  loadTextdomain: vi.fn(async () => ({ "rule.big": "Attachment is big" })),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `err:${(err as { message?: string }).message ?? "unknown"}`,
}));

vi.mock("@/features/webmail/mailbox-pipeline-api", async (importOriginal) => ({
  ...(await importOriginal<typeof api>()),
  listRuleExtensions: vi.fn(),
  listAppRules: vi.fn(),
  saveAppRule: vi.fn(),
  deleteAppRule: vi.fn(),
}));

const extensions: api.RuleExtension[] = [
  {
    type: "plugin.crm.big_attachment",
    kind: "condition",
    app_id: "crm",
    id: "big_attachment",
    label_key: "rule.big",
    params_schema: {
      type: "object",
      properties: {
        min_mb: { type: "integer", title: "Min MB", default: 5 },
        mode: { type: "string", enum: ["any", "all"] },
      },
    },
  },
  {
    type: "plugin.crm.star",
    kind: "action",
    app_id: "crm",
    id: "star",
    label_key: "rule.star",
  },
];

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("AppRulesSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listRuleExtensions).mockResolvedValue(extensions);
    vi.mocked(api.listAppRules).mockResolvedValue([]);
    vi.mocked(api.saveAppRule).mockResolvedValue({
      id: 1,
      name: "r",
      enabled: true,
      match: "all",
      conditions: [],
      actions: [],
      position: 0,
    });
  });

  afterEach(cleanup);

  it("renders nothing without extensions or rules", async () => {
    vi.mocked(api.listRuleExtensions).mockResolvedValue([]);
    const { container } = render(<AppRulesSection />);
    await waitFor(() => expect(api.listAppRules).toHaveBeenCalled());
    expect(container.querySelector("section")).toBeNull();
  });

  it("builds a rule from schema-driven params and saves it", async () => {
    render(<AppRulesSection />);
    await click(await screen.findByTestId("app-rule-new"));
    fireEvent.change(screen.getByLabelText("Rule name"), {
      target: { value: "Big files" },
    });
    await click(screen.getByText("Add condition"));
    // Defaults from the schema are pre-filled; labels come from the app bundle.
    const minMb = screen.getByLabelText("Min MB") as HTMLInputElement;
    expect(minMb.value).toBe("5");
    expect(screen.getByText("Attachment is big")).toBeTruthy();
    fireEvent.change(minMb, { target: { value: "12" } });
    await click(screen.getByText("Add action"));
    await click(screen.getByTestId("app-rule-save"));
    await waitFor(() => expect(api.saveAppRule).toHaveBeenCalled());
    const saved = vi.mocked(api.saveAppRule).mock.calls[0][0];
    expect(saved.name).toBe("Big files");
    expect(saved.conditions).toEqual([
      { type: "plugin.crm.big_attachment", params: { min_mb: 12 } },
    ]);
    expect(saved.actions[0].type).toBe("plugin.crm.star");
  });

  it("surfaces server validation errors without closing the editor", async () => {
    vi.mocked(api.saveAppRule).mockRejectedValue(new Error("bad params"));
    render(<AppRulesSection />);
    await click(await screen.findByTestId("app-rule-new"));
    fireEvent.change(screen.getByLabelText("Rule name"), {
      target: { value: "x" },
    });
    await click(screen.getByText("Add condition"));
    await click(screen.getByText("Add action"));
    await click(screen.getByTestId("app-rule-save"));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "bad params",
    );
    expect(screen.getByTestId("app-rule-editor")).toBeTruthy();
  });
});

describe("param helpers", () => {
  it("coerces numbers by declared type and drops invalid input", () => {
    expect(coerceParam({ type: "integer" }, "7.9")).toBe(7);
    expect(coerceParam({ type: "number" }, "1.5")).toBe(1.5);
    expect(coerceParam({ type: "integer" }, "abc")).toBeUndefined();
    expect(coerceParam({ type: "integer" }, "")).toBeUndefined();
    expect(coerceParam({ type: "string" }, "hi")).toBe("hi");
  });

  it("collects schema defaults only", () => {
    expect(
      defaultParams({
        type: "object",
        properties: {
          a: { type: "string", default: "x" },
          b: { type: "string" },
        },
      }),
    ).toEqual({ a: "x" });
    expect(defaultParams(undefined)).toEqual({});
  });
});
