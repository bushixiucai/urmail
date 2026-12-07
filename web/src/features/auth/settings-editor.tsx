import { useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import { Card, CardHeader, CardTitle, CardContent } from "@/components/ui/card";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

const MB_BYTES = 1024 * 1024;
const GB_BYTES = 1024 * 1024 * 1024;

/** Edits only this scope; clearing a field restores its inherited value. */
export function SettingsEditor({
  platform = false,
  brandId,
}: {
  platform?: boolean;
  brandId?: number;
}) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const [locale, setLocale] = useState("");
  const [primary, setPrimary] = useState("");
  const [quotaValue, setQuotaValue] = useState("");
  const [quotaUnit, setQuotaUnit] = useState<"MB" | "GB">("GB");
  const [timezone, setTimezone] = useState("");
  const [notice, setNotice] = useState("");
  const [pending, setPending] = useState(false);
  const [edited, setEdited] = useState<Set<string>>(new Set());
  const changed = (key: string) => setEdited((prev) => new Set([...prev, key]));
  const path = brandId
    ? `/api/v1/system/brands/${brandId}/settings`
    : "/api/v1/system/settings";
  useEffect(() => {
    const controller = new AbortController();
    request<{ settings: Record<string, unknown> }>(path, {
      signal: controller.signal,
    })
      .then((data) => {
        if (controller.signal.aborted) return;
        const settings = data.settings ?? {};
        setNotice("");
        setLocale(typeof settings.locale === "string" ? settings.locale : "");
        const theme = settings.theme as Record<string, unknown> | undefined;
        setPrimary(typeof theme?.primary === "string" ? theme.primary : "");
        if (typeof settings.mailbox_default_quota_bytes === "number") {
          const bytes = settings.mailbox_default_quota_bytes;
          if (bytes >= GB_BYTES && bytes % GB_BYTES === 0) {
            setQuotaUnit("GB");
            setQuotaValue(String(bytes / GB_BYTES));
          } else {
            setQuotaUnit("MB");
            setQuotaValue(String(Math.round((bytes / MB_BYTES) * 100) / 100));
          }
        } else {
          setQuotaValue("");
          setQuotaUnit("GB");
        }
        setTimezone(
          typeof settings.business_timezone === "string"
            ? settings.business_timezone
            : "",
        );
        setEdited(new Set());
      })
      .catch(
        (err: unknown) =>
          !controller.signal.aborted && setNotice(errorMessage(err)),
      );
    return () => controller.abort();
  }, [path, t, errorMessage]);
  const save = async (e: FormEvent) => {
    e.preventDefault();
    if (pending) return;
    setPending(true);
    try {
      await request(path, {
        method: "PATCH",
        body: {
          settings: Object.fromEntries(
            Object.entries({
              locale: locale || null,
              business_timezone: timezone || null,
              theme: primary ? { primary } : null,
              mailbox_default_quota_bytes:
                quotaValue.trim() === ""
                  ? null
                  : Math.round(
                      Number(quotaValue) *
                        (quotaUnit === "GB" ? GB_BYTES : MB_BYTES),
                    ),
            }).filter(([key]) => edited.has(key)),
          ),
        },
      });
      setEdited(new Set());
      setNotice(t("page.settings.saved"));
      toast.success(t("page.settings.saved"));
    } catch (err: unknown) {
      const msg = errorMessage(err);
      setNotice(msg);
      toast.error(msg);
    } finally {
      setPending(false);
    }
  };
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          {t(
            brandId
              ? "page.settings.brand"
              : platform
                ? "page.settings.platform"
                : "page.settings.tenant",
          )}
        </CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={save} className="space-y-3">
          <p className="text-sm text-muted-foreground">
            {t("page.settings.inheritance_hint")}
          </p>
          <label className="grid gap-1 text-sm">
            {t("page.settings.locale")}
            <Select
              value={locale || "__inherit__"}
              onValueChange={(val) => {
                setLocale(val === "__inherit__" ? "" : val);
                changed("locale");
              }}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__inherit__">
                  {t("page.settings.inherit")}
                </SelectItem>
                <SelectItem value="zh-CN">中文</SelectItem>
                <SelectItem value="en">English</SelectItem>
              </SelectContent>
            </Select>
          </label>
          <label className="grid gap-1 text-sm">
            {t("page.settings.primary")}
            <Input
              value={primary}
              onChange={(e) => {
                setPrimary(e.target.value);
                changed("theme");
              }}
              placeholder="#rrggbb"
              pattern="#[0-9a-fA-F]{6}"
            />
          </label>
          <div className="grid gap-1">
            <label htmlFor="settings-default-quota">
              {t("page.settings.default_quota", {
                defaultValue: "默认邮箱额度",
              })}
            </label>
            <div className="flex gap-2">
              <Input
                id="settings-default-quota"
                type="number"
                min="0"
                step="any"
                placeholder={t("page.settings.inherit")}
                value={quotaValue}
                onChange={(e) => {
                  setQuotaValue(e.target.value);
                  changed("mailbox_default_quota_bytes");
                }}
              />
              <Select
                value={quotaUnit}
                onValueChange={(val: "MB" | "GB") => {
                  setQuotaUnit(val);
                  if (quotaValue.trim() !== "") {
                    changed("mailbox_default_quota_bytes");
                  }
                }}
              >
                <SelectTrigger className="w-24">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="MB">MB</SelectItem>
                  <SelectItem value="GB">GB</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
          <label className="grid gap-1">
            {t("page.settings.business_timezone")}
            <Input
              value={timezone}
              onChange={(e) => {
                setTimezone(e.target.value);
                changed("business_timezone");
              }}
              placeholder="Asia/Shanghai"
              maxLength={100}
            />
            <span className="text-xs text-muted-foreground">
              {t("page.settings.timezone_help")}
            </span>
          </label>
          <Button type="submit" disabled={pending || edited.size === 0}>
            {t("action.save")}
          </Button>
          {notice && (
            <p role="status" className="text-sm break-words">
              {notice}
            </p>
          )}
        </form>
      </CardContent>
    </Card>
  );
}
