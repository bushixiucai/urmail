import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type KeyboardEvent,
} from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowRight, Globe, Inbox, Search } from "lucide-react";
import { request } from "@/lib/api/client";
import { consoleQueryKeys } from "@/lib/query/keys";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

export interface CommandPaletteRouteItem {
  name: string;
  href: string;
  group: string;
  icon: ComponentType<{ className?: string }>;
  external?: boolean;
}

interface SearchResponse {
  domains: Array<{
    id: number;
    fqdn: string;
    status: string;
    lifecycle_state?: string;
  }>;
  mailboxes: Array<{
    id: number;
    address: string;
    display_name?: string | null;
    status: string;
  }>;
}

interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  routes: CommandPaletteRouteItem[];
}

interface FlatActionItem {
  href: string;
  external?: boolean;
}

export function CommandPalette({
  open,
  onOpenChange,
  routes,
}: CommandPaletteProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const listboxId = useId();
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      setDebouncedQuery("");
      setActiveIndex(0);
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(query.trim());
    }, 200);
    return () => window.clearTimeout(timer);
  }, [open, query]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query, open]);

  const { data: searchResult, isFetching } = useQuery({
    queryKey: consoleQueryKeys.search(debouncedQuery),
    queryFn: ({ signal }) =>
      request<SearchResponse>(
        `/api/v1/console/search?q=${encodeURIComponent(debouncedQuery)}&limit=6`,
        { signal },
      ),
    enabled: open && debouncedQuery.length >= 2,
    staleTime: 15_000,
  });

  const matchedRoutes = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return routes.slice(0, 8);
    return routes.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.group.toLowerCase().includes(q) ||
        item.href.toLowerCase().includes(q),
    );
  }, [query, routes]);

  const domains = useMemo(
    () => (debouncedQuery.length >= 2 ? (searchResult?.domains ?? []) : []),
    [debouncedQuery, searchResult?.domains],
  );
  const mailboxes = useMemo(
    () => (debouncedQuery.length >= 2 ? (searchResult?.mailboxes ?? []) : []),
    [debouncedQuery, searchResult?.mailboxes],
  );

  const flatItems = useMemo<FlatActionItem[]>(() => {
    const items: FlatActionItem[] = matchedRoutes.map((item) => ({
      href: item.href,
      external: item.external,
    }));
    for (const d of domains) {
      items.push({ href: `/console/domains/${d.id}` });
    }
    for (const m of mailboxes) {
      items.push({
        href: `/console/mailboxes?q=${encodeURIComponent(m.address)}`,
      });
    }
    return items;
  }, [matchedRoutes, domains, mailboxes]);

  const clampedActiveIndex =
    flatItems.length > 0 ? Math.min(activeIndex, flatItems.length - 1) : -1;

  const optionId = (index: number) => `${listboxId}-option-${index}`;
  const activeDescendantId =
    clampedActiveIndex >= 0 ? optionId(clampedActiveIndex) : undefined;

  useEffect(() => {
    if (!open || clampedActiveIndex < 0) return;
    itemRefs.current[clampedActiveIndex]?.scrollIntoView?.({
      block: "nearest",
    });
  }, [clampedActiveIndex, open]);

  const go = useCallback(
    (href: string, external?: boolean) => {
      onOpenChange(false);
      if (external) {
        window.location.assign(href);
        return;
      }
      navigate(href);
    },
    [navigate, onOpenChange],
  );

  const handleInputKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (flatItems.length === 0) return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((prev) => (prev + 1) % flatItems.length);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex(
        (prev) => (prev - 1 + flatItems.length) % flatItems.length,
      );
    } else if (event.key === "Home") {
      event.preventDefault();
      setActiveIndex(0);
    } else if (event.key === "End") {
      event.preventDefault();
      setActiveIndex(flatItems.length - 1);
    } else if (event.key === "Enter") {
      const target = flatItems[clampedActiveIndex];
      if (target) {
        event.preventDefault();
        go(target.href, target.external);
      }
    }
  };

  const domainOffset = matchedRoutes.length;
  const mailboxOffset = matchedRoutes.length + domains.length;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="p-0 gap-0 max-w-lg overflow-hidden">
        <DialogHeader className="sr-only">
          <DialogTitle>
            {t("console.command.title", { defaultValue: "快捷命令与搜索" })}
          </DialogTitle>
          <DialogDescription>
            {t("console.command.desc", {
              defaultValue: "跳转控制台页面或搜索域名与邮箱",
            })}
          </DialogDescription>
        </DialogHeader>

        <div className="flex items-center border-b border-border px-3.5 py-2.5 gap-2">
          <Search className="h-4 w-4 text-muted-foreground shrink-0" />
          <Input
            role="combobox"
            aria-expanded={open}
            aria-autocomplete="list"
            aria-controls={listboxId}
            aria-activedescendant={activeDescendantId}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleInputKeyDown}
            placeholder={t("console.command.placeholder", {
              defaultValue: "输入页面名称、域名或邮箱地址...",
            })}
            className="border-0 shadow-none focus-visible:ring-0 px-0 h-8 text-sm"
            autoFocus
          />
          <kbd className="hidden sm:inline-flex items-center rounded border border-border bg-muted px-1.5 py-0.5 text-[10px] font-mono text-muted-foreground">
            ESC
          </kbd>
        </div>

        <div
          id={listboxId}
          role="listbox"
          aria-label={t("console.command.title", {
            defaultValue: "快捷命令与搜索",
          })}
          className="max-h-80 overflow-y-auto p-2 space-y-3"
        >
          {matchedRoutes.length > 0 && (
            <div className="space-y-1">
              <div className="px-2 py-1 text-[11px] font-medium text-muted-foreground">
                {t("console.command.pages", { defaultValue: "导航页面" })}
              </div>
              {matchedRoutes.map((item, idx) => {
                const Icon = item.icon;
                const isActive = clampedActiveIndex === idx;
                return (
                  <button
                    key={item.href}
                    ref={(el) => {
                      itemRefs.current[idx] = el;
                    }}
                    id={optionId(idx)}
                    role="option"
                    aria-selected={isActive}
                    type="button"
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => go(item.href, item.external)}
                    className={cn(
                      "w-full flex items-center justify-between gap-2 rounded-md px-2.5 py-2 text-sm text-left transition-colors cursor-pointer",
                      isActive
                        ? "bg-[var(--console-nav-active,var(--muted))] text-foreground"
                        : "hover:bg-muted",
                    )}
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      <Icon className="h-4 w-4 text-muted-foreground shrink-0" />
                      <span className="truncate font-medium">{item.name}</span>
                      <span className="text-xs text-muted-foreground truncate">
                        {item.group}
                      </span>
                    </span>
                    <ArrowRight className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                  </button>
                );
              })}
            </div>
          )}

          {debouncedQuery.length >= 2 && (
            <div className="space-y-1">
              <div className="px-2 py-1 text-[11px] font-medium text-muted-foreground flex items-center justify-between">
                <span>
                  {t("console.command.assets", {
                    defaultValue: "匹配的域名与邮箱",
                  })}
                </span>
                {isFetching && (
                  <span className="text-[11px]">{t("state.loading")}</span>
                )}
              </div>

              {domains.map((d, idx) => {
                const flatIdx = domainOffset + idx;
                const isActive = clampedActiveIndex === flatIdx;
                return (
                  <button
                    key={`domain-${d.id}`}
                    ref={(el) => {
                      itemRefs.current[flatIdx] = el;
                    }}
                    id={optionId(flatIdx)}
                    role="option"
                    aria-selected={isActive}
                    type="button"
                    onMouseEnter={() => setActiveIndex(flatIdx)}
                    onClick={() => go(`/console/domains/${d.id}`)}
                    className={cn(
                      "w-full flex items-center justify-between gap-2 rounded-md px-2.5 py-2 text-sm text-left transition-colors cursor-pointer",
                      isActive
                        ? "bg-[var(--console-nav-active,var(--muted))] text-foreground"
                        : "hover:bg-muted",
                    )}
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      <Globe className="h-4 w-4 text-muted-foreground shrink-0" />
                      <span className="truncate font-medium">{d.fqdn}</span>
                    </span>
                    <Badge variant="outline" className="text-[11px]">
                      {d.lifecycle_state ?? d.status}
                    </Badge>
                  </button>
                );
              })}

              {mailboxes.map((m, idx) => {
                const flatIdx = mailboxOffset + idx;
                const isActive = clampedActiveIndex === flatIdx;
                return (
                  <button
                    key={`mailbox-${m.id}`}
                    ref={(el) => {
                      itemRefs.current[flatIdx] = el;
                    }}
                    id={optionId(flatIdx)}
                    role="option"
                    aria-selected={isActive}
                    type="button"
                    onMouseEnter={() => setActiveIndex(flatIdx)}
                    onClick={() =>
                      go(
                        `/console/mailboxes?q=${encodeURIComponent(m.address)}`,
                      )
                    }
                    className={cn(
                      "w-full flex items-center justify-between gap-2 rounded-md px-2.5 py-2 text-sm text-left transition-colors cursor-pointer",
                      isActive
                        ? "bg-[var(--console-nav-active,var(--muted))] text-foreground"
                        : "hover:bg-muted",
                    )}
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      <Inbox className="h-4 w-4 text-muted-foreground shrink-0" />
                      <span className="truncate font-medium">{m.address}</span>
                      {m.display_name && (
                        <span className="text-xs text-muted-foreground truncate">
                          {m.display_name}
                        </span>
                      )}
                    </span>
                    <Badge variant="secondary" className="text-[11px]">
                      {m.status}
                    </Badge>
                  </button>
                );
              })}

              {!isFetching &&
                domains.length === 0 &&
                mailboxes.length === 0 && (
                  <p className="px-2.5 py-2 text-xs text-muted-foreground">
                    {t("console.command.no_results", {
                      defaultValue: "未找到匹配的域名或邮箱",
                    })}
                  </p>
                )}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
