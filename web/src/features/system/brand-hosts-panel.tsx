import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { toast } from "@/components/ui/toast";
import { BrandHostLifecycle } from "@/features/platform/brand-host-lifecycle";

interface ManagedBrand {
  id: number;
  slug: string;
  name: string;
  status: string;
}

interface BrandHost {
  hostname: string;
  brand_id: number;
}

export function BrandHostsPanel() {
  const { t } = useTranslation();
  const { hasPermission } = useAuth();
  const errorMessage = useApiErrorMessage();

  const canManageSystem = hasPermission("system:manage");
  const [primaryBrand, setPrimaryBrand] = useState<ManagedBrand | null>(null);
  const [hostItems, setHostItems] = useState<BrandHost[]>([]);
  const [newHost, setNewHost] = useState("");
  const [unbindHostTarget, setUnbindHostTarget] = useState<string | null>(null);

  const loadBranding = useCallback(async () => {
    try {
      const [brandsRes, hostsRes] = await Promise.all([
        request<{ brands: ManagedBrand[] }>("/api/v1/system/brands"),
        request<{ hosts: BrandHost[] }>("/api/v1/system/brand-hosts"),
      ]);
      const list = brandsRes.brands ?? [];
      const primary = list.find((b) => b.slug === "default") ?? list[0] ?? null;
      setPrimaryBrand(primary);
      setHostItems(hostsRes.hosts ?? []);
    } catch {
      // Ignore if endpoint unavailable for limited scope
    }
  }, []);

  useEffect(() => {
    void loadBranding();
  }, [loadBranding]);

  const addHost = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await request("/api/v1/system/brand-hosts", {
        method: "POST",
        body: {
          brand_id: primaryBrand?.id ?? 1,
          hostname: newHost.trim(),
        },
      });
      setNewHost("");
      toast.success(t("page.settings.saved", { defaultValue: "已保存" }));
      await loadBranding();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("page.platform.brand_hosts")}
          </CardTitle>
          <CardDescription>
            {t("page.platform.brand_hosts_desc", {
              defaultValue: "配置绑定的专用邮件访问域名",
            })}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {canManageSystem && (
            <form onSubmit={addHost} className="flex flex-wrap gap-2">
              <Input
                aria-label={t("page.platform.hostname")}
                value={newHost}
                onChange={(e) => setNewHost(e.target.value)}
                placeholder="mail.example.com"
                required
                className="flex-1 min-w-[200px]"
              />
              <Button type="submit">{t("action.save")}</Button>
            </form>
          )}
          <div className="divide-y border rounded-lg overflow-hidden">
            {hostItems.length === 0 ? (
              <div className="p-4 text-sm text-muted-foreground">
                {t("system.no_hosts", { defaultValue: "暂无绑定主机名" })}
              </div>
            ) : (
              hostItems.map((host) => (
                <div
                  key={host.hostname}
                  className="flex flex-wrap items-center justify-between gap-2 p-3 hover:bg-muted/30 transition-colors"
                >
                  <span className="font-mono text-xs">{host.hostname}</span>
                  <div className="flex items-center gap-2">
                    <BrandHostLifecycle
                      hostname={host.hostname}
                      onChange={loadBranding}
                    />
                    {canManageSystem && (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => setUnbindHostTarget(host.hostname)}
                      >
                        {t("page.platform.unbind")}
                      </Button>
                    )}
                  </div>
                </div>
              ))
            )}
          </div>
        </CardContent>
      </Card>

      <ConfirmDialog
        open={unbindHostTarget !== null}
        onOpenChange={(open) => !open && setUnbindHostTarget(null)}
        title={t("page.platform.unbind_confirm_title", {
          defaultValue: "确认解绑品牌域名",
        })}
        description={
          unbindHostTarget
            ? t("page.platform.unbind_confirm", {
                defaultValue: `确定要解绑域名 ${unbindHostTarget} 吗？`,
                hostname: unbindHostTarget,
              })
            : ""
        }
        confirmLabel={t("page.platform.unbind")}
        destructive
        onConfirm={async () => {
          if (!unbindHostTarget) return;
          const host = unbindHostTarget;
          setUnbindHostTarget(null);
          try {
            await request(
              `/api/v1/system/brand-hosts/${encodeURIComponent(host)}`,
              { method: "DELETE" },
            );
            toast.success(t("page.settings.saved", { defaultValue: "已解绑" }));
            await loadBranding();
          } catch (err: unknown) {
            toast.error(errorMessage(err));
          }
        }}
      />
    </>
  );
}
