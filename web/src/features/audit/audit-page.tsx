import { useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { Download, Eye, ScrollText } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import {
  ApiRequestError,
  getSessionToken,
  parseApiErrorPayload,
  request,
} from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  DataTable,
  DetailDrawer,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import { NotificationsAuditTabs } from "@/features/notifications/notifications-page";

interface AuditLog {
  id: number;
  action: string;
  target_type?: string | null;
  target_id?: string | null;
  actor_user_id?: number | null;
  actor_ip?: string | null;
  created_at: string;
  detail?: { status?: number; outcome?: string; phase?: string };
}

const emptyFilters = {
  actor_user_id: "",
  action: "",
  target_type: "",
  target_id: "",
  from: "",
  to: "",
};

export function AuditPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const errorMessage = useApiErrorMessage();
  const mayExport = auth ? auth.hasPermission("audit:export") : false;

  const [filters, setFilters] = useState(emptyFilters);
  const [query, setQuery] = useState("");
  const [cursor, setCursor] = useState("");
  const [history, setHistory] = useState<string[]>([]);
  const [exporting, setExporting] = useState(false);
  const [selectedLog, setSelectedLog] = useState<AuditLog | null>(null);

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.auditLogs({ query, cursor }),
    queryFn: ({ signal }) => {
      const params = new URLSearchParams(query);
      params.set("limit", "100");
      if (cursor) params.set("cursor", cursor);
      return request<{ logs: AuditLog[]; next_cursor?: string }>(
        `/api/v1/audit?${params.toString()}`,
        { signal },
      );
    },
  });

  const logs = data?.logs ?? [];
  const next = data?.next_cursor ?? "";

  const apply = (event: FormEvent) => {
    event.preventDefault();
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(filters)) {
      if (value) {
        params.set(
          key,
          key === "from" || key === "to"
            ? new Date(value).toISOString()
            : value,
        );
      }
    }
    setCursor("");
    setHistory([]);
    setQuery(params.toString());
  };

  const download = async () => {
    setExporting(true);
    try {
      const token = getSessionToken();
      const response = await fetch(`/api/v1/audit/export?${query}`, {
        credentials: "include",
        headers: token ? { Authorization: `Bearer ${token}` } : {},
      });
      if (!response.ok) {
        const parsed = parseApiErrorPayload(
          await response.json().catch(() => null),
        );
        throw new ApiRequestError(
          response.status,
          parsed ?? { error: { code: "REQUEST_FAILED" } },
        );
      }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement("a");
      link.href = url;
      link.download = "audit.csv";
      link.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setExporting(false);
    }
  };

  const columns: ColumnDef<AuditLog, unknown>[] = [
    {
      id: "action",
      header: t("page.audit.filter_action", { defaultValue: "操作" }),
      cell: ({ row }) => (
        <Badge variant="outline" className="font-mono text-xs">
          {row.original.action}
        </Badge>
      ),
    },
    {
      id: "target",
      header: t("page.audit.col_target", { defaultValue: "目标" }),
      cell: ({ row }) => (
        <span className="text-sm text-muted-foreground break-all">
          {row.original.target_type ?? "—"} {row.original.target_id ?? ""}
        </span>
      ),
    },
    {
      id: "outcome",
      header: t("page.dashboard.status", { defaultValue: "结果" }),
      cell: ({ row }) => {
        const outcome = row.original.detail?.outcome;
        return (
          <Badge
            variant={
              outcome === "succeeded"
                ? "success"
                : outcome === "failed"
                  ? "destructive"
                  : "secondary"
            }
          >
            {outcome
              ? t(`page.audit.outcome_${outcome}`, { defaultValue: outcome })
              : t("page.audit.outcome_unknown")}{" "}
            {row.original.detail?.status ?? ""}
          </Badge>
        );
      },
    },
    {
      id: "actor",
      header: t("page.audit.col_actor", { defaultValue: "操作人与 IP" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground">
          {t("page.audit.actor", { id: row.original.actor_user_id ?? "—" })} ·{" "}
          {row.original.actor_ip ?? "—"}
        </span>
      ),
    },
    {
      id: "created_at",
      header: t("common.created_at", { defaultValue: "时间" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatH23DateTime(row.original.created_at)}
        </span>
      ),
    },
    {
      id: "view",
      header: () => <span className="sr-only">{t("common.actions")}</span>,
      cell: ({ row }) => (
        <div className="flex justify-end">
          <Button
            size="sm"
            variant="ghost"
            aria-label={t("action.view", { defaultValue: "详情" })}
            onClick={(e) => {
              e.stopPropagation();
              setSelectedLog(row.original);
            }}
          >
            <Eye className="h-3.5 w-3.5" />
          </Button>
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.audit.title")}
        description={t("page.audit.subtitle")}
        actions={
          mayExport ? (
            <Button
              size="sm"
              variant="outline"
              disabled={isLoading || exporting}
              onClick={() => void download()}
            >
              <Download className="h-3.5 w-3.5 mr-1.5" />
              {t("page.audit.export")}
            </Button>
          ) : undefined
        }
      />

      <NotificationsAuditTabs active="audit" />

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("page.audit.filters")}</CardTitle>
        </CardHeader>
        <CardContent>
          <form
            onSubmit={apply}
            className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3"
          >
            {(Object.keys(emptyFilters) as (keyof typeof emptyFilters)[]).map(
              (key) => (
                <label key={key} className="space-y-1 text-xs font-medium">
                  <span className="text-muted-foreground">
                    {t(`page.audit.filter_${key}`)}
                  </span>
                  <Input
                    type={
                      key === "from" || key === "to"
                        ? "datetime-local"
                        : key === "actor_user_id"
                          ? "number"
                          : "text"
                    }
                    min={key === "actor_user_id" ? 1 : undefined}
                    value={filters[key]}
                    onChange={(event) =>
                      setFilters((value) => ({
                        ...value,
                        [key]: event.target.value,
                      }))
                    }
                  />
                </label>
              ),
            )}
            <div className="flex flex-wrap gap-2 sm:col-span-2 lg:col-span-3">
              <Button size="sm" disabled={isFetching} type="submit">
                {t("page.audit.apply")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                type="button"
                onClick={() => {
                  setFilters(emptyFilters);
                  setQuery("");
                  setCursor("");
                  setHistory([]);
                }}
              >
                {t("action.reset", { defaultValue: "重置" })}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      {error && (
        <InlineAlert
          variant="destructive"
          message={errorMessage(error)}
          action={
            <Button size="sm" variant="outline" onClick={() => void refetch()}>
              {t("action.retry")}
            </Button>
          }
        />
      )}

      <DataTable
        columns={columns}
        data={logs}
        getRowId={(l) => String(l.id)}
        loading={isLoading}
        emptyIcon={<ScrollText className="h-5 w-5" />}
        emptyTitle={t("page.audit.empty")}
        onRowClick={(log) => setSelectedLog(log)}
      />

      <div className="flex flex-wrap items-center gap-3">
        <Button
          size="sm"
          variant="outline"
          disabled={isFetching || history.length === 0}
          onClick={() => {
            setCursor(history[history.length - 1] ?? "");
            setHistory((value) => value.slice(0, -1));
          }}
        >
          {t("page.audit.previous")}
        </Button>
        <span className="text-xs text-muted-foreground tabular-nums">
          {t("page.audit.page", { number: history.length + 1 })}
        </span>
        <Button
          size="sm"
          variant="outline"
          disabled={isFetching || !next}
          onClick={() => {
            setHistory((value) => [...value, cursor]);
            setCursor(next);
          }}
        >
          {t("page.audit.next")}
        </Button>
      </div>

      <DetailDrawer
        open={selectedLog !== null}
        onOpenChange={(open) => !open && setSelectedLog(null)}
        title={selectedLog?.action ?? ""}
        description={
          selectedLog ? formatH23DateTime(selectedLog.created_at) : undefined
        }
      >
        {selectedLog && (
          <pre className="rounded-lg border border-border bg-muted/40 p-4 text-xs font-mono overflow-x-auto whitespace-pre-wrap break-all">
            {JSON.stringify(selectedLog, null, 2)}
          </pre>
        )}
      </DetailDrawer>
    </div>
  );
}
