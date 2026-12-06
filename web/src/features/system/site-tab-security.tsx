import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus, Shield, Trash2 } from "lucide-react";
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
import { Switch } from "@/components/ui/switch";
import type { CaddySiteInput, SiteSecurityConfig } from "./caddy-acme-api";
import { defaultSecurityConfig } from "./site-form-helpers";

interface Props {
  draft: CaddySiteInput;
  domain: string;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
}

export function SiteTabSecurity({ draft, domain, onChange }: Props) {
  const { t } = useTranslation();
  const sec = defaultSecurityConfig(draft.security_config);

  const [newUser, setNewUser] = useState("");
  const [newPass, setNewPass] = useState("");

  const patchSec = (
    updater: (prev: SiteSecurityConfig) => SiteSecurityConfig,
  ) => {
    onChange((p) => ({
      ...p,
      security_config: updater(defaultSecurityConfig(p.security_config)),
    }));
  };

  const addBasicUser = () => {
    const u = newUser.trim();
    if (!u || !newPass) return;
    patchSec((s) => ({
      ...s,
      basic_auth: {
        ...s.basic_auth,
        users: [
          ...(s.basic_auth.users ?? []).filter((x) => x.username !== u),
          { username: u, password: newPass },
        ],
      },
    }));
    setNewUser("");
    setNewPass("");
  };

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <Shield className="h-4 w-4" />
            {t("site_workbench.sec_headers_title", {
              defaultValue: "安全响应头、敏感文件屏蔽与静态缓存",
            })}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <label className="flex items-center gap-2 text-sm">
            <Switch
              checked={sec.block_sensitive_files}
              onCheckedChange={(v) =>
                patchSec((s) => ({ ...s, block_sensitive_files: v }))
              }
            />
            {t("site_workbench.block_sensitive", {
              defaultValue:
                "一键屏蔽敏感文件 (.git / .env / .svn / .sql / .bak)",
            })}
          </label>

          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">安全响应头预设</label>
              <Select
                value={sec.security_headers_preset}
                onValueChange={(v) =>
                  patchSec((s) => ({
                    ...s,
                    security_headers_preset:
                      v as SiteSecurityConfig["security_headers_preset"],
                  }))
                }
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">关闭</SelectItem>
                  <SelectItem value="standard">
                    标准 (nosniff + SAMEORIGIN + Referrer-Policy)
                  </SelectItem>
                  <SelectItem value="strict">
                    严格 (+ DENY + Permissions-Policy)
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <label className="text-sm font-medium">静态资源缓存策略</label>
              <Select
                value={sec.static_cache_preset}
                onValueChange={(v) =>
                  patchSec((s) => ({
                    ...s,
                    static_cache_preset:
                      v as SiteSecurityConfig["static_cache_preset"],
                  }))
                }
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">关闭（由上游/默认控制）</SelectItem>
                  <SelectItem value="standard">标准缓存 (24 小时)</SelectItem>
                  <SelectItem value="aggressive">
                    强缓存 (30 天 immutable，适合带 Hash 资源)
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            目录/站点密码保护 (Basic Auth)
          </CardTitle>
          <CardDescription>
            密码在服务端使用 bcrypt 哈希保存，接口永不回传明文或哈希。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex flex-wrap items-center gap-6">
            <label className="flex items-center gap-2 text-sm">
              <Switch
                checked={sec.basic_auth.enabled}
                onCheckedChange={(v) =>
                  patchSec((s) => ({
                    ...s,
                    basic_auth: { ...s.basic_auth, enabled: v },
                  }))
                }
              />
              启用密码访问保护
            </label>
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1">
              <label className="text-xs font-medium">
                受保护路径（逗号分隔，留空保护全站）
              </label>
              <Input
                value={(sec.basic_auth.paths ?? []).join(", ")}
                onChange={(e) =>
                  patchSec((s) => ({
                    ...s,
                    basic_auth: {
                      ...s.basic_auth,
                      paths: e.target.value
                        .split(",")
                        .map((x) => x.trim())
                        .filter(Boolean),
                    },
                  }))
                }
                placeholder="/admin/*, /private/*"
              />
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium">Realm 提示</label>
              <Input
                value={sec.basic_auth.realm ?? ""}
                onChange={(e) =>
                  patchSec((s) => ({
                    ...s,
                    basic_auth: { ...s.basic_auth, realm: e.target.value },
                  }))
                }
              />
            </div>
          </div>

          <div className="space-y-2 rounded-md border p-3">
            <div className="text-xs font-medium">已配置账号</div>
            {(sec.basic_auth.users ?? []).length === 0 ? (
              <div className="text-xs text-muted-foreground">暂无账号</div>
            ) : (
              <div className="space-y-1.5">
                {(sec.basic_auth.users ?? []).map((u) => (
                  <div
                    key={u.username}
                    className="flex items-center justify-between rounded bg-muted/40 px-3 py-1.5 text-sm"
                  >
                    <span className="font-mono">{u.username}</span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() =>
                        patchSec((s) => ({
                          ...s,
                          basic_auth: {
                            ...s.basic_auth,
                            users: (s.basic_auth.users ?? []).filter(
                              (x) => x.username !== u.username,
                            ),
                          },
                        }))
                      }
                    >
                      <Trash2 className="h-4 w-4 text-destructive" />
                    </Button>
                  </div>
                ))}
              </div>
            )}
            <div className="grid gap-2 pt-2 md:grid-cols-[1fr_1fr_auto]">
              <Input
                value={newUser}
                onChange={(e) => setNewUser(e.target.value)}
                placeholder="用户名"
              />
              <Input
                type="password"
                value={newPass}
                onChange={(e) => setNewPass(e.target.value)}
                placeholder="新密码"
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={addBasicUser}
              >
                <Plus className="mr-1 h-4 w-4" />
                添加账号
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">IP 黑白名单与防盗链</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-4 md:grid-cols-3">
            <div className="space-y-1">
              <label className="text-xs font-medium">IP 访问控制模式</label>
              <Select
                value={sec.ip_acl.mode}
                onValueChange={(v) =>
                  patchSec((s) => ({
                    ...s,
                    ip_acl: {
                      ...s.ip_acl,
                      mode: v as SiteSecurityConfig["ip_acl"]["mode"],
                    },
                  }))
                }
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">关闭</SelectItem>
                  <SelectItem value="allow">仅白名单放行</SelectItem>
                  <SelectItem value="deny">拦截黑名单</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1 md:col-span-2">
              <label className="text-xs font-medium">
                IP / CIDR 列表（逗号分隔）
              </label>
              <Input
                value={(sec.ip_acl.cidrs ?? []).join(", ")}
                onChange={(e) =>
                  patchSec((s) => ({
                    ...s,
                    ip_acl: {
                      ...s.ip_acl,
                      cidrs: e.target.value
                        .split(",")
                        .map((x) => x.trim())
                        .filter(Boolean),
                    },
                  }))
                }
                placeholder="10.0.0.0/8, 203.0.113.5"
              />
            </div>
          </div>

          <div className="space-y-3 rounded-md border p-3">
            <div className="flex flex-wrap items-center gap-6 text-sm">
              <label className="flex items-center gap-2">
                <Switch
                  checked={sec.hotlink.enabled}
                  onCheckedChange={(v) =>
                    patchSec((s) => ({
                      ...s,
                      hotlink: {
                        ...s.hotlink,
                        enabled: v,
                        allowed_domains:
                          s.hotlink.allowed_domains &&
                          s.hotlink.allowed_domains.length > 0
                            ? s.hotlink.allowed_domains
                            : [domain],
                      },
                    }))
                  }
                />
                启用媒体资源防盗链
              </label>
              <label className="flex items-center gap-2">
                <Checkbox
                  checked={sec.hotlink.allow_empty_referer}
                  onCheckedChange={(v) =>
                    patchSec((s) => ({
                      ...s,
                      hotlink: {
                        ...s.hotlink,
                        allow_empty_referer: Boolean(v),
                      },
                    }))
                  }
                />
                允许直接访问（空 Referer）
              </label>
            </div>
            {sec.hotlink.enabled && (
              <div className="grid gap-3 md:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-xs font-medium">允许引用域名</label>
                  <Input
                    value={(sec.hotlink.allowed_domains ?? []).join(", ")}
                    onChange={(e) =>
                      patchSec((s) => ({
                        ...s,
                        hotlink: {
                          ...s.hotlink,
                          allowed_domains: e.target.value
                            .split(",")
                            .map((x) => x.trim())
                            .filter(Boolean),
                        },
                      }))
                    }
                    placeholder={domain}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">保护扩展名</label>
                  <Input
                    value={(sec.hotlink.extensions ?? []).join(", ")}
                    onChange={(e) =>
                      patchSec((s) => ({
                        ...s,
                        hotlink: {
                          ...s.hotlink,
                          extensions: e.target.value
                            .split(",")
                            .map((x) => x.trim())
                            .filter(Boolean),
                        },
                      }))
                    }
                    placeholder="png, jpg, jpeg, gif, webp, svg"
                  />
                </div>
              </div>
            )}
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
