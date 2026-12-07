import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// The brand token gates the unread dot, the reading-row indicator bar and the
// list focus ring; when it is missing every consumer computes to transparent.
const css = readFileSync(
  join(process.cwd(), "src/features/webmail-next/theme-vellum.css"),
  "utf8",
);

describe("theme-vellum tokens", () => {
  it("defines --brand-primary in the root scope with the spec default", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    expect(rootBlock).toMatch(/--brand-primary:\s*#2563eb/i);
  });

  // 批次 2 语义令牌（WEBMAIL-BATCH2-SPEC.md 2.1）：缺一个消费处就会解析为
  // transparent/inherit，且 dark v2 以这套令牌为唯一前置（决策①b）。
  it("defines all batch-2 semantic tokens with the spec values", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    const spec = {
      "--vellum-brand-strong": "#1d4ed8",
      "--vellum-brand-soft": "#eff6ff",
      "--vellum-ink-disabled": "#d6d3d1",
      "--vellum-surface-muted": "#f6f4ee",
      "--vellum-warning-strong": "#d97706",
      "--vellum-ai-accent": "#d97706",
      "--vellum-ai-accent-strong": "#b45309",
      "--vellum-warning-fill": "#fef3c7",
      "--vellum-warning-border": "#fde68a",
      "--vellum-warning-text": "#92400e",
      "--vellum-warning-text-strong": "#b45309",
      "--vellum-danger-fill": "#fee2e2",
      "--vellum-danger-fill-soft": "#fef2f2",
      "--vellum-danger-border": "#fecaca",
      "--vellum-danger-text": "#991b1b",
      "--vellum-danger-strong": "#dc2626",
      "--vellum-success-fill": "#f0fdf4",
      "--vellum-success-border": "#bbf7d0",
      "--vellum-success-text": "#166534",
    };
    for (const [token, value] of Object.entries(spec)) {
      expect(rootBlock, `missing ${token} (expected ${value})`).toMatch(
        new RegExp(`${token}:\\s*${value.replace("#", "#")}\\s*;`, "i"),
      );
    }
  });

  // 品牌回归批次 1（pm-brand-batch1-1，裁定 D1/D2/D3）：T1 主操作墨色、
  // T2 AI 琥珀软底、T3 vellum-shell 作用域桥。缺一个消费处就会解析失败。
  it("registers the T1 cta and T2 ai-soft tokens with the spec values", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    const spec = {
      "--vellum-cta": "--vellum-cta: var(--vellum-ink);",
      "--vellum-cta-hover": "--vellum-cta-hover: var(--vellum-ink-hover);",
      "--vellum-cta-foreground": "--vellum-cta-foreground: #ffffff;",
      "--vellum-ai-accent-soft": "--vellum-ai-accent-soft: #fdf3e7;",
    };
    for (const [token, needle] of Object.entries(spec)) {
      expect(rootBlock, `missing ${token}`).toContain(needle);
    }
  });

  it("bridges shadcn surfaces via the .vellum-shell scope (D3)", () => {
    const block = css.slice(css.indexOf(".vellum-shell"));
    const spec = {
      "--background": "--background: #faf9f5;",
      "--card": "--card: #ffffff;",
      "--muted": "--muted: #f6f4ee;",
      "--border": "--border: #ebe8e0;",
      "--primary": "--primary: #18181b;",
    };
    for (const [token, needle] of Object.entries(spec)) {
      expect(block, `vellum-shell missing ${token}`).toContain(needle);
    }
  });

  it("retires the batch-2 merge targets (info token removed, values confirmed)", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    // --vellum-color-info 已删除（无消费方，归并 warning/danger）。
    expect(rootBlock).not.toMatch(/--vellum-color-info/);
    // 行悬停值按规格 2.1 注确认为 #f3f1ec（原 #f8f7f2）。
    expect(rootBlock).toMatch(/--vellum-row-hover:\s*#f3f1ec\s*;/i);
    // #3F3F46 归并 ink-secondary（ink-read 不再独立取色）。
    expect(rootBlock).toMatch(
      /--vellum-ink-read:\s*var\(--vellum-ink-secondary\)\s*;/i,
    );
  });

  it("defines radius and font-stack presets scoped under .webmail-vellum-root", () => {
    for (const preset of ["sharp", "standard", "rounded"]) {
      expect(css).toContain(`.webmail-vellum-root[data-radius="${preset}"]`);
    }
    expect(css).toMatch(
      /\.webmail-vellum-root\[data-radius="sharp"\]\s*\{[^}]*--vellum-radius-sm:\s*2px;[^}]*--vellum-radius-md:\s*4px;[^}]*--vellum-radius-lg:\s*6px;/s,
    );
    expect(css).toMatch(
      /\.webmail-vellum-root\[data-radius="rounded"\]\s*\{[^}]*--vellum-radius-sm:\s*8px;[^}]*--vellum-radius-md:\s*12px;[^}]*--vellum-radius-lg:\s*16px;/s,
    );

    for (const stack of ["system", "sans", "serif", "cjk"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-font-stack="${stack}"]`,
      );
    }
    expect(css).toContain("font-family: var(--vellum-font-family);");
  });

  it("defines CSS rules for all 5 Vellum layout axes", () => {
    for (const sidebar of ["full", "rail", "floating"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-layout-sidebar="${sidebar}"]`,
      );
    }
    for (const row of ["compact", "two_line", "card"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-layout-list-row="${row}"]`,
      );
    }
    for (const pane of ["flat", "card"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-layout-reading-pane="${pane}"]`,
      );
    }
    expect(css).toContain(".vellum-reading-pane");
    for (const topbar of ["standalone", "merged"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-layout-topbar="${topbar}"]`,
      );
    }
    for (const compose of ["dock", "modal", "fullscreen"]) {
      expect(css).toContain(
        `.webmail-vellum-root[data-layout-compose="${compose}"]`,
      );
    }
    expect(css).toContain(".vellum-compose-surface");
  });
});
