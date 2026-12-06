import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ConsoleLayout } from "./console-layout";

const authState = vi.hoisted(() => ({
  admin: {
    role_preset: "mail_admin" as const,
    is_super_admin: false,
    permissions: ["domains:read", "mailboxes:read", "aliases:read"],
    domain_scope: "selected" as const,
    allowed_domain_ids: [1, 2],
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/app/auth-context", () => {
  const value = {
    user: {
      id: 1,
      email: "mail@example.test",
      display_name: "Mail Admin",
      locale: "zh-CN",
    },
    isAdmin: false,
    admin: authState.admin,
    isSuperAdmin: authState.admin.is_super_admin,
    domainScope: authState.admin.domain_scope,
    allowedDomainIds: authState.admin.allowed_domain_ids,
    hasPermission: (p: string) =>
      authState.admin.is_super_admin || authState.admin.permissions.includes(p),
    hasAnyPermission: (...perms: string[]) =>
      authState.admin.is_super_admin ||
      perms.some((p) => authState.admin.permissions.includes(p)),
    logout: vi.fn(),
  };
  return {
    useAuth: () => value,
    useOptionalAuth: () => value,
  };
});

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "zh-CN", setLocale: vi.fn() }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    setMode: vi.fn(),
    resolvedTheme: "light",
  }),
}));

vi.mock("@/components/brand/public-brand", () => ({
  BrandAppearance: () => null,
  usePublicBrand: () => ({ name: "urMail" }),
}));

vi.mock("@/features/auth/public-status", () => ({
  usePublicStatus: () => ({ quarantined: false }),
}));

vi.mock("@/features/webmail/use-mailbox-native", () => ({
  useMailboxNative: () => ({ native: true }),
}));

vi.mock("@/lib/api/client", () => ({
  request: vi.fn().mockResolvedValue({}),
}));

describe("ConsoleLayout", () => {
  beforeEach(() => {
    authState.admin = {
      role_preset: "mail_admin",
      is_super_admin: false,
      permissions: ["domains:read", "mailboxes:read", "aliases:read"],
      domain_scope: "selected",
      allowed_domain_ids: [1, 2],
    };
  });

  afterEach(() => {
    cleanup();
  });

  it("hides unauthorized groups/items and displays domain scope badge", () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <MemoryRouter initialEntries={["/console/domains"]}>
            <ConsoleLayout>
              <div>Content</div>
            </ConsoleLayout>
          </MemoryRouter>
        </TooltipProvider>
      </QueryClientProvider>,
    );

    expect(screen.getAllByText("域名管理").length).toBeGreaterThan(0);
    expect(screen.getByText("邮箱管理")).toBeTruthy();
    expect(screen.getByText("邮件别名")).toBeTruthy();
    expect(screen.getByText("限 2 个域名")).toBeTruthy();

    // Unauthorized items are hidden
    expect(screen.queryByText("管理员与权限")).toBeNull();
    expect(screen.queryByText("系统设置与诊断")).toBeNull();
    expect(screen.queryByText("审计日志")).toBeNull();
  });
});
