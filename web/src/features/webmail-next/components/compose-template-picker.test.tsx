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
  ComposeTemplatePicker,
  customVariables,
} from "./compose-template-picker";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string) =>
      typeof fallback === "string" ? fallback : key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@urmail/i18n", () => ({
  loadTextdomain: vi.fn(async () => ({ "tpl.hello": "Hello letter" })),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => () => "render failed",
}));

vi.mock("@/features/webmail/mailbox-pipeline-api", async (importOriginal) => ({
  ...(await importOriginal<typeof api>()),
  listComposeTemplates: vi.fn(),
  renderComposeTemplate: vi.fn(),
}));

const tpl = (variables: string[]): api.ComposeTemplate => ({
  app_id: "crm",
  id: "hello",
  label_key: "tpl.hello",
  kind: "static",
  variables,
});

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("ComposeTemplatePicker", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.renderComposeTemplate).mockResolvedValue({
      subject: "Hi",
      body_text: "Hello Ada",
      body_html: "<p>Hello Ada</p>",
    });
  });
  afterEach(cleanup);

  it("renders nothing when no templates are available", async () => {
    vi.mocked(api.listComposeTemplates).mockResolvedValue([]);
    const { container } = render(
      <ComposeTemplatePicker active onInsert={vi.fn()} />,
    );
    await waitFor(() => expect(api.listComposeTemplates).toHaveBeenCalled());
    expect(container.firstChild).toBeNull();
  });

  it("does not load templates while the composer is closed", () => {
    render(<ComposeTemplatePicker active={false} onInsert={vi.fn()} />);
    expect(api.listComposeTemplates).not.toHaveBeenCalled();
  });

  it("inserts a template that only needs built-in variables right away", async () => {
    vi.mocked(api.listComposeTemplates).mockResolvedValue([
      tpl(["display_name", "date"]),
    ]);
    const onInsert = vi.fn();
    render(<ComposeTemplatePicker active onInsert={onInsert} />);
    await click(await screen.findByLabelText("Templates"));
    await click(await screen.findByText("Hello letter"));
    await waitFor(() => expect(onInsert).toHaveBeenCalled());
    expect(api.renderComposeTemplate).toHaveBeenCalledWith("crm", "hello", {});
    expect(onInsert.mock.calls[0][0].body_html).toBe("<p>Hello Ada</p>");
  });

  it("asks for custom variables and sends them to the server", async () => {
    vi.mocked(api.listComposeTemplates).mockResolvedValue([
      tpl(["customer", "date"]),
    ]);
    const onInsert = vi.fn();
    render(<ComposeTemplatePicker active onInsert={onInsert} />);
    await click(await screen.findByLabelText("Templates"));
    await click(await screen.findByText("Hello letter"));
    expect(api.renderComposeTemplate).not.toHaveBeenCalled();
    const input = screen
      .getByTestId("compose-template-vars")
      .querySelector("input")!;
    fireEvent.change(input, { target: { value: "<b>Ada</b>" } });
    await click(screen.getByTestId("compose-template-insert"));
    await waitFor(() => expect(onInsert).toHaveBeenCalled());
    // Raw input is passed through; escaping is the server's job and never done by string concat here.
    expect(api.renderComposeTemplate).toHaveBeenCalledWith("crm", "hello", {
      customer: "<b>Ada</b>",
    });
  });

  it("shows an error and keeps the menu open when rendering fails", async () => {
    vi.mocked(api.listComposeTemplates).mockResolvedValue([tpl([])]);
    vi.mocked(api.renderComposeTemplate).mockRejectedValue(new Error("x"));
    const onInsert = vi.fn();
    render(<ComposeTemplatePicker active onInsert={onInsert} />);
    await click(await screen.findByLabelText("Templates"));
    await click(await screen.findByText("Hello letter"));
    expect((await screen.findByRole("alert")).textContent).toBe(
      "render failed",
    );
    expect(onInsert).not.toHaveBeenCalled();
  });

  it("filters built-in variables", () => {
    expect(customVariables(tpl(["mailbox_email", "x", "date"]))).toEqual(["x"]);
  });
});
