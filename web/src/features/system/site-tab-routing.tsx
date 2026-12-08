import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus, Radio, Trash2, Wand2 } from "lucide-react";
import { Button } from "@/components/ui/button";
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
import { Badge } from "@/components/ui/badge";
import {
  getListeningPorts,
  type CaddySiteInput,
  type CaddySiteRoute,
  type ListeningPort,
  type SiteRedirectRule,
} from "./caddy-acme-api";
import { defaultProxyConfig } from "./site-form-helpers";

interface Props {
  draft: CaddySiteInput;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
}

export function SiteTabRouting({ draft, onChange }: Props) {
  const { t } = useTranslation();
  const proxy = defaultProxyConfig(draft.proxy_config);
  const [ports, setPorts] = useState<ListeningPort[] | null>(null);
  const [loadingPorts, setLoadingPorts] = useState(false);

  const upstreams =
    proxy.upstreams && proxy.upstreams.length > 0
      ? proxy.upstreams
      : draft.upstream_url
        ? [draft.upstream_url]
        : [""];

  const updateUpstreams = (list: string[]) => {
    onChange((p) => ({
      ...p,
      upstream_url: list[0] ?? "",
      proxy_config: {
        ...defaultProxyConfig(p.proxy_config),
        upstreams: list,
      },
    }));
  };

  const handleDiscoverPorts = async () => {
    setLoadingPorts(true);
    try {
      const res = await getListeningPorts();
      setPorts(res.ports ?? []);
    } finally {
      setLoadingPorts(false);
    }
  };

  const headersUp = Object.entries(draft.extra_headers_up ?? {});
  const headersDown = Object.entries(draft.extra_headers_down ?? {});
  const redirects = draft.redirect_rules ?? [];

  const applyRewritePreset = (preset: "spa" | "wordpress" | "clean_html") => {
    if (preset === "spa") {
      onChange((p) => ({ ...p, static_spa_fallback: true }));
    } else if (preset === "wordpress") {
      onChange((p) => ({
        ...p,
        custom_directives: [
          p.custom_directives.trim(),
          "try_files {path} {path}/ /index.php?{query}",
        ]
          .filter(Boolean)
          .join("\n"),
      }));
    } else if (preset === "clean_html") {
      onChange((p) => ({
        ...p,
        custom_directives: [
          p.custom_directives.trim(),
          "try_files {path} {path}.html {path}/index.html =404",
        ]
          .filter(Boolean)
          .join("\n"),
      }));
    }
  };

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("site_workbench.routing_primary_title", {
              defaultValue: "主服务模式与反向代理上游",
            })}
          </CardTitle>
          <CardDescription>
            {t("site_workbench.routing_primary_desc", {
              defaultValue:
                "支持静态文件服务、单/多上游负载均衡、健康检查、超时与本机安全端口发现。",
            })}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="max-w-xs space-y-1.5">
            <label className="text-sm font-medium">
              {t("caddy_sites.mode", { defaultValue: "主服务模式" })}
            </label>
            <Select
              value={draft.mode}
              onValueChange={(v) =>
                onChange((p) => ({
                  ...p,
                  mode: v as "static" | "reverse_proxy",
                }))
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="static">
                  {t("caddy_sites.mode_static", { defaultValue: "静态网站" })}
                </SelectItem>
                <SelectItem value="reverse_proxy">
                  {t("caddy_sites.mode_proxy", { defaultValue: "反向代理" })}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          {draft.mode === "reverse_proxy" && (
            <div className="space-y-4 rounded-md border p-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-medium">
                  {t("site_workbench.upstreams_title", {
                    defaultValue: "上游节点列表（多节点自动启用负载均衡）",
                  })}
                </span>
                <div className="flex gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={loadingPorts}
                    onClick={() => void handleDiscoverPorts()}
                  >
                    <Radio className="mr-1.5 h-3.5 w-3.5" />
                    {t("site_workbench.discover_ports", {
                      defaultValue: "扫描本机安全监听端口",
                    })}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => updateUpstreams([...upstreams, ""])}
                  >
                    <Plus className="mr-1 h-3.5 w-3.5" />
                    {t("site_workbench.add_upstream", {
                      defaultValue: "添加上游",
                    })}
                  </Button>
                </div>
              </div>

              {ports && (
                <div className="rounded-md bg-muted/40 p-3 space-y-2">
                  <div className="text-xs font-medium text-muted-foreground">
                    {ports.length === 0
                      ? t("site_workbench.no_safe_ports", {
                          defaultValue:
                            "未检测到可代理的本机监听端口（已自动排除 urMail 内部端口）。",
                        })
                      : t("site_workbench.select_port_hint", {
                          defaultValue: "点击端口自动填入首个上游地址：",
                        })}
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {ports.map((pt) => (
                      <Badge
                        key={`${pt.protocol}-${pt.port}`}
                        variant="outline"
                        className="cursor-pointer hover:bg-muted"
                        onClick={() => {
                          const next = [...upstreams];
                          next[0] = pt.suggested_url;
                          updateUpstreams(next);
                        }}
                      >
                        {pt.suggested_url}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}

              <div className="space-y-2">
                {upstreams.map((u, idx) => (
                  <div key={idx} className="flex items-center gap-2">
                    <Input
                      value={u}
                      onChange={(e) => {
                        const next = [...upstreams];
                        next[idx] = e.target.value;
                        updateUpstreams(next);
                      }}
                      placeholder="http://127.0.0.1:9000"
                    />
                    {upstreams.length > 1 && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() =>
                          updateUpstreams(upstreams.filter((_, i) => i !== idx))
                        }
                      >
                        <Trash2 className="h-4 w-4 text-destructive" />
                      </Button>
                    )}
                  </div>
                ))}
              </div>

              <div className="grid gap-3 md:grid-cols-4">
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.lb_policy", {
                      defaultValue: "负载均衡策略",
                    })}
                  </label>
                  <Select
                    value={proxy.lb_policy || "round_robin"}
                    onValueChange={(v) =>
                      onChange((p) => ({
                        ...p,
                        proxy_config: {
                          ...defaultProxyConfig(p.proxy_config),
                          lb_policy: v as typeof proxy.lb_policy,
                        },
                      }))
                    }
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="round_robin">round_robin</SelectItem>
                      <SelectItem value="least_conn">least_conn</SelectItem>
                      <SelectItem value="ip_hash">ip_hash</SelectItem>
                      <SelectItem value="first">first</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.health_uri", {
                      defaultValue: "健康检查路径",
                    })}
                  </label>
                  <Input
                    value={proxy.health_uri ?? ""}
                    onChange={(e) =>
                      onChange((p) => ({
                        ...p,
                        proxy_config: {
                          ...defaultProxyConfig(p.proxy_config),
                          health_uri: e.target.value,
                        },
                      }))
                    }
                    placeholder="/healthz"
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.dial_timeout", {
                      defaultValue: "连接超时",
                    })}
                  </label>
                  <Input
                    value={proxy.dial_timeout ?? ""}
                    onChange={(e) =>
                      onChange((p) => ({
                        ...p,
                        proxy_config: {
                          ...defaultProxyConfig(p.proxy_config),
                          dial_timeout: e.target.value,
                        },
                      }))
                    }
                    placeholder="5s"
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.max_body", {
                      defaultValue: "请求体上限",
                    })}
                  </label>
                  <Input
                    value={proxy.max_body_size ?? ""}
                    onChange={(e) =>
                      onChange((p) => ({
                        ...p,
                        proxy_config: {
                          ...defaultProxyConfig(p.proxy_config),
                          max_body_size: e.target.value,
                        },
                      }))
                    }
                    placeholder="50MB"
                  />
                </div>
              </div>

              <div className="flex flex-wrap gap-6 text-sm">
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={draft.preserve_host}
                    onCheckedChange={(v) =>
                      onChange((p) => ({ ...p, preserve_host: Boolean(v) }))
                    }
                  />
                  {t("caddy_sites.preserve_host", {
                    defaultValue: "重写 Host 头为上游地址",
                  })}
                </label>
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={draft.insecure_skip_verify}
                    onCheckedChange={(v) =>
                      onChange((p) => ({
                        ...p,
                        insecure_skip_verify: Boolean(v),
                      }))
                    }
                  />
                  {t("caddy_sites.skip_tls_verify", {
                    defaultValue: "跳过上游自签证书校验",
                  })}
                </label>
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={proxy.websocket}
                    onCheckedChange={(v) =>
                      onChange((p) => ({
                        ...p,
                        proxy_config: {
                          ...defaultProxyConfig(p.proxy_config),
                          websocket: Boolean(v),
                        },
                      }))
                    }
                  />
                  {t("site_workbench.websocket", {
                    defaultValue: "透传 WebSocket",
                  })}
                </label>
              </div>
            </div>
          )}

          {draft.mode === "static" && (
            <div className="flex flex-wrap items-center gap-2 rounded-md border p-3">
              <Wand2 className="h-4 w-4 text-muted-foreground" />
              <span className="text-xs font-medium text-muted-foreground">
                {t("site_workbench.rewrite_presets", {
                  defaultValue: "伪静态一键模板：",
                })}
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => applyRewritePreset("spa")}
              >
                React / Vue SPA
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => applyRewritePreset("clean_html")}
              >
                Clean URL (.html)
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => applyRewritePreset("wordpress")}
              >
                WordPress / PHP
              </Button>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <div>
            <CardTitle className="text-base">
              {t("caddy_sites.extra_routes", {
                defaultValue: "混合子路径路由规则",
              })}
            </CardTitle>
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() =>
              onChange((p) => ({
                ...p,
                routes: [
                  ...(p.routes ?? []),
                  {
                    path_pattern: "/api/*",
                    strip_prefix: true,
                    route_type: "reverse_proxy",
                    target: "http://127.0.0.1:9000",
                    preserve_host: false,
                    insecure_skip_verify: false,
                    redirect_code: 302,
                  },
                ],
              }))
            }
          >
            <Plus className="mr-1 h-3.5 w-3.5" />
            {t("caddy_sites.add_route", { defaultValue: "添加规则" })}
          </Button>
        </CardHeader>
        <CardContent className="space-y-3">
          {(draft.routes ?? []).length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {t("site_workbench.no_routes", {
                defaultValue: "暂无子路径覆盖规则。",
              })}
            </p>
          ) : (
            (draft.routes ?? []).map((rt, idx) => (
              <div
                key={idx}
                className="grid gap-2 rounded-md border p-3 md:grid-cols-12 items-center"
              >
                <Input
                  className="md:col-span-3"
                  value={rt.path_pattern}
                  onChange={(e) =>
                    onChange((p) => ({
                      ...p,
                      routes: p.routes.map((x, i) =>
                        i === idx ? { ...x, path_pattern: e.target.value } : x,
                      ),
                    }))
                  }
                  placeholder="/api/*"
                />
                <Select
                  value={rt.route_type}
                  onValueChange={(v) =>
                    onChange((p) => ({
                      ...p,
                      routes: p.routes.map((x, i) =>
                        i === idx
                          ? {
                              ...x,
                              route_type: v as CaddySiteRoute["route_type"],
                            }
                          : x,
                      ),
                    }))
                  }
                >
                  <SelectTrigger className="md:col-span-2">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="reverse_proxy">reverse_proxy</SelectItem>
                    <SelectItem value="static">static</SelectItem>
                    <SelectItem value="redirect">redirect</SelectItem>
                  </SelectContent>
                </Select>
                <Input
                  className="md:col-span-4"
                  value={rt.target}
                  onChange={(e) =>
                    onChange((p) => ({
                      ...p,
                      routes: p.routes.map((x, i) =>
                        i === idx ? { ...x, target: e.target.value } : x,
                      ),
                    }))
                  }
                  placeholder="http://127.0.0.1:9000"
                />
                <label className="flex items-center gap-1 text-xs md:col-span-2">
                  <Checkbox
                    checked={rt.strip_prefix}
                    onCheckedChange={(v) =>
                      onChange((p) => ({
                        ...p,
                        routes: p.routes.map((x, i) =>
                          i === idx ? { ...x, strip_prefix: Boolean(v) } : x,
                        ),
                      }))
                    }
                  />
                  {t("site_workbench.strip_prefix", { defaultValue: "去前缀" })}
                </label>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="md:col-span-1"
                  onClick={() =>
                    onChange((p) => ({
                      ...p,
                      routes: p.routes.filter((_, i) => i !== idx),
                    }))
                  }
                >
                  <Trash2 className="h-4 w-4 text-destructive" />
                </Button>
              </div>
            ))
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <CardTitle className="text-base">
            {t("site_workbench.redirects_title", {
              defaultValue: "可视化 301 / 302 重定向规则",
            })}
          </CardTitle>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() =>
              onChange((p) => ({
                ...p,
                redirect_rules: [
                  ...(p.redirect_rules ?? []),
                  {
                    source_host: "",
                    source_path: "/old/*",
                    target_url: "/new/",
                    code: 301,
                    keep_path: false,
                    enabled: true,
                  } satisfies SiteRedirectRule,
                ],
              }))
            }
          >
            <Plus className="mr-1 h-3.5 w-3.5" />
            {t("site_workbench.add_redirect", { defaultValue: "添加重定向" })}
          </Button>
        </CardHeader>
        <CardContent className="space-y-3">
          {redirects.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {t("site_workbench.no_redirects", {
                defaultValue: "暂无可视化重定向规则。",
              })}
            </p>
          ) : (
            redirects.map((rr, idx) => (
              <div
                key={idx}
                className="grid gap-2 rounded-md border p-3 md:grid-cols-12 items-center"
              >
                <Input
                  className="md:col-span-3"
                  value={rr.source_path}
                  onChange={(e) =>
                    onChange((p) => ({
                      ...p,
                      redirect_rules: (p.redirect_rules ?? []).map((x, i) =>
                        i === idx ? { ...x, source_path: e.target.value } : x,
                      ),
                    }))
                  }
                  placeholder="/old/*"
                />
                <Input
                  className="md:col-span-4"
                  value={rr.target_url}
                  onChange={(e) =>
                    onChange((p) => ({
                      ...p,
                      redirect_rules: (p.redirect_rules ?? []).map((x, i) =>
                        i === idx ? { ...x, target_url: e.target.value } : x,
                      ),
                    }))
                  }
                  placeholder="https://example.com/new"
                />
                <Select
                  value={String(rr.code)}
                  onValueChange={(v) =>
                    onChange((p) => ({
                      ...p,
                      redirect_rules: (p.redirect_rules ?? []).map((x, i) =>
                        i === idx
                          ? {
                              ...x,
                              code: Number(v) as SiteRedirectRule["code"],
                            }
                          : x,
                      ),
                    }))
                  }
                >
                  <SelectTrigger className="md:col-span-2">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="301">
                      {t("site_workbench.redirect_301")}
                    </SelectItem>
                    <SelectItem value="302">
                      {t("site_workbench.redirect_302")}
                    </SelectItem>
                    <SelectItem value="307">307</SelectItem>
                    <SelectItem value="308">308</SelectItem>
                  </SelectContent>
                </Select>
                <label className="flex items-center gap-1 text-xs md:col-span-2">
                  <Checkbox
                    checked={rr.keep_path}
                    onCheckedChange={(v) =>
                      onChange((p) => ({
                        ...p,
                        redirect_rules: (p.redirect_rules ?? []).map((x, i) =>
                          i === idx ? { ...x, keep_path: Boolean(v) } : x,
                        ),
                      }))
                    }
                  />
                  {t("site_workbench.keep_path", { defaultValue: "保留 URI" })}
                </label>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="md:col-span-1"
                  onClick={() =>
                    onChange((p) => ({
                      ...p,
                      redirect_rules: (p.redirect_rules ?? []).filter(
                        (_, i) => i !== idx,
                      ),
                    }))
                  }
                >
                  <Trash2 className="h-4 w-4 text-destructive" />
                </Button>
              </div>
            ))
          )}
        </CardContent>
      </Card>

      {draft.mode === "reverse_proxy" && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">
              {t("site_workbench.headers_title", {
                defaultValue: "自定义反代请求头 / 响应头",
              })}
            </CardTitle>
          </CardHeader>
          <CardContent className="grid gap-6 md:grid-cols-2">
            {(
              [
                ["extra_headers_up", t("site_workbench.headers_up"), headersUp],
                [
                  "extra_headers_down",
                  t("site_workbench.headers_down"),
                  headersDown,
                ],
              ] as const
            ).map(([field, label, pairs]) => (
              <div key={field} className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-sm font-medium">{label}</span>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      onChange((p) => ({
                        ...p,
                        [field]: { ...(p[field] ?? {}), "X-Custom": "value" },
                      }))
                    }
                  >
                    <Plus className="mr-1 h-3.5 w-3.5" />
                    {t("common.add", { defaultValue: "添加" })}
                  </Button>
                </div>
                {pairs.map(([k, v], i) => (
                  <div key={i} className="flex items-center gap-2">
                    <Input
                      value={k}
                      onChange={(e) => {
                        const next = Object.fromEntries(
                          pairs.map(([pk, pv], pi) =>
                            pi === i ? [e.target.value, pv] : [pk, pv],
                          ),
                        );
                        onChange((p) => ({ ...p, [field]: next }));
                      }}
                      placeholder="Header-Name"
                    />
                    <Input
                      value={v}
                      onChange={(e) => {
                        const next = Object.fromEntries(
                          pairs.map(([pk, pv], pi) =>
                            pi === i ? [pk, e.target.value] : [pk, pv],
                          ),
                        );
                        onChange((p) => ({ ...p, [field]: next }));
                      }}
                      placeholder="Value"
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        const next = Object.fromEntries(
                          pairs.filter((_, pi) => pi !== i),
                        );
                        onChange((p) => ({ ...p, [field]: next }));
                      }}
                    >
                      <Trash2 className="h-4 w-4 text-destructive" />
                    </Button>
                  </div>
                ))}
              </div>
            ))}
          </CardContent>
        </Card>
      )}
    </div>
  );
}
