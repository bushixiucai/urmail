import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ExternalLink, RefreshCw, Shield } from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type { SsoProvider } from "./types";

export function SsoSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [providers, setProviders] = useState<SsoProvider[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const loadProviders = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await request<
        { providers?: SsoProvider[]; items?: SsoProvider[] } | SsoProvider[]
      >("/api/open/v1/sso/providers", { cache: "no-store" });
      const list = Array.isArray(res)
        ? res
        : (res.providers ?? res.items ?? []);
      setProviders(list);
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  return (
    <Card>
      <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
        <div>
          <CardTitle className="flex items-center gap-2 text-base">
            <Shield className="h-4 w-4 text-primary" />
            {t("page.open_platform.sso.title")}
          </CardTitle>
          <CardDescription>
            {t("page.open_platform.sso.desc")}
          </CardDescription>
        </div>
        <Button
          variant="outline"
          size="sm"
          className="h-8 gap-1.5 text-xs"
          onClick={() => void loadProviders()}
          disabled={loading}
        >
          <RefreshCw
            className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
          />
          {t("action.refresh")}
        </Button>
      </CardHeader>
      <CardContent>
        {loading ? (
          <div className="space-y-2">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : error ? (
          <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
            {error}
          </div>
        ) : providers.length === 0 ? (
          <EmptyState
            icon={<Shield className="h-6 w-6" />}
            title={t("page.open_platform.sso.empty_title")}
            description={t("page.open_platform.sso.empty_desc")}
          />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>ID</TableHead>
                <TableHead>{t("page.open_platform.common.name")}</TableHead>
                <TableHead>{t("page.open_platform.sso.protocol")}</TableHead>
                <TableHead>{t("page.open_platform.common.status")}</TableHead>
                <TableHead>
                  {t("page.open_platform.common.created_at")}
                </TableHead>
                <TableHead className="text-right">
                  {t("page.open_platform.common.actions")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {providers.map((provider) => (
                <TableRow key={provider.id}>
                  <TableCell className="font-mono text-xs">
                    #{provider.id}
                  </TableCell>
                  <TableCell className="font-medium">{provider.name}</TableCell>
                  <TableCell>
                    <Badge variant="outline" className="uppercase font-mono">
                      {provider.protocol}
                    </Badge>
                  </TableCell>
                  <TableCell>
                    <Badge
                      variant={provider.enabled ? "success" : "secondary"}
                    >
                      {provider.enabled
                        ? t("status.active")
                        : t("status.disabled")}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {formatH23DateTime(provider.created_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    {provider.protocol === "saml" ? (
                      <Button
                        asChild
                        variant="ghost"
                        size="sm"
                        className="h-8 text-xs gap-1"
                      >
                        <a
                          href={`/api/open/v1/sso/saml/metadata?provider_id=${provider.id}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          <ExternalLink className="h-3.5 w-3.5" />
                          {t("page.open_platform.sso.saml_metadata")}
                        </a>
                      </Button>
                    ) : (
                      <span className="text-xs text-muted-foreground">-</span>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  );
}
