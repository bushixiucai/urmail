/**
 * @urmail/plugin-ui-kit — framework-agnostic custom elements and theme-token
 * sync for opaque-origin plugin UI iframes.
 *
 * The elements use shadow DOM and read only the `plugin-page` CSS variables of
 * the UI contract (see sdk/UI_CONTRACT.md). `initUIKit()` pulls the
 * host's theme tokens through the Host Bridge and writes them onto the
 * document root, so the pages look like the workbench and follow theme changes.
 *
 * Licensed under the Apache License, Version 2.0.
 */

import {
  applyThemeTokens,
  createPluginUIBridge,
  injectBaseStyles,
  type PluginUIBridge,
} from "../index";

export const UI_KIT_ELEMENTS = [
  "ur-button",
  "ur-card",
  "ur-list",
  "ur-list-item",
  "ur-input",
  "ur-badge",
  "ur-empty",
] as const;

export type UIKitElementName = (typeof UI_KIT_ELEMENTS)[number];

export const UI_KIT_BADGE_TONES = [
  "neutral",
  "info",
  "success",
  "warning",
  "danger",
] as const;

export type UIKitBadgeTone = (typeof UI_KIT_BADGE_TONES)[number];

const BASE_CSS = `
:host { box-sizing: border-box; font-family: var(--um-font-sans, var(--um-font-family, system-ui, sans-serif)); color: var(--um-fg, inherit); }
*, *::before, *::after { box-sizing: inherit; }
:host([hidden]) { display: none !important; }
`;

const STYLES: Record<UIKitElementName, string> = {
  "ur-button": `
:host { display: inline-flex; }
:host([disabled]) { pointer-events: none; }
button {
  all: unset; box-sizing: border-box; display: inline-flex; align-items: center; justify-content: center; gap: 6px;
  min-height: 34px; padding: 0 14px; border-radius: var(--um-radius-md, var(--um-radius, 8px));
  border: 1px solid var(--um-border, transparent); background: var(--um-secondary, var(--um-surface-muted));
  color: var(--um-secondary-fg, var(--um-fg)); font: inherit; font-size: 13px; font-weight: 500; cursor: pointer; white-space: nowrap;
}
button:hover { filter: brightness(0.97); }
button:focus-visible { outline: 2px solid var(--um-ring, var(--um-primary)); outline-offset: 2px; }
:host([size="sm"]) button { min-height: 28px; padding: 0 10px; font-size: 12px; }
:host([variant="primary"]) button { background: var(--um-primary); border-color: transparent; color: var(--um-primary-fg); }
:host([variant="outline"]) button { background: transparent; border-color: var(--um-border); color: var(--um-fg); }
:host([variant="ghost"]) button { background: transparent; border-color: transparent; color: var(--um-fg); }
:host([variant="danger"]) button { background: var(--um-danger); border-color: transparent; color: var(--um-danger-fg); }
button:disabled { opacity: 0.5; cursor: not-allowed; }
:host([loading]) button { cursor: progress; }
`,
  "ur-card": `
:host { display: block; }
.card { background: var(--um-surface, var(--um-bg)); border: 1px solid var(--um-border); border-radius: var(--um-radius-lg, var(--um-radius, 12px)); box-shadow: var(--um-shadow-sm, none); overflow: hidden; }
.header { padding: 12px 16px 0; font-size: 14px; font-weight: 600; }
.header:empty, .footer:empty { display: none; }
.body { padding: 12px 16px; font-size: 13px; }
.footer { padding: 10px 16px; border-top: 1px solid var(--um-border); background: var(--um-surface-muted); }
`,
  "ur-list": `
:host { display: block; border: 1px solid var(--um-border); border-radius: var(--um-radius-md, var(--um-radius, 8px)); background: var(--um-surface, var(--um-bg)); overflow: hidden; }
`,
  "ur-list-item": `
:host { display: block; padding: 10px 14px; font-size: 13px; border-top: 1px solid var(--um-border); }
:host(:first-child) { border-top: 0; }
:host([interactive]) { cursor: pointer; }
:host([interactive]:hover) { background: var(--um-surface-muted); }
:host([interactive]:focus-visible) { outline: 2px solid var(--um-ring, var(--um-primary)); outline-offset: -2px; }
:host([selected]) { background: var(--um-brand-soft, var(--um-surface-muted)); }
:host([disabled]) { opacity: 0.5; pointer-events: none; }
`,
  "ur-input": `
:host { display: block; }
label { display: grid; gap: 4px; font-size: 12px; font-weight: 500; color: var(--um-fg); }
.label:empty { display: none; }
input {
  all: unset; box-sizing: border-box; width: 100%; min-height: 34px; padding: 0 10px; font-size: 13px; font-weight: 400;
  border: 1px solid var(--um-border); border-radius: var(--um-radius-md, var(--um-radius, 8px));
  background: var(--um-surface, var(--um-bg)); color: var(--um-fg);
}
input::placeholder { color: var(--um-muted-fg); }
input:focus-visible { outline: 2px solid var(--um-ring, var(--um-primary)); outline-offset: 1px; }
input:disabled { opacity: 0.5; cursor: not-allowed; }
.hint { font-size: 12px; font-weight: 400; color: var(--um-muted-fg); }
.hint:empty { display: none; }
:host([invalid]) input { border-color: var(--um-danger); }
:host([invalid]) .hint { color: var(--um-danger); }
`,
  "ur-badge": `
:host { display: inline-flex; }
span { display: inline-flex; align-items: center; padding: 1px 8px; border-radius: 999px; font-size: 11px; font-weight: 500; line-height: 18px;
  background: var(--um-secondary, var(--um-surface-muted)); color: var(--um-secondary-fg, var(--um-fg)); border: 1px solid var(--um-border); }
:host([tone="info"]) span { background: var(--um-brand-soft); border-color: var(--um-brand-border); color: var(--um-fg); }
:host([tone="success"]) span { background: var(--um-surface-muted); border-color: var(--um-primary); color: var(--um-fg); }
:host([tone="warning"]) span { background: var(--um-surface-muted); border-color: var(--um-muted-fg); color: var(--um-fg); }
:host([tone="danger"]) span { background: var(--um-danger); border-color: transparent; color: var(--um-danger-fg); }
`,
  "ur-empty": `
:host { display: block; }
.empty { display: grid; justify-items: center; gap: 6px; padding: 28px 16px; text-align: center; }
.heading { font-size: 14px; font-weight: 600; }
.description { font-size: 13px; color: var(--um-muted-fg); max-width: 36ch; }
.heading:empty, .description:empty { display: none; }
.action { margin-top: 6px; }
`,
};

