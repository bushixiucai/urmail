import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// The brand token gates the unread dot, the reading-row indicator bar and the
// list focus ring; when it is missing every consumer computes to transparent.
const css = readFileSync(
  join(process.cwd(), "src/features/webmail-next/theme-default.css"),
  "utf8",
);

describe("theme-default tokens", () => {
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
      "--um-brand-strong": "#1d4ed8",
      "--um-brand-soft": "#eff6ff",
      "--um-ink-disabled": "#d6d3d1",
      "--um-surface-muted": "#f2efe9",
      "--um-warning-strong": "#d97706",
      "--um-ai-accent": "#d97706",
      "--um-ai-accent-strong": "#b45309",
      "--um-warning-fill": "#fef3c7",
      "--um-warning-border": "#fde68a",
      "--um-warning-text": "#92400e",
      "--um-warning-text-strong": "#b45309",
      "--um-danger-fill": "#fee2e2",
      "--um-danger-fill-soft": "#fef2f2",
      "--um-danger-border": "#fecaca",
      "--um-danger-text": "#991b1b",
      "--um-danger-strong": "#dc2626",
      "--um-success-fill": "#f0fdf4",
      "--um-success-border": "#bbf7d0",
      "--um-success-text": "#166534",
    };
    for (const [token, value] of Object.entries(spec)) {
      expect(rootBlock, `missing ${token} (expected ${value})`).toMatch(
        new RegExp(`${token}:\\s*${value.replace("#", "#")}\\s*;`, "i"),
      );
    }
  });

  // 品牌回归批次 1（pm-brand-batch1-1，裁定 D1/D2/D3）：T1 主操作墨色、
  // T2 AI 琥珀软底、T3 um-shell 作用域桥。缺一个消费处就会解析失败。
  it("registers the T1 cta and T2 ai-soft tokens with the spec values", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    const spec = {
      "--um-cta": "--um-cta: var(--um-ink);",
      "--um-cta-hover": "--um-cta-hover: var(--um-ink-hover);",
      "--um-cta-foreground": "--um-cta-foreground: #ffffff;",
      "--um-ai-accent-soft": "--um-ai-accent-soft: #fdf3e7;",
    };
    for (const [token, needle] of Object.entries(spec)) {
      expect(rootBlock, `missing ${token}`).toContain(needle);
    }
  });

  it("bridges shadcn surfaces via the .um-shell scope (D3)", () => {
    const block = css.slice(css.indexOf(".um-shell"));
    const spec = {
      "--background": "--background: #f9f7f3;",
      "--card": "--card: #ffffff;",
      "--muted": "--muted: #f2efe9;",
      "--border": "--border: rgba(28, 25, 23, 0.08);",
      "--primary": "--primary: #1c1917;",
    };
    for (const [token, needle] of Object.entries(spec)) {
      expect(block, `um-shell missing ${token}`).toContain(needle);
    }
  });

  it("retires the batch-2 merge targets (info token removed, values confirmed)", () => {
    const rootBlock = css.slice(
      css.indexOf(":root"),
      css.indexOf("}", css.indexOf(":root")),
    );
    // --um-color-info 已删除（无消费方，归并 warning/danger）。
    expect(rootBlock).not.toMatch(/--um-color-info/);
    // Vellum Editorial 暖纸行悬停值
    expect(rootBlock).toMatch(
      /--um-row-hover:\s*rgba\(28,\s*25,\s*23,\s*0\.04\)\s*;/i,
    );
    // #3F3F46 归并 ink-secondary（ink-read 不再独立取色）。
    expect(rootBlock).toMatch(
      /--um-ink-read:\s*var\(--um-ink-secondary\)\s*;/i,
    );
  });

  it("defines radius and font-stack presets scoped under .um-workspace-root", () => {
    for (const preset of ["sharp", "standard", "rounded"]) {
      expect(css).toContain(`.um-workspace-root[data-radius="${preset}"]`);
    }
    expect(css).toMatch(
      /\.um-workspace-root\[data-radius="sharp"\]\s*\{[^}]*--um-radius-sm:\s*2px;[^}]*--um-radius-md:\s*4px;[^}]*--um-radius-lg:\s*6px;/s,
    );
    expect(css).toMatch(
      /\.um-workspace-root\[data-radius="rounded"\]\s*\{[^}]*--um-radius-sm:\s*8px;[^}]*--um-radius-md:\s*12px;[^}]*--um-radius-lg:\s*16px;/s,
    );

    for (const stack of ["system", "sans", "serif", "cjk"]) {
      expect(css).toContain(`.um-workspace-root[data-font-stack="${stack}"]`);
    }
    expect(css).toContain("font-family: var(--um-font-family);");
  });

  it("defines CSS rules for all 5 layout axes", () => {
    for (const sidebar of ["full", "rail", "floating"]) {
      expect(css).toContain(
        `.um-workspace-root[data-layout-sidebar="${sidebar}"]`,
      );
    }
    for (const row of ["compact", "two_line", "card"]) {
      expect(css).toContain(
        `.um-workspace-root[data-layout-list-row="${row}"]`,
      );
    }
    for (const pane of ["flat", "card"]) {
      expect(css).toContain(
        `.um-workspace-root[data-layout-reading-pane="${pane}"]`,
      );
    }
    expect(css).toContain(".um-reading-pane");
    for (const topbar of ["standalone", "merged"]) {
      expect(css).toContain(
        `.um-workspace-root[data-layout-topbar="${topbar}"]`,
      );
    }
    for (const compose of ["dock", "modal", "fullscreen"]) {
      expect(css).toContain(
        `.um-workspace-root[data-layout-compose="${compose}"]`,
      );
    }
    expect(css).toContain(".um-compose-surface");
  });
});
