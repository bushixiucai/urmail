import { useEffect, useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Globe, Home } from "lucide-react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  CommandPalette,
  ConsoleTabs,
  DataTable,
  DetailDrawer,
  FilterBar,
  ForbiddenState,
  InlineAlert,
  PageHeader,
  SettingsShell,
  StatCard,
  type CommandPaletteRouteItem,
} from "./index";

const mockRequest = vi.hoisted(() => vi.fn());

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; count?: number }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mockRequest,
}));

function LocationDisplay() {
  const loc = useLocation();
  return (
    <div data-testid="current-location">
      {loc.pathname}
      {loc.search}
    </div>
  );
}

describe("Console Primitives", () => {
  beforeEach(() => {
    mockRequest.mockReset();
  });

  afterEach(() => {
    vi.useRealTimers();
    cleanup();
  });

  describe("PageHeader", () => {
    it("renders title, description, badge, and actions", () => {
      render(
        <PageHeader
          title="域名管理"
          description="管理所有绑定域名与 DNS 记录"
          badge={<span>3 个域名</span>}
          actions={<button type="button">添加域名</button>}
        />,
      );

      expect(screen.getByRole("heading", { name: "域名管理" })).toBeTruthy();
      expect(screen.getByText("管理所有绑定域名与 DNS 记录")).toBeTruthy();
      expect(screen.getByText("3 个域名")).toBeTruthy();
      expect(screen.getByRole("button", { name: "添加域名" })).toBeTruthy();
    });

    it("renders optional backTo link with ArrowLeft and backLabel", () => {
      render(
        <MemoryRouter>
          <PageHeader
            title="域名详情"
            backTo="/console/domains"
            backLabel="返回域名列表"
          />
        </MemoryRouter>,
      );

      const backLink = screen.getByRole("link", { name: "返回域名列表" });
      expect(backLink.getAttribute("href")).toBe("/console/domains");
    });
  });

  describe("SettingsShell", () => {
    it("renders visible nav items, switches tabs, filters hidden items, and applies width constraint", () => {
      const onChange = vi.fn();
      const { rerender } = render(
        <SettingsShell
          items={[
            { id: "general", label: "基本设置", icon: Home },
            {
              id: "security",
              label: "安全策略",
              badge: <span>2</span>,
            },
            { id: "secret", label: "隐藏项", hidden: true },
          ]}
          value="general"
          onChange={onChange}
          ariaLabel="系统设置导航"
        >
          <div>当前设置内容</div>
        </SettingsShell>,
      );

      const tablist = screen.getByRole("tablist", { name: "系统设置导航" });
      expect(tablist.className).toContain("md:w-52");

      const generalTab = screen.getByRole("tab", { name: /基本设置/ });
      const securityTab = screen.getByRole("tab", { name: /安全策略/ });
      expect(generalTab.getAttribute("aria-selected")).toBe("true");
      expect(generalTab.className).toContain("bg-accent");
      expect(securityTab.getAttribute("aria-selected")).toBe("false");
      expect(screen.getByText("2")).toBeTruthy();
      expect(screen.queryByRole("tab", { name: "隐藏项" })).toBeNull();

      const tabpanel = screen.getByRole("tabpanel");
      expect(tabpanel.className).toContain("max-w-3xl");
      expect(tabpanel.className).not.toContain("max-w-5xl");

      fireEvent.click(securityTab);
      expect(onChange).toHaveBeenCalledWith("security");

      rerender(
        <SettingsShell
          items={[
            { id: "general", label: "基本设置" },
            { id: "security", label: "安全策略" },
          ]}
          value="security"
          onChange={onChange}
          wide
        >
          <div>宽屏设置内容</div>
        </SettingsShell>,
      );

      expect(screen.getByRole("tabpanel").className).toContain("max-w-5xl");
    });
  });

  describe("ConsoleTabs", () => {
    it("renders visible tabs, highlights active tab, and invokes onChange", () => {
      const onChange = vi.fn();
      render(
        <ConsoleTabs
          tabs={[
            { id: "a", label: "基本设置", count: 2 },
            { id: "b", label: "安全策略" },
            { id: "c", label: "隐藏页签", hidden: true },
          ]}
          value="a"
          onChange={onChange}
        />,
      );

      const tabA = screen.getByRole("tab", { name: /基本设置/ });
      const tabB = screen.getByRole("tab", { name: "安全策略" });
      expect(tabA.getAttribute("aria-selected")).toBe("true");
      expect(tabB.getAttribute("aria-selected")).toBe("false");
      expect(screen.getByText("2")).toBeTruthy();
      expect(screen.queryByRole("tab", { name: "隐藏页签" })).toBeNull();

      fireEvent.click(tabB);
      expect(onChange).toHaveBeenCalledWith("b");
    });

    it("supports optional custom badge alongside underline active indicator", () => {
      render(
        <ConsoleTabs
          tabs={[
            {
              id: "sites",
              label: "站点管理",
              badge: <span data-testid="tab-custom-badge">NEW</span>,
            },
          ]}
          value="sites"
          onChange={vi.fn()}
        />,
      );

      const tab = screen.getByRole("tab", { name: /站点管理/ });
      expect(tab.className).toContain("border-foreground");
      expect(screen.getByTestId("tab-custom-badge").textContent).toBe("NEW");
    });
  });

  describe("StatCard", () => {
    it("renders title, value, hint, and optional link", () => {
      render(
        <MemoryRouter>
          <StatCard
            title="绑定域名"
            value={12}
            icon={Globe}
            hint="10 活跃"
            to="/console/domains"
          />
        </MemoryRouter>,
      );

      expect(screen.getByText("绑定域名")).toBeTruthy();
      expect(screen.getByText("12")).toBeTruthy();
      expect(screen.getByText("10 活跃")).toBeTruthy();
      const link = screen.getByRole("link");
      expect(link.getAttribute("href")).toBe("/console/domains");
      expect(link.className).toContain("focus-visible:ring-2");
      expect(link.className).toContain("focus-visible:ring-ring");
      expect(link.className).toContain("focus-visible:ring-offset-2");
    });

    it("renders optional status dot and trend indicator", () => {
      const { container } = render(
        <StatCard title="投递队列" value={0} status="healthy" trend="+0%" />,
      );

      expect(screen.getByText("投递队列")).toBeTruthy();
      expect(screen.getByText("+0%")).toBeTruthy();
      expect(container.querySelector(".rounded-full")).toBeTruthy();
    });
  });

  describe("DataTable", () => {
    interface RowItem {
      id: string;
      name: string;
    }

    const columns = [
      {
        id: "name",
        header: "名称",
        cell: ({ row }: { row: { original: RowItem } }) => (
          <span>{row.original.name}</span>
        ),
      },
    ];

    it("renders loading skeleton rows when loading=true", () => {
      const { container } = render(
        <DataTable
          columns={columns}
          data={[{ id: "1", name: "example.com" }]}
          loading
          skeletonRows={3}
        />,
      );

      expect(screen.queryByText("example.com")).toBeNull();
      const bodyRows = container.querySelectorAll("tbody tr");
      expect(bodyRows.length).toBe(3);
    });

    it("renders empty state when data is empty", () => {
      render(
        <DataTable
          columns={columns}
          data={[]}
          emptyTitle="暂无域名"
          emptyDescription="点击右上角添加第一个域名"
          emptyAction={<button type="button">立即添加</button>}
        />,
      );

      expect(screen.getByText("暂无域名")).toBeTruthy();
      expect(screen.getByText("点击右上角添加第一个域名")).toBeTruthy();
      expect(screen.getByRole("button", { name: "立即添加" })).toBeTruthy();
    });

    it("supports row selection and bulk actions bar", () => {
      const bulkActionSpy = vi.fn();
      function SelectionHarness() {
        const [selection, setSelection] = useState<Record<string, boolean>>({});
        return (
          <DataTable
            columns={columns}
            data={[
              { id: "1", name: "alpha.example" },
              { id: "2", name: "beta.example" },
            ]}
            getRowId={(row) => row.id}
            enableRowSelection
            rowSelection={selection}
            onRowSelectionChange={setSelection}
            bulkActions={(rows, clear) => (
              <div className="flex gap-2">
                <button
                  type="button"
                  onClick={() => bulkActionSpy(rows.map((r) => r.id))}
                >
                  批量操作
                </button>
                <button type="button" onClick={clear}>
                  取消选择
                </button>
              </div>
            )}
          />
        );
      }

      render(<SelectionHarness />);

      expect(screen.queryByRole("button", { name: "批量操作" })).toBeNull();

      const rowCheckboxes = screen.getAllByRole("checkbox", { name: "选择行" });
      fireEvent.click(rowCheckboxes[0]);

      expect(screen.getByText("已选 1 项")).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "批量操作" }));
      expect(bulkActionSpy).toHaveBeenCalledWith(["1"]);

      fireEvent.click(screen.getByRole("button", { name: "取消选择" }));
      expect(screen.queryByRole("button", { name: "批量操作" })).toBeNull();
    });

    it("hides selection checkboxes when enableRowSelection is false", () => {
      render(
        <DataTable
          columns={columns}
          data={[
            { id: "1", name: "alpha.example" },
            { id: "2", name: "beta.example" },
          ]}
          getRowId={(row) => row.id}
        />,
      );

      expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
    });
  });

  describe("FilterBar", () => {
    it("debounces search input and supports reset and refresh", () => {
      vi.useFakeTimers();
      const onSearchChange = vi.fn();
      const onReset = vi.fn();
      const onRefresh = vi.fn();

      render(
        <FilterBar
          search=""
          onSearchChange={onSearchChange}
          searchPlaceholder="搜索关键词..."
          debounceMs={200}
          hasActiveFilters
          onReset={onReset}
          onRefresh={onRefresh}
        />,
      );

      const input = screen.getByPlaceholderText("搜索关键词...");
      fireEvent.change(input, { target: { value: "mail" } });
      expect(onSearchChange).not.toHaveBeenCalled();

      act(() => {
        vi.advanceTimersByTime(200);
      });
      expect(onSearchChange).toHaveBeenCalledWith("mail");

      fireEvent.click(screen.getByRole("button", { name: "重置" }));
      expect(onReset).toHaveBeenCalledTimes(1);

      fireEvent.click(screen.getByRole("button", { name: "刷新" }));
      expect(onRefresh).toHaveBeenCalledTimes(1);
    });

    it("renders optional actions next to refresh button", () => {
      const onAction = vi.fn();
      const onRefresh = vi.fn();

      render(
        <FilterBar
          onRefresh={onRefresh}
          actions={
            <button type="button" onClick={onAction}>
              批量选择
            </button>
          }
        />,
      );

      const actionBtn = screen.getByRole("button", { name: "批量选择" });
      const refreshBtn = screen.getByRole("button", { name: "刷新" });
      expect(actionBtn.parentElement).toBe(refreshBtn.parentElement);

      fireEvent.click(actionBtn);
      expect(onAction).toHaveBeenCalledTimes(1);
    });
  });

  describe("DetailDrawer", () => {
    it("renders title, description, body, and footer when open", () => {
      render(
        <DetailDrawer
          open
          onOpenChange={vi.fn()}
          title="详情标题"
          description="详情说明"
          footer={<button type="button">关闭</button>}
        >
          <div>主体内容</div>
        </DetailDrawer>,
      );

      expect(screen.getByText("详情标题")).toBeTruthy();
      expect(screen.getByText("详情说明")).toBeTruthy();
      expect(screen.getByText("主体内容")).toBeTruthy();
      expect(screen.getByRole("button", { name: "关闭" })).toBeTruthy();
    });
  });

  describe("InlineAlert", () => {
    it("renders destructive and status variants with title, message, and action", () => {
      const { rerender } = render(
        <InlineAlert
          variant="destructive"
          title="发生错误"
          message="同步失败"
          action={<button type="button">重试</button>}
        />,
      );

      expect(screen.getByRole("alert")).toBeTruthy();
      expect(screen.getByText("发生错误")).toBeTruthy();
      expect(screen.getByText("同步失败")).toBeTruthy();
      expect(screen.getByRole("button", { name: "重试" })).toBeTruthy();

      rerender(<InlineAlert variant="warning" message="存在预警" />);
      expect(screen.getByRole("status")).toBeTruthy();
      expect(screen.getByText("存在预警")).toBeTruthy();
    });
  });

  describe("ForbiddenState", () => {
    it("renders required permissions and link back to console", () => {
      render(
        <MemoryRouter>
          <ForbiddenState
            requiredPermissions={["admins:read", "admins:manage"]}
          />
        </MemoryRouter>,
      );

      expect(
        screen.getByRole("heading", { name: "暂无权限访问此页面" }),
      ).toBeTruthy();
      expect(screen.getByText("admins:read | admins:manage")).toBeTruthy();
      const backLink = screen.getByRole("link", { name: "返回控制台总览" });
      expect(backLink.getAttribute("href")).toBe("/console");
    });
  });

  describe("CommandPalette", () => {
    const routes: CommandPaletteRouteItem[] = [
      { name: "控制台总览", href: "/console", group: "总览", icon: Home },
      {
        name: "域名管理",
        href: "/console/domains",
        group: "邮件资产",
        icon: Globe,
      },
    ];

    function PaletteHarness() {
      const [open, setOpen] = useState(false);

      useEffect(() => {
        const onKeyDown = (e: KeyboardEvent) => {
          if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
            e.preventDefault();
            setOpen((prev) => !prev);
          }
        };
        window.addEventListener("keydown", onKeyDown);
        return () => window.removeEventListener("keydown", onKeyDown);
      }, []);

      return (
        <>
          <LocationDisplay />
          <CommandPalette open={open} onOpenChange={setOpen} routes={routes} />
        </>
      );
    }

    it("opens with Cmd+K / Ctrl+K, navigates to route, and performs debounced asset search", async () => {
      mockRequest.mockResolvedValue({
        domains: [{ id: 7, fqdn: "acme.example", status: "active" }],
        mailboxes: [
          {
            id: 9,
            address: "alice@acme.example",
            display_name: "Alice",
            status: "active",
          },
        ],
      });

      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });

      render(
        <QueryClientProvider client={qc}>
          <MemoryRouter initialEntries={["/console"]}>
            <PaletteHarness />
          </MemoryRouter>
        </QueryClientProvider>,
      );

      expect(
        screen.queryByPlaceholderText("输入页面名称、域名或邮箱地址..."),
      ).toBeNull();

      // Open with Cmd+K
      fireEvent.keyDown(window, { key: "k", metaKey: true });
      const input =
        await screen.findByPlaceholderText("输入页面名称、域名或邮箱地址...");
      expect(input).toBeTruthy();

      // Close with Ctrl+K toggle, then reopen with Ctrl+K
      fireEvent.keyDown(window, { key: "k", ctrlKey: true });
      await waitFor(() => {
        expect(
          screen.queryByPlaceholderText("输入页面名称、域名或邮箱地址..."),
        ).toBeNull();
      });
      fireEvent.keyDown(window, { key: "k", ctrlKey: true });
      const reopenedInput =
        await screen.findByPlaceholderText("输入页面名称、域名或邮箱地址...");

      // Debounced search for >= 2 chars
      fireEvent.change(reopenedInput, { target: { value: "acme" } });
      await waitFor(() => {
        expect(mockRequest).toHaveBeenCalledWith(
          "/api/v1/console/search?q=acme&limit=6",
          expect.objectContaining({ signal: expect.any(AbortSignal) }),
        );
      });

      expect(await screen.findByText("acme.example")).toBeTruthy();
      expect(screen.getByText("alice@acme.example")).toBeTruthy();

      // Navigate via search result
      fireEvent.click(screen.getByText("acme.example"));
      await waitFor(() => {
        expect(screen.getByTestId("current-location").textContent).toBe(
          "/console/domains/7",
        );
      });

      // Reopen with Cmd+K and test quick route navigation
      fireEvent.keyDown(window, { key: "k", metaKey: true });
      const domainRouteOption = await screen.findByRole("option", {
        name: /域名管理/,
      });
      fireEvent.click(domainRouteOption);
      await waitFor(() => {
        expect(screen.getByTestId("current-location").textContent).toBe(
          "/console/domains",
        );
      });
    });

    it("supports ArrowDown, ArrowUp, Home, End, and Enter keyboard navigation with listbox ARIA", async () => {
      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });

      render(
        <QueryClientProvider client={qc}>
          <MemoryRouter initialEntries={["/console"]}>
            <PaletteHarness />
          </MemoryRouter>
        </QueryClientProvider>,
      );

      fireEvent.keyDown(window, { key: "k", metaKey: true });
      const input =
        await screen.findByPlaceholderText("输入页面名称、域名或邮箱地址...");

      const listbox = screen.getByRole("listbox");
      expect(listbox).toBeTruthy();

      const options = screen.getAllByRole("option");
      expect(options).toHaveLength(2);
      expect(options[0].getAttribute("aria-selected")).toBe("true");
      expect(options[1].getAttribute("aria-selected")).toBe("false");
      expect(input.getAttribute("aria-activedescendant")).toBe(options[0].id);

      // ArrowDown moves selection to second option
      fireEvent.keyDown(input, { key: "ArrowDown" });
      expect(options[0].getAttribute("aria-selected")).toBe("false");
      expect(options[1].getAttribute("aria-selected")).toBe("true");
      expect(input.getAttribute("aria-activedescendant")).toBe(options[1].id);

      // ArrowUp returns selection to first option
      fireEvent.keyDown(input, { key: "ArrowUp" });
      expect(options[0].getAttribute("aria-selected")).toBe("true");
      expect(input.getAttribute("aria-activedescendant")).toBe(options[0].id);

      // End jumps to last option, Home jumps to first
      fireEvent.keyDown(input, { key: "End" });
      expect(options[1].getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(input, { key: "Home" });
      expect(options[0].getAttribute("aria-selected")).toBe("true");

      // ArrowDown to 域名管理 and press Enter to navigate
      fireEvent.keyDown(input, { key: "ArrowDown" });
      fireEvent.keyDown(input, { key: "Enter" });
      await waitFor(() => {
        expect(screen.getByTestId("current-location").textContent).toBe(
          "/console/domains",
        );
      });
    });
  });
});