// `HTMLElement` is missing outside browsers (SSR, plain Node); keep the module importable there.
const BaseElement = (
  typeof HTMLElement !== "undefined" ? HTMLElement : class {}
) as typeof HTMLElement;

abstract class UKElement extends BaseElement {
  protected abstract readonly tag: UIKitElementName;
  protected root!: ShadowRoot;
  private built = false;

  /** Builds the shadow tree once; subclasses fill `root` in {@link build}. */
  protected ensure(): void {
    if (this.built) return;
    this.built = true;
    this.root = this.shadowRoot ?? this.attachShadow({ mode: "open" });
    const style = document.createElement("style");
    style.textContent = BASE_CSS + STYLES[this.tag];
    this.root.append(style);
    this.build();
    this.sync();
  }

  protected abstract build(): void;
  protected abstract sync(): void;

  connectedCallback(): void {
    this.ensure();
  }

  attributeChangedCallback(): void {
    if (this.built) this.sync();
  }

  protected q<T extends Element>(selector: string): T {
    return this.root.querySelector(selector) as T;
  }

  protected bool(name: string): boolean {
    return this.hasAttribute(name);
  }

  protected toggle(name: string, on: boolean): void {
    if (on) this.setAttribute(name, "");
    else this.removeAttribute(name);
  }
}

/** `<ur-button variant="primary|outline|ghost|danger" size="sm" disabled loading>`. */
export class URButton extends UKElement {
  static observedAttributes = ["disabled", "loading", "type", "label"];
  protected readonly tag = "ur-button";

  protected build(): void {
    const button = document.createElement("button");
    button.setAttribute("part", "control");
    button.append(document.createElement("slot"));
    this.root.append(button);
  }

  protected sync(): void {
    const button = this.q<HTMLButtonElement>("button");
    const busy = this.bool("loading");
    button.disabled = this.bool("disabled") || busy;
    button.setAttribute("aria-busy", busy ? "true" : "false");
    button.type = this.getAttribute("type") === "submit" ? "submit" : "button";
    const label = this.getAttribute("label");
    if (label) button.setAttribute("aria-label", label);
    else button.removeAttribute("aria-label");
  }

  get disabled(): boolean {
    return this.bool("disabled");
  }
  set disabled(value: boolean) {
    this.toggle("disabled", value);
  }
  get loading(): boolean {
    return this.bool("loading");
  }
  set loading(value: boolean) {
    this.toggle("loading", value);
  }
}

/** `<ur-card heading="…">` with default slot, `header` and `footer` slots. */
export class URCard extends UKElement {
  static observedAttributes = ["heading"];
  protected readonly tag = "ur-card";

