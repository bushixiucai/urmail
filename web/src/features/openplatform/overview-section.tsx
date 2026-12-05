import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Check,
  Copy,
  Download,
  ExternalLink,
  FileCode2,
  RefreshCw,
} from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { OpenApiExplorer } from "./open-api-explorer";
import type { OpenApiMeta } from "./types";

const GO_SDK_SNIPPET = `package main

import (
\t"context"
\t"fmt"
\t"log"

\turmail "github.com/bushixiucai/urmail/sdk/go"
)

func main() {
\tclient, err := urmail.NewClient(
\t\t"https://mail.example.com/api/open/v1",
\t\t"urk_your_api_key_here",
\t)
\tif err != nil {
\t\tlog.Fatal(err)
\t}

\tmeta, err := client.GetMeta(context.Background())
\tif err != nil {
\t\tlog.Fatal(err)
\t}
\tfmt.Printf("service=%s status=%s\\n", meta.Service, meta.Status)
}`;

const TS_SDK_SNIPPET = `import { UrMailClient } from "@urmail/sdk";

const client = new UrMailClient({
  baseUrl: "https://mail.example.com/api/open/v1",
  bearerToken: "urk_your_api_key_here",
});

const tenants = await client.listTenants({ limit: 20 });
console.log(tenants.items);`;

export function OverviewSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const [meta, setMeta] = useState<OpenApiMeta | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [sdkLang, setSdkLang] = useState<"go" | "ts">("go");
  const [copied, setCopied] = useState(false);

  const checkHealth = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await request<OpenApiMeta>("/api/open/v1/meta", {
        cache: "no-store",
      });
      setMeta(res);
    } catch (err: unknown) {
      setMeta(null);
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    void checkHealth();
  }, [checkHealth]);

  const activeSnippet = sdkLang === "go" ? GO_SDK_SNIPPET : TS_SDK_SNIPPET;

  const handleCopySnippet = async () => {
    try {
      await navigator.clipboard.writeText(activeSnippet);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      // Ignore clipboard failure in restricted contexts
    }
  };

  return (
    <div className="space-y-6">
      <div className="grid gap-6 md:grid-cols-2">
        <Card>
          <CardHeader className="flex flex-row items-start justify-between gap-4 space-y-0">
            <div className="space-y-1">
              <CardTitle className="flex items-center gap-2 text-base">
                <Activity className="h-4 w-4 text-primary" />
                {t("page.open_platform.overview.health_title")}
              </CardTitle>
              <CardDescription>
                {t("page.open_platform.overview.health_desc")}
              </CardDescription>
            </div>
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs shrink-0"
              onClick={() => void checkHealth()}
              disabled={loading}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              />
              {t("page.open_platform.overview.check_now")}
            </Button>
          </CardHeader>
          <CardContent className="space-y-4">
            {loading ? (
              <div className="space-y-2">
                <Skeleton className="h-5 w-32" />
                <Skeleton className="h-4 w-48" />
                <Skeleton className="h-4 w-40" />
              </div>
            ) : error ? (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive space-y-1">
                <div className="font-medium">
                  {t("page.open_platform.overview.status_unhealthy")}
                </div>
                <p className="text-xs opacity-90">{error}</p>
              </div>
            ) : (
              <div className="space-y-3">
                <div className="flex items-center gap-2">
                  <Badge
                    variant={
                      meta?.status === "ok" ? "success" : "secondary"
                    }
                  >
                    {meta?.status ?? "unknown"}
                  </Badge>
                  <span className="text-sm font-medium">
                    {t("page.open_platform.overview.endpoint_label")}:{" "}
                    <code className="font-mono text-xs bg-muted px-1.5 py-0.5 rounded">
                      /api/open/v1/meta
                    </code>
                  </span>
                </div>
                <dl className="grid grid-cols-2 gap-2 rounded-md border bg-muted/30 p-3 text-xs">
                  <div>
                    <dt className="text-muted-foreground">
                      {t("page.open_platform.overview.service")}
                    </dt>
                    <dd className="font-mono font-medium mt-0.5">
                      {meta?.service ?? "-"}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-muted-foreground">
                      {t("page.open_platform.overview.api_version")}
                    </dt>
                    <dd className="font-mono font-medium mt-0.5">
                      {meta?.api ?? meta?.version ?? "open/v1"}
                    </dd>
                  </div>
                  {meta?.auth_type && (
                    <div>
                      <dt className="text-muted-foreground">
                        {t("page.open_platform.overview.auth_type")}
                      </dt>
                      <dd className="font-mono font-medium mt-0.5">
                        {meta.auth_type}
                      </dd>
                    </div>
                  )}
                  {meta?.tenant_id !== undefined && (
                    <div>
                      <dt className="text-muted-foreground">
                        {t("page.open_platform.overview.tenant_id")}
                      </dt>
                      <dd className="font-mono font-medium mt-0.5">
                        {meta.tenant_id}
                      </dd>
                    </div>
                  )}
                </dl>
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <FileCode2 className="h-4 w-4 text-primary" />
              {t("page.open_platform.overview.spec_title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.overview.spec_desc")}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="rounded-md border bg-muted/30 p-3 text-xs space-y-1.5">
              <div className="text-muted-foreground">
                {t("page.open_platform.overview.spec_path_label")}
              </div>
              <code className="block font-mono text-foreground">
                /api/open/v1/openapi.yaml
              </code>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button asChild size="sm" variant="default" className="gap-1.5">
                <a
                  href="/api/open/v1/openapi.yaml"
                  download="openapi.yaml"
                >
                  <Download className="h-3.5 w-3.5" />
                  {t("page.open_platform.overview.download_spec")}
                </a>
              </Button>
              <Button asChild size="sm" variant="outline" className="gap-1.5">
                <a
                  href="/api/open/v1/openapi.yaml"
                  target="_blank"
                  rel="noreferrer"
                >
                  <ExternalLink className="h-3.5 w-3.5" />
                  {t("page.open_platform.overview.view_spec")}
                </a>
              </Button>
            </div>
          </CardContent>
        </Card>
      </div>

      <OpenApiExplorer />

      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="text-base">
              {t("page.open_platform.overview.sdk_title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.overview.sdk_desc")}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <div className="inline-flex rounded-md border bg-muted/40 p-0.5">
              <button
                type="button"
                onClick={() => setSdkLang("go")}
                className={`px-2.5 py-1 text-xs font-medium rounded-xs transition-colors cursor-pointer ${
                  sdkLang === "go"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                Go
              </button>
              <button
                type="button"
                onClick={() => setSdkLang("ts")}
                className={`px-2.5 py-1 text-xs font-medium rounded-xs transition-colors cursor-pointer ${
                  sdkLang === "ts"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                TypeScript
              </button>
            </div>
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void handleCopySnippet()}
            >
              {copied ? (
                <>
                  <Check className="h-3.5 w-3.5 text-emerald-600" />
                  {t("page.open_platform.common.copied")}
                </>
              ) : (
                <>
                  <Copy className="h-3.5 w-3.5" />
                  {t("action.copy")}
                </>
              )}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <pre className="overflow-x-auto rounded-lg border bg-muted/40 p-4 text-xs font-mono leading-relaxed text-foreground">
            <code>{activeSnippet}</code>
          </pre>
        </CardContent>
      </Card>
    </div>
  );
}
