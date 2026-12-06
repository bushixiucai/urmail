import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { CheckCircle2, Cpu, Gauge, ReceiptText } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  ConsoleTabs,
  DataTable,
  InlineAlert,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { AIBudgetSummary } from "./ai-budget-summary";
import type { AIBudgetStatus } from "./ai-budget";
import { CloudConsent, type CloudPolicy } from "./cloud-consent";

interface Configuration {
  mode: string;
  provider: string;
  endpoint: string;
  model: string;
  enabled: boolean;
  local_only: boolean;
  credential_configured?: boolean;
}

interface Usage {
  id: number;
  mailbox_id: number;
  mode: string;
  status: string;
  cost_currency: string;
  reserved_tokens: number;
  reserved_cost_micros: number;
  actual_tokens: number | null;
  actual_tokens_exact?: string | null;
  reserved_tokens_exact?: string;
  actual_cost_micros: number | null;
}

type AITab = "provider" | "budget" | "usage";

function formatMicros(value: number): string {
  const amount = BigInt(value);
  return `${amount / 1000000n}.${(amount % 1000000n).toString().padStart(6, "0")}`;
}

export function AISettingsPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const auth = useOptionalAuth();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const canManageAI = auth ? auth.hasPermission("ai:manage") : false;

  const rawTab = searchParams.get("tab") as AITab | null;
  const activeTab: AITab =
    rawTab === "budget" || rawTab === "usage" ? rawTab : "provider";

  const [draftConfig, setDraftConfig] = useState<Configuration | null>(null);
  const [key, setKey] = useState("");
  const [models, setModels] = useState<string[]>([]);
  const [byokPolicy, setByokPolicy] = useState<
    "disabled" | "approved" | "public"
  >("approved");

  // Budget form fields
  const [dailyTokenLimit, setDailyTokenLimit] = useState("");
  const [monthlyTokenLimit, setMonthlyTokenLimit] = useState("");
  const [dailyCostMicros, setDailyCostMicros] = useState("");
  const [monthlyCostMicros, setMonthlyCostMicros] = useState("");

  const configQuery = useQuery({
    queryKey: consoleQueryKeys.aiConfig,
    queryFn: ({ signal }) =>
      request<{
        configuration: Configuration;
        consent?: CloudPolicy;
        cloud_endpoints: string[];
        local_endpoints: string[];
      }>("/api/v1/ai/configuration", { signal }),
  });

  const budgetQuery = useQuery({
    queryKey: consoleQueryKeys.aiBudget,
    queryFn: ({ signal }) =>
      request<AIBudgetStatus>("/api/v1/ai/budget", { signal }),
  });

  const usageQuery = useQuery({
    queryKey: consoleQueryKeys.aiUsage(),
    queryFn: ({ signal }) =>
      request<{ requests: Usage[] }>("/api/v1/ai/usage", { signal }),
  });

  const config: Configuration = draftConfig ??
    configQuery.data?.configuration ?? {
      mode: "local",
      provider: "ollama",
      endpoint: "",
      model: "",
      enabled: false,
      local_only: true,
    };

  const invalidateAll = () => {
    void queryClient.invalidateQueries({ queryKey: ["console", "ai"] });
  };

  const saveConfigMutation = useMutation({
    mutationFn: () =>
      request("/api/v1/ai/configuration", {
        method: "PUT",
        body: {
          mode: config.mode,
          provider: config.provider,
          endpoint: config.endpoint,
          model: config.model,
          enabled: config.enabled,
          local_only: config.local_only,
          api_key: key,
        },
      }),
    onSuccess: () => {
      setKey("");
      setDraftConfig(null);
      toast.success(t("page.ai.saved"));
      invalidateAll();
    },
    onError: () => toast.error(t("page.ai.save_failed")),
  });

  const healthMutation = useMutation({
    mutationFn: () =>
      request<{ status: string; models?: string[] }>("/api/v1/ai/health", {
        method: "POST",
        body: config.endpoint
          ? {
              provider: config.provider,
              endpoint: config.endpoint,
              model: config.model || "gpt-4o",
              api_key: key,
            }
          : {},
      }),
    onSuccess: (res) => {
      if (res.models && res.models.length > 0) {
        setModels(res.models);
        toast.success(t("page.ai.models_loaded", { count: res.models.length }));
        if (!config.model && res.models[0]) {
          setDraftConfig({ ...config, model: res.models[0] });
        }
      } else {
        toast.success(t("page.ai.reachable"));
      }
    },
    onError: () => toast.error(t("page.ai.health_failed")),
  });

  const saveBudgetMutation = useMutation({
    mutationFn: () =>
      request("/api/v1/ai/budget", {
        method: "PUT",
        body: {
          daily_token_limit: Number(dailyTokenLimit || 0),
          monthly_token_limit: Number(monthlyTokenLimit || 0),
          daily_cost_micros: Number(dailyCostMicros || 0),
          monthly_cost_micros: Number(monthlyCostMicros || 0),
        },
      }),
    onSuccess: () => {
      toast.success(t("page.ai.saved"));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const resolveUsageMutation = useMutation({
    mutationFn: (row: Usage) =>
      request(`/api/v1/ai/usage/${row.id}/resolve`, {
        method: "POST",
        body: {
          status: "settled",
          actual_tokens: row.actual_tokens ?? row.reserved_tokens,
          actual_cost_micros:
            row.actual_cost_micros ?? row.reserved_cost_micros,
        },
      }),
    onSuccess: () => {
      toast.success(t("page.settings.saved", { defaultValue: "已核销" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const endpoints =
    config.mode === "local"
      ? (configQuery.data?.local_endpoints ?? [])
      : (configQuery.data?.cloud_endpoints ?? []);

  const tabs: ConsoleTabItem<AITab>[] = [
    {
      id: "provider",
      label: t("page.ai.tab_provider", { defaultValue: "提供商与模型" }),
      icon: Cpu,
    },
    {
      id: "budget",
      label: t("page.ai.tab_budget", { defaultValue: "预算与限流" }),
      icon: Gauge,
    },
    {
      id: "usage",
      label: t("page.ai.usage", { defaultValue: "用量账本与核销" }),
      icon: ReceiptText,
      count: usageQuery.data?.requests?.length,
    },
  ];

  const usageColumns: ColumnDef<Usage, unknown>[] = [
    {
      id: "mailbox",
      header: t("page.ai.mailbox"),
      cell: ({ row }) => (
        <span className="font-mono text-xs">#{row.original.mailbox_id}</span>
      ),
    },
    {
      id: "status",
      header: t("page.ai.status"),
      cell: ({ row }) => (
        <Badge
          variant={
            row.original.status === "settled"
              ? "success"
              : row.original.status === "uncertain"
                ? "warning"
                : "secondary"
          }
        >
          {t(`page.ai.status_${row.original.status}`)}
        </Badge>
      ),
    },
    {
      id: "tokens",
      header: t("page.ai.tokens"),
      cell: ({ row }) => (
        <span className="tabular-nums text-sm">
          {row.original.actual_tokens_exact ??
            row.original.actual_tokens ??
            row.original.reserved_tokens_exact ??
            row.original.reserved_tokens}
        </span>
      ),
    },
    {
      id: "cost",
      header: t("page.ai.cost"),
      cell: ({ row }) => (
        <span className="tabular-nums text-sm">
          {row.original.cost_currency}{" "}
          {formatMicros(
            row.original.actual_cost_micros ??
              row.original.reserved_cost_micros,
          )}
        </span>
      ),
    },
    {
      id: "actions",
      header: () => <span className="sr-only">{t("common.actions")}</span>,
      cell: ({ row }) => {
        if (!canManageAI || row.original.status === "settled") return null;
        return (
          <div className="flex justify-end">
            <Button
              size="sm"
              variant="outline"
              disabled={resolveUsageMutation.isPending}
              onClick={() => resolveUsageMutation.mutate(row.original)}
            >
              <CheckCircle2 className="h-3.5 w-3.5 mr-1" />
              {t("page.ai.resolve", { defaultValue: "核销" })}
            </Button>
          </div>
        );
      },
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.ai.title")}
        description={t("page.ai.identity")}
      />

      <AIBudgetSummary budget={budgetQuery.data ?? null} />

      {budgetQuery.isError && (
        <InlineAlert
          variant="warning"
          message={t("ai.quota.load_failed")}
          action={
            <Button
              size="sm"
              variant="outline"
              onClick={() => void budgetQuery.refetch()}
            >
              {t("ai.quota.retry")}
            </Button>
          }
        />
      )}

      {configQuery.isError && (
        <InlineAlert variant="destructive" message={t("page.ai.load_failed")} />
      )}

      <ConsoleTabs
        tabs={tabs}
        value={activeTab}
        onChange={(next) => setSearchParams({ tab: next }, { replace: true })}
      />

      {activeTab === "provider" && (
        <div className="space-y-6">
          <CloudConsent
            policy={configQuery.data?.consent ?? null}
            reload={invalidateAll}
          />

          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("page.ai.tab_provider", { defaultValue: "模型端点配置" })}
              </CardTitle>
            </CardHeader>
            <CardContent className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.mode")}
                </label>
                <Select
                  value={config.mode}
                  disabled={!canManageAI}
                  onValueChange={(mode) => {
                    setDraftConfig({
                      ...config,
                      mode,
                      provider: mode === "local" ? "ollama" : "openai",
                      endpoint: "",
                      local_only: mode === "local",
                      enabled: false,
                    });
                    setKey("");
                  }}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="local">
                      {t("page.ai.mode_local")}
                    </SelectItem>
                    <SelectItem value="byo">{t("page.ai.mode_byo")}</SelectItem>
                    <SelectItem value="platform">
                      {t("page.ai.mode_platform")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.provider")}
                </label>
                <Select
                  value={config.provider}
                  disabled={!canManageAI || config.mode === "local"}
                  onValueChange={(provider) => {
                    setDraftConfig({ ...config, provider, enabled: false });
                    setKey("");
                  }}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {config.mode === "local" ? (
                      <SelectItem value="ollama">Ollama</SelectItem>
                    ) : (
                      <>
                        <SelectItem value="openai">
                          OpenAI-compatible
                        </SelectItem>
                        <SelectItem value="azure">Azure OpenAI v1</SelectItem>
                      </>
                    )}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5 sm:col-span-2">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.endpoint")}
                </label>
                <Select
                  value={config.endpoint || "__none__"}
                  disabled={!canManageAI}
                  onValueChange={(val) => {
                    setDraftConfig({
                      ...config,
                      endpoint: val === "__none__" ? "" : val,
                      enabled: false,
                    });
                    setKey("");
                  }}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="__none__">
                      {t("page.ai.choose_endpoint")}
                    </SelectItem>
                    {[...new Set(endpoints)].map((ep) => (
                      <SelectItem key={ep} value={ep}>
                        {ep}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.model")}
                </label>
                <Input
                  disabled={!canManageAI}
                  list="admin-ai-models-list"
                  value={config.model ?? ""}
                  maxLength={200}
                  placeholder={
                    models.length > 0
                      ? t("page.ai.select_model")
                      : "deepseek-chat / gpt-4o"
                  }
                  onChange={(e) =>
                    setDraftConfig({ ...config, model: e.target.value })
                  }
                />
                <datalist id="admin-ai-models-list">
                  {models.map((m) => (
                    <option key={m} value={m} />
                  ))}
                </datalist>
              </div>

              {config.mode !== "local" && (
                <div className="space-y-1.5">
                  <label
                    htmlFor="ai-api-key"
                    className="text-xs font-medium text-muted-foreground"
                  >
                    {t("page.ai.api_key")}
                  </label>
                  <Input
                    id="ai-api-key"
                    type="password"
                    autoComplete="new-password"
                    disabled={!canManageAI}
                    value={key}
                    maxLength={4096}
                    placeholder={
                      config.credential_configured
                        ? t("page.ai.key_preserved")
                        : ""
                    }
                    onChange={(e) => setKey(e.target.value)}
                  />
                </div>
              )}

              <div className="sm:col-span-2 flex items-center gap-2">
                <Checkbox
                  id="ai-enabled-checkbox"
                  disabled={!canManageAI}
                  checked={config.enabled}
                  onCheckedChange={(checked) =>
                    setDraftConfig({ ...config, enabled: checked === true })
                  }
                />
                <label
                  htmlFor="ai-enabled-checkbox"
                  className="text-sm cursor-pointer"
                >
                  {t("page.ai.enabled")}
                </label>
              </div>

              <div className="sm:col-span-2 space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.byok_policy")}
                </label>
                <p className="text-xs text-muted-foreground">
                  {t("page.ai.byok_policy_desc")}
                </p>
                <Select
                  value={byokPolicy}
                  disabled={!canManageAI}
                  onValueChange={(v) =>
                    setByokPolicy(v as "disabled" | "approved" | "public")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="approved">
                      {t("page.ai.byok_approved")}
                    </SelectItem>
                    <SelectItem value="public">
                      {t("page.ai.byok_public")}
                    </SelectItem>
                    <SelectItem value="disabled">
                      {t("page.ai.byok_disabled")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              {canManageAI && (
                <div className="flex flex-wrap gap-2 sm:col-span-2">
                  <Button
                    disabled={
                      saveConfigMutation.isPending ||
                      (config.mode !== "local" && config.local_only)
                    }
                    onClick={() => saveConfigMutation.mutate()}
                  >
                    {t("action.save")}
                  </Button>
                  <Button
                    variant="outline"
                    disabled={
                      healthMutation.isPending ||
                      (!config.enabled && !config.endpoint)
                    }
                    onClick={() => healthMutation.mutate()}
                  >
                    {t("page.ai.test_and_fetch_models")}
                  </Button>
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "budget" && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">
              {t("page.ai.tab_budget", { defaultValue: "预算与调用限流" })}
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            <p className="text-sm text-muted-foreground">
              {t("page.ai.budget_policy")}
            </p>
            <div className="grid gap-4 sm:grid-cols-2 max-w-2xl">
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.daily_token_limit", {
                    defaultValue: "每日 Token 上限",
                  })}
                </label>
                <Input
                  type="number"
                  min={0}
                  disabled={!canManageAI}
                  value={dailyTokenLimit}
                  onChange={(e) => setDailyTokenLimit(e.target.value)}
                  placeholder="0"
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.monthly_token_limit", {
                    defaultValue: "每月 Token 上限",
                  })}
                </label>
                <Input
                  type="number"
                  min={0}
                  disabled={!canManageAI}
                  value={monthlyTokenLimit}
                  onChange={(e) => setMonthlyTokenLimit(e.target.value)}
                  placeholder="0"
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.daily_cost_micros", {
                    defaultValue: "每日费用上限 (micros)",
                  })}
                </label>
                <Input
                  type="number"
                  min={0}
                  disabled={!canManageAI}
                  value={dailyCostMicros}
                  onChange={(e) => setDailyCostMicros(e.target.value)}
                  placeholder="0"
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.ai.monthly_cost_micros", {
                    defaultValue: "每月费用上限 (micros)",
                  })}
                </label>
                <Input
                  type="number"
                  min={0}
                  disabled={!canManageAI}
                  value={monthlyCostMicros}
                  onChange={(e) => setMonthlyCostMicros(e.target.value)}
                  placeholder="0"
                />
              </div>
            </div>
            {canManageAI && (
              <Button
                disabled={saveBudgetMutation.isPending}
                onClick={() => saveBudgetMutation.mutate()}
              >
                {t("action.save")}
              </Button>
            )}
          </CardContent>
        </Card>
      )}

      {activeTab === "usage" && (
        <div className="space-y-4">
          <p className="text-sm text-muted-foreground">
            {t("page.ai.uncertain")}
          </p>
          <DataTable
            columns={usageColumns}
            data={usageQuery.data?.requests ?? []}
            getRowId={(r) => String(r.id)}
            loading={usageQuery.isLoading}
            emptyIcon={<ReceiptText className="h-5 w-5" />}
            emptyTitle={t("page.ai.no_usage")}
          />
        </div>
      )}
    </div>
  );
}