  protected build(): void {
    const card = document.createElement("div");
    card.className = "card";
    const header = document.createElement("div");
    header.className = "header";
    header.setAttribute("part", "header");
    const headerSlot = document.createElement("slot");
    headerSlot.name = "header";
    const heading = document.createElement("span");
    heading.className = "heading";
    header.append(headerSlot, heading);
    const body = document.createElement("div");
    body.className = "body";
    body.setAttribute("part", "body");
    body.append(document.createElement("slot"));
    const footer = document.createElement("div");
    footer.className = "footer";
    footer.setAttribute("part", "footer");
    const footerSlot = document.createElement("slot");
    footerSlot.name = "footer";
    footer.append(footerSlot);
    card.append(header, body, footer);
    this.root.append(card);
  }

  protected sync(): void {
    this.q<HTMLElement>(".heading").textContent =
      this.getAttribute("heading") ?? "";
  }
}

/** `<ur-list>` container; children are `<ur-list-item>`. */
export class URList extends UKElement {
  protected readonly tag = "ur-list";

  protected build(): void {
    this.setAttribute("role", "list");
    this.root.append(document.createElement("slot"));
  }

  protected sync(): void {}
}

/**
 * `<ur-list-item interactive selected value="…">`. An interactive item is
 * focusable and fires `ur-select` (detail `{ value }`) on click / Enter / Space.
 */
export class URListItem extends UKElement {
  static observedAttributes = ["interactive", "selected", "disabled"];
  protected readonly tag = "ur-list-item";

  protected build(): void {
    this.setAttribute("role", "listitem");
    this.root.append(document.createElement("slot"));
    this.addEventListener("click", this.activate);
    this.addEventListener("keydown", this.onKey);
  }

  private activate = (): void => {
    if (!this.bool("interactive") || this.bool("disabled")) return;
    this.dispatchEvent(
      new CustomEvent("ur-select", {
        bubbles: true,
        composed: true,
        detail: { value: this.getAttribute("value") },
      }),
    );
  };

  private onKey = (event: KeyboardEvent): void => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      this.activate();
    }
  };

  protected sync(): void {
    const interactive = this.bool("interactive");
    if (interactive) this.setAttribute("tabindex", "0");
    else this.removeAttribute("tabindex");
    if (this.bool("selected")) this.setAttribute("aria-selected", "true");
    else this.removeAttribute("aria-selected");
  }
}

/** `<ur-input label placeholder value type name hint invalid disabled required>`. */
export class URInput extends UKElement {
  static formAssociated = true;
  static observedAttributes = [
    "label",
    "placeholder",
    "value",
    "type",
    "name",
    "hint",
    "disabled",
    "required",
    "autocomplete",
  ];
  protected readonly tag = "ur-input";
  private internals: ElementInternals | null = null;

  protected build(): void {
    if (typeof this.attachInternals === "function") {
      try {
        this.internals = this.attachInternals();
      } catch {
        this.internals = null;
      }
    }
    const label = document.createElement("label");
    const text = document.createElement("span");
    text.className = "label";
    const input = document.createElement("input");
    input.setAttribute("part", "control");
    const hint = document.createElement("span");
    hint.className = "hint";
    label.append(text, input, hint);
    this.root.append(label);
    input.addEventListener("input", () => this.pushValue(input.value));
    // `change` is not composed natively; re-dispatch so it crosses the shadow boundary.
    input.addEventListener("change", () =>
      this.dispatchEvent(
        new Event("change", { bubbles: true, composed: true }),
      ),
    );
  }

  private pushValue(value: string): void {
    this.internals?.setFormValue?.(value);
  }

  protected sync(): void {
    const input = this.q<HTMLInputElement>("input");
    this.q<HTMLElement>(".label").textContent =
      this.getAttribute("label") ?? "";
    this.q<HTMLElement>(".hint").textContent = this.getAttribute("hint") ?? "";
    input.placeholder = this.getAttribute("placeholder") ?? "";
    input.type = this.getAttribute("type") ?? "text";
    input.disabled = this.bool("disabled");
    input.required = this.bool("required");
    const autocomplete = this.getAttribute("autocomplete");
    if (autocomplete) input.setAttribute("autocomplete", autocomplete);
    const name = this.getAttribute("name");
    if (name) input.name = name;
    const label = this.getAttribute("label");
    if (label) input.setAttribute("aria-label", label);
    const attrValue = this.getAttribute("value");
    if (attrValue !== null && input.value !== attrValue) {
      input.value = attrValue;
      this.pushValue(attrValue);
    }
  }

