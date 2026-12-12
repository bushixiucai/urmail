import { afterEach, describe, expect, it, vi } from "vitest";
import {
  UI_KIT_ELEMENTS,
  defineURElements,
  initUIKit,
  type URInput,
} from "../../../sdk/plugin-ui/ui-kit/index";
import type {
  PluginUIBridge,
  ThemeChangedPayload,
} from "../../../sdk/plugin-ui/index";

afterEach(() => {
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("style");
  document.documentElement.classList.remove("dark");
});

function fakeBridge(tokens: Record<string, string>) {
  let listener: ((payload: ThemeChangedPayload) => void) | null = null;
  const unsubscribe = vi.fn();
  const bridge = {
    syncThemeTokens: vi.fn(async () => {
      for (const [k, v] of Object.entries(tokens)) {
        document.documentElement.style.setProperty(k, v);
      }
      return tokens;
    }),
    onThemeChanged: vi.fn((cb: (payload: ThemeChangedPayload) => void) => {
      listener = cb;
      return unsubscribe;
    }),
    destroy: vi.fn(),
  } as unknown as PluginUIBridge;
  return {
    bridge,
    unsubscribe,
    emit: (payload: ThemeChangedPayload) => listener?.(payload),
  };
}

describe("ui-kit custom elements", () => {
  it("defines every element once and is idempotent", () => {
    defineURElements();
    for (const name of UI_KIT_ELEMENTS) {
      expect(customElements.get(name)).toBeTruthy();
    }
    expect(defineURElements()).toEqual([]);
  });

  it("ur-button renders a native button; disabled and loading block it", () => {
    defineURElements();
    document.body.innerHTML = `<ur-button variant="primary">Go</ur-button>`;
    const host = document.querySelector("ur-button")!;
    const button = host.shadowRoot!.querySelector("button")!;
    expect(button.disabled).toBe(false);
    host.setAttribute("loading", "");
    expect(button.disabled).toBe(true);
    expect(button.getAttribute("aria-busy")).toBe("true");
    host.removeAttribute("loading");
    host.setAttribute("disabled", "");
    expect(button.disabled).toBe(true);
  });

  it("ur-card shows the heading attribute", () => {
    defineURElements();
    document.body.innerHTML = `<ur-card heading="Hello"><p>body</p></ur-card>`;
    const card = document.querySelector("ur-card")!;
    expect(card.shadowRoot!.querySelector(".heading")!.textContent).toBe(
      "Hello",
    );
    card.setAttribute("heading", "Changed");
    expect(card.shadowRoot!.querySelector(".heading")!.textContent).toBe(
      "Changed",
    );
  });

  it("ur-list-item emits ur-select for interactive items only", () => {
    defineURElements();
    document.body.innerHTML = `<ur-list>
      <ur-list-item interactive value="a">A</ur-list-item>
      <ur-list-item value="b">B</ur-list-item>
    </ur-list>`;
    const list = document.querySelector("ur-list")!;
    const [a, b] = Array.from(document.querySelectorAll("ur-list-item"));
    expect(list.getAttribute("role")).toBe("list");
    expect(a.getAttribute("role")).toBe("listitem");
    expect(a.getAttribute("tabindex")).toBe("0");
    expect(b.hasAttribute("tabindex")).toBe(false);
    const values: unknown[] = [];
    list.addEventListener("ur-select", (e) =>
      values.push((e as CustomEvent).detail.value),
    );
    (a as HTMLElement).click();
    (b as HTMLElement).click();
    a.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    expect(values).toEqual(["a", "a"]);
  });

  it("ur-input mirrors value, attributes and change events", () => {
    defineURElements();
    document.body.innerHTML = `<ur-input label="Name" placeholder="p" value="x" required></ur-input>`;
    const host = document.querySelector("ur-input") as URInput;
    const input = host.shadowRoot!.querySelector("input")!;
    expect(input.value).toBe("x");
    expect(input.placeholder).toBe("p");
    expect(input.required).toBe(true);
    expect(host.shadowRoot!.querySelector(".label")!.textContent).toBe("Name");
    host.value = "typed";
    expect(input.value).toBe("typed");
    expect(host.value).toBe("typed");
    const onChange = vi.fn();
    host.addEventListener("change", onChange);
    input.dispatchEvent(new Event("change"));
    expect(onChange).toHaveBeenCalledTimes(1);
    host.setAttribute("disabled", "");
    expect(input.disabled).toBe(true);
  });

  it("ur-badge normalizes unknown tones and ur-empty renders text", () => {
    defineURElements();
    document.body.innerHTML = `<ur-badge tone="weird">1</ur-badge>
      <ur-badge tone="danger">2</ur-badge>
      <ur-empty heading="Nothing" description="Try later"></ur-empty>`;
    const [weird, danger] = Array.from(document.querySelectorAll("ur-badge"));
    expect(weird.getAttribute("tone")).toBe("neutral");
    expect(danger.getAttribute("tone")).toBe("danger");
    const empty = document.querySelector("ur-empty")!;
    expect(empty.shadowRoot!.querySelector(".heading")!.textContent).toBe(
      "Nothing",
    );
    expect(empty.shadowRoot!.querySelector(".description")!.textContent).toBe(
      "Try later",
    );
  });
});

describe("initUIKit theme sync", () => {
  it("applies host tokens, follows theme changes and cleans up", async () => {
    const { bridge, emit, unsubscribe } = fakeBridge({
      "--um-primary": "#123456",
    });
    const handle = await initUIKit({ bridge, injectBase: false });
    const root = document.documentElement;
    expect(bridge.syncThemeTokens).toHaveBeenCalledTimes(1);
    expect(root.style.getPropertyValue("--um-primary")).toBe("#123456");

    emit({ theme_mode: "dark", tokens: { "--um-primary": "#abcdef" } });
    expect(root.style.getPropertyValue("--um-primary")).toBe("#abcdef");
    expect(root.classList.contains("dark")).toBe(true);

    handle.destroy();
    expect(unsubscribe).toHaveBeenCalled();
    // A bridge supplied by the caller is not destroyed by the kit.
    expect(bridge.destroy).not.toHaveBeenCalled();
  });

  it("keeps working when the initial sync fails", async () => {
    const { bridge } = fakeBridge({});
    (bridge.syncThemeTokens as ReturnType<typeof vi.fn>).mockRejectedValueOnce(
      new Error("bridge down"),
    );
    const onThemeError = vi.fn();
    const handle = await initUIKit({
      bridge,
      injectBase: false,
      onThemeError,
    });
    expect(onThemeError).toHaveBeenCalledTimes(1);
    handle.destroy();
  });
});
