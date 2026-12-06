import { useTranslation } from "react-i18next";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import type { CaddySiteInput } from "./caddy-acme-api";
import { defaultSecurityConfig } from "./site-form-helpers";

interface Props {
  draft: CaddySiteInput;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
}

export function SiteTabOverview({ draft, onChange }: Props) {
  const { t } = useTranslation();
  const sec = defaultSecurityConfig(draft.security_config);
  const errorPages = sec.error_pages ?? {};

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("site_workbench.overview_basic_title", {
              defaultValue: "域名、别名与站点标识",
            })}
          </CardTitle>
          <CardDescription>
            {t("site_workbench.overview_basic_desc", {
              defaultValue:
                "管理站点主域名、附加别名、分组备注与停用时的维护页面行为。",
            })}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("caddy_sites.domain", { defaultValue: "主域名" })}
              </label>
              <Input
                value={draft.domain}
                onChange={(e) =>
                  onChange((p) => ({ ...p, domain: e.target.value }))
                }
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("caddy_sites.aliases", {
                  defaultValue: "别名域名（逗号分隔）",
                })}
              </label>
              <Input
                value={(draft.aliases ?? []).join(", ")}
                onChange={(e) =>
                  onChange((p) => ({
                    ...p,
                    aliases: e.target.value
                      .split(",")
                      .map((s) => s.trim())
                      .filter(Boolean),
                  }))
                }
                placeholder="www.example.com"
              />
            </div>
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("site_workbench.site_group", { defaultValue: "站点分组" })}
              </label>
              <Input
                value={draft.site_group ?? ""}
                onChange={(e) =>
                  onChange((p) => ({ ...p, site_group: e.target.value }))
                }
                placeholder={t("site_workbench.site_group_ph", {
                  defaultValue: "例如：官网 / 文档 / 内部工具",
                })}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("site_workbench.remark", { defaultValue: "备注" })}
              </label>
              <Input
                value={draft.remark ?? ""}
                onChange={(e) =>
                  onChange((p) => ({ ...p, remark: e.target.value }))
                }
                placeholder={t("site_workbench.remark_ph", {
                  defaultValue: "站点用途或负责人说明",
                })}
              />
            </div>
          </div>

          <div className="flex flex-wrap gap-6 pt-1 text-sm">
            <label className="flex items-center gap-2">
              <Checkbox
                checked={draft.redirect_aliases}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, redirect_aliases: Boolean(v) }))
                }
              />
              {t("caddy_sites.redirect_aliases", {
                defaultValue: "别名 301 重定向到主域名",
              })}
            </label>
            <label className="flex items-center gap-2">
              <Switch
                checked={draft.compression_enabled ?? true}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, compression_enabled: v }))
                }
              />
              {t("site_workbench.compression", {
                defaultValue: "启用 Zstd / Gzip 响应压缩",
              })}
            </label>
            <label className="flex items-center gap-2">
              <Switch
                checked={draft.access_log_enabled ?? true}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, access_log_enabled: v }))
                }
              />
              {t("site_workbench.access_log", {
                defaultValue: "记录站点独立访问日志",
              })}
            </label>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("site_workbench.static_options_title", {
              defaultValue: "静态服务与错误页",
            })}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("site_workbench.index_files", {
                defaultValue: "默认文档顺序（逗号分隔）",
              })}
            </label>
            <Input
              value={(draft.static_index_files ?? ["index.html"]).join(", ")}
              onChange={(e) =>
                onChange((p) => ({
                  ...p,
                  static_index_files: e.target.value
                    .split(",")
                    .map((s) => s.trim())
                    .filter(Boolean),
                }))
              }
              placeholder="index.html, index.htm"
            />
          </div>

          <div className="flex flex-wrap gap-6 text-sm">
            <label className="flex items-center gap-2">
              <Checkbox
                checked={draft.static_spa_fallback}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, static_spa_fallback: Boolean(v) }))
                }
              />
              {t("caddy_sites.spa_fallback", {
                defaultValue: "SPA 单页路由回退 (/index.html)",
              })}
            </label>
            <label className="flex items-center gap-2">
              <Checkbox
                checked={draft.static_browse}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, static_browse: Boolean(v) }))
                }
              />
              {t("caddy_sites.static_browse", {
                defaultValue: "允许目录浏览 (browse)",
              })}
            </label>
          </div>

          <div className="grid gap-4 md:grid-cols-3 pt-2">
            {(["404", "502", "503"] as const).map((code) => (
              <div key={code} className="space-y-1.5">
                <label className="text-sm font-medium">
                  {t("site_workbench.error_page_code", {
                    defaultValue: `自定义 ${code} 页面路径`,
                    code,
                  })}
                </label>
                <Input
                  value={errorPages[code] ?? ""}
                  onChange={(e) =>
                    onChange((p) => {
                      const nextSec = defaultSecurityConfig(p.security_config);
                      return {
                        ...p,
                        security_config: {
                          ...nextSec,
                          error_pages: {
                            ...(nextSec.error_pages ?? {}),
                            [code]: e.target.value,
                          },
                        },
                      };
                    })
                  }
                  placeholder={`/${code}.html`}
                />
              </div>
            ))}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("site_workbench.lifecycle_title", {
              defaultValue: "停用站点行为与维护页",
            })}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="max-w-xs space-y-1.5">
            <label className="text-sm font-medium">
              {t("site_workbench.disabled_behavior", {
                defaultValue: "停用开关关闭时",
              })}
            </label>
            <Select
              value={draft.disabled_behavior ?? "maintenance"}
              onValueChange={(v) =>
                onChange((p) => ({
                  ...p,
                  disabled_behavior: v as "maintenance" | "offline",
                }))
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="maintenance">
                  {t("site_workbench.behavior_maintenance", {
                    defaultValue: "返回 503 维护公告页（保留证书）",
                  })}
                </SelectItem>
                <SelectItem value="offline">
                  {t("site_workbench.behavior_offline", {
                    defaultValue: "彻底移除 Caddy 站点配置",
                  })}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          {(draft.disabled_behavior ?? "maintenance") === "maintenance" && (
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("site_workbench.maintenance_html", {
                  defaultValue: "自定义 503 维护页 HTML（留空使用内置模板）",
                })}
              </label>
              <textarea
                className="min-h-24 w-full rounded-md border bg-background px-3 py-2 font-mono text-xs"
                value={draft.maintenance_html ?? ""}
                onChange={(e) =>
                  onChange((p) => ({ ...p, maintenance_html: e.target.value }))
                }
                placeholder="<h1>503 Service Maintenance</h1>"
              />
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