  get value(): string {
    this.ensure();
    return this.q<HTMLInputElement>("input").value;
  }
  set value(next: string) {
    this.ensure();
    this.q<HTMLInputElement>("input").value = next;
    this.pushValue(next);
  }
  get disabled(): boolean {
    return this.bool("disabled");
  }
  set disabled(value: boolean) {
    this.toggle("disabled", value);
  }
  focus(options?: FocusOptions): void {
    this.ensure();
    this.q<HTMLInputElement>("input").focus(options);
  }
}

/** `<ur-badge tone="neutral|info|success|warning|danger">text</ur-badge>`. */
export class URBadge extends UKElement {
  static observedAttributes = ["tone"];
  protected readonly tag = "ur-badge";

  protected build(): void {
    const span = document.createElement("span");
    span.setAttribute("part", "control");
    span.append(document.createElement("slot"));
    this.root.append(span);
  }

  protected sync(): void {
    const tone = this.getAttribute("tone");
    // Unknown tones render as neutral, like the host's own badges.
    if (tone && !UI_KIT_BADGE_TONES.includes(tone as UIKitBadgeTone)) {
      this.setAttribute("tone", "neutral");
    }
  }
}

/** `<ur-empty heading description>` with an `action` slot (and default slot for an icon). */
export class UREmpty extends UKElement {
  static observedAttributes = ["heading", "description"];
  protected readonly tag = "ur-empty";

  protected build(): void {
    const empty = document.createElement("div");
    empty.className = "empty";
    empty.setAttribute("role", "status");
    const heading = document.createElement("div");
    heading.className = "heading";
    const description = document.createElement("div");
    description.className = "description";
    const action = document.createElement("div");
    action.className = "action";
    const actionSlot = document.createElement("slot");
    actionSlot.name = "action";
    action.append(actionSlot);
    empty.append(document.createElement("slot"), heading, description, action);
    this.root.append(empty);
  }

  protected sync(): void {
    this.q<HTMLElement>(".heading").textContent =
      this.getAttribute("heading") ?? "";
    this.q<HTMLElement>(".description").textContent =
      this.getAttribute("description") ?? "";
  }
}

const CONSTRUCTORS: Record<UIKitElementName, CustomElementConstructor> = {
  "ur-button": URButton,
  "ur-card": URCard,
  "ur-list": URList,
  "ur-list-item": URListItem,
  "ur-input": URInput,
  "ur-badge": URBadge,
  "ur-empty": UREmpty,
};

/**
 * Registers the kit's custom elements. Idempotent: names already defined (by an
 * earlier call or another copy of the kit) are left alone. Returns the names
 * that were newly defined.
 */
export function defineURElements(
  registry:
    | Pick<CustomElementRegistry, "define" | "get">
    | undefined = typeof customElements !== "undefined"
    ? customElements
    : undefined,
): UIKitElementName[] {
  if (!registry) return [];
  const defined: UIKitElementName[] = [];
  for (const name of UI_KIT_ELEMENTS) {
    if (registry.get(name)) continue;
    registry.define(name, CONSTRUCTORS[name]);
    defined.push(name);
  }
  return defined;
}

export interface UIKitOptions {
  /** Bridge to use; a new one is created (and destroyed by `destroy()`) when omitted. */
  bridge?: PluginUIBridge;
  /** Inject `/_plugin-sdk/ui-base.css` (page resets and the theme fallbacks). Default `true`. */
  injectBase?: boolean;
  /** Called when the initial theme sync fails; the kit keeps its CSS fallbacks. */
  onThemeError?: (error: unknown) => void;
}

export interface UIKitHandle {
  bridge: PluginUIBridge;
  /** Re-reads the host's theme tokens and applies them to the document root. */
  syncTheme(): Promise<void>;
  /** Stops following theme changes and, if the kit created it, destroys the bridge. */
  destroy(): void;
}

/**
 * One-call setup for an iframe page: defines the elements, applies the host's
 * theme tokens as CSS variables on `document.documentElement`, and keeps them
 * in sync when the host theme changes (light/dark, brand, skin).
 */
export async function initUIKit(
  options: UIKitOptions = {},
): Promise<UIKitHandle> {
  const ownsBridge = !options.bridge;
  const bridge = options.bridge ?? createPluginUIBridge();
  if (options.injectBase !== false) injectBaseStyles();
  defineURElements();
  const stop = bridge.onThemeChanged((payload) =>
    applyThemeTokens(payload.tokens, payload.theme_mode),
  );
  const syncTheme = async (): Promise<void> => {
    await bridge.syncThemeTokens();
  };
  try {
    await syncTheme();
  } catch (error) {
    options.onThemeError?.(error);
  }
  return {
    bridge,
    syncTheme,
    destroy(): void {
      stop();
      if (ownsBridge) bridge.destroy();
    },
  };
}
