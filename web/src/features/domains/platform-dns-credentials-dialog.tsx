import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { CheckCircle2, KeyRound, Plus, Trash2 } from "lucide-react";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import {
  deletePlatformDNSCredential,
  fetchPlatformDNSCredentials,
  matchPlatformDNSZone,
  savePlatformDNSCredential,
} from "./api";
import type { DNSProviderType, PlatformDNSCredential } from "./types";

const DNS_PROVIDERS: DNSProviderType[] = [
  "cloudflare",
  "aliyun",
  "dnspod",
  "tencent",
];

interface PlatformDNSCredentialsDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onChanged?: () => void;
}

export function PlatformDNSCredentialsDialog({
  open,
  onOpenChange,
  onChanged,
}: PlatformDNSCredentialsDialogProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [credentials, setCredentials] = useState<PlatformDNSCredential[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [provider, setProvider] = useState<DNSProviderType>("cloudflare");
  const [token, setToken] = useState("");
  const [keyId, setKeyId] = useState("");
  const [keySecret, setKeySecret] = useState("");
  const [zone, setZone] = useState("");
  const [saving, setSaving] = useState(false);

  const [deleteTarget, setDeleteTarget] =
    useState<PlatformDNSCredential | null>(null);
  const [deleting, setDeleting] = useState(false);

  const loadCredentials = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const list = await fetchPlatformDNSCredentials(signal);
        setCredentials(list);
      } catch (err: unknown) {
        if ((err as { name?: string })?.name === "AbortError") return;
        setError(errorMessage(err));
      } finally {
        setLoading(false);
      }
    },
    [errorMessage],
  );

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setStatusMessage(null);
    void loadCredentials(controller.signal);
    return () => controller.abort();
  }, [open, loadCredentials]);

  const usesToken = provider === "cloudflare" || provider === "dnspod";

  const handleAdd = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    if (usesToken && !token.trim()) return;
    if (!usesToken && (!keyId.trim() || !keySecret.trim())) return;

    setSaving(true);
    setError(null);
    setStatusMessage(null);

    const trimmedZone = zone.trim();
    const secretPayload = usesToken
      ? { token: token.trim() }
      : { access_key_id: keyId.trim(), access_key_secret: keySecret.trim() };

    setToken("");
    setKeyId("");
    setKeySecret("");

    try {
      const saved = await savePlatformDNSCredential({
        name: name.trim(),
        provider,
        credentials: secretPayload,
      });

      let probeMsg: string | null = null;
      if (trimmedZone && saved?.id) {
        try {
          const match = await matchPlatformDNSZone(saved.id, trimmedZone);
          if (match.matched) {
            probeMsg = t("dns.vault.matched_zone", {
              zone: match.zone_name || trimmedZone,
            });
          }
        } catch {
          // Probe is optional; credential itself was saved successfully.
        }
      }

      setName("");
      setZone("");
      if (probeMsg) {
        setStatusMessage(probeMsg);
      }
      await loadCredentials();
      onChanged?.();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    const targetId = deleteTarget.id;
    setDeleting(true);
    setError(null);
    setStatusMessage(null);
    try {
      await deletePlatformDNSCredential(targetId);
      setDeleteTarget(null);
      await loadCredentials();
      onChanged?.();
    } catch (err: unknown) {
      setError(errorMessage(err));
      setDeleteTarget(null);
    } finally {
      setDeleting(false);
    }
  };

  const formatTimestamp = (ts: string | undefined) => {
    if (!ts) return "";
    const parsed = new Date(ts);
    if (Number.isNaN(parsed.getTime())) return ts;
    return formatH23DateTime(parsed);
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-primary" />
              {t("dns.vault.title")}
            </DialogTitle>
            <DialogDescription>{t("dns.vault.desc")}</DialogDescription>
          </DialogHeader>

          <div className="space-y-5">
            {error && (
              <div
                role="alert"
                className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive"
              >
                {error}
              </div>
            )}

            {statusMessage && (
              <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 p-3 text-sm text-emerald-700 dark:text-emerald-300 flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 shrink-0" />
                <span>{statusMessage}</span>
              </div>
            )}

            {/* Saved credentials list */}
            <div className="space-y-2">
              {loading ? (
                <div className="space-y-2">
                  <Skeleton className="h-14 w-full" />
                  <Skeleton className="h-14 w-full" />
                </div>
              ) : credentials.length === 0 ? (
                <div className="rounded-md border border-dashed p-6 text-center text-sm text-muted-foreground">
                  {t("dns.vault.empty")}
                </div>
              ) : (
                <div className="divide-y rounded-md border">
                  {credentials.map((cred) => (
                    <div
                      key={cred.id}
                      className="flex items-center justify-between gap-3 p-3"
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-medium text-sm truncate">
                            {cred.name}
                          </span>
                          <Badge variant="secondary">
                            {t(`page.dns.provider.${cred.provider}`, {
                              defaultValue: cred.provider,
                            })}
                          </Badge>
                        </div>
                        {cred.verified_at && (
                          <p className="text-xs text-muted-foreground">
                            {formatTimestamp(cred.verified_at)}
                          </p>
                        )}
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        aria-label={t("action.delete")}
                        className="text-destructive hover:bg-destructive/10 shrink-0"
                        onClick={() => setDeleteTarget(cred)}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Add credential form */}
            <form
              onSubmit={(e) => void handleAdd(e)}
              className="space-y-4 rounded-md border p-4 bg-muted/20"
            >
              <div className="text-sm font-medium">{t("dns.vault.add")}</div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <label className="text-xs font-medium text-muted-foreground">
                    {t("dns.vault.name")}
                  </label>
                  <Input
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Cloudflare Production"
                    required
                  />
                </div>

                <div className="space-y-1.5">
                  <label className="text-xs font-medium text-muted-foreground">
                    {t("dns.vault.provider")}
                  </label>
                  <Select
                    value={provider}
                    onValueChange={(v) => setProvider(v as DNSProviderType)}
                  >
                    <SelectTrigger aria-label={t("dns.vault.provider")}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {DNS_PROVIDERS.map((p) => (
                        <SelectItem key={p} value={p}>
                          {t(`page.dns.provider.${p}`)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>

              {usesToken ? (
                <div className="space-y-1.5">
                  <label className="text-xs font-medium text-muted-foreground">
                    {t("page.dns.token")}
                  </label>
                  <Input
                    type="password"
                    autoComplete="off"
                    value={token}
                    onChange={(e) => setToken(e.target.value)}
                    required
                  />
                </div>
              ) : (
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <label className="text-xs font-medium text-muted-foreground">
                      {t("page.dns.key_id")}
                    </label>
                    <Input
                      autoComplete="off"
                      value={keyId}
                      onChange={(e) => setKeyId(e.target.value)}
                      required
                    />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-xs font-medium text-muted-foreground">
                      {t("page.dns.key_secret")}
                    </label>
                    <Input
                      type="password"
                      autoComplete="off"
                      value={keySecret}
                      onChange={(e) => setKeySecret(e.target.value)}
                      required
                    />
                  </div>
                </div>
              )}

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.dns.zone")}
                </label>
                <Input
                  value={zone}
                  onChange={(e) => setZone(e.target.value)}
                  placeholder="example.com"
                />
              </div>

              <div className="flex justify-end">
                <Button type="submit" disabled={saving}>
                  <Plus className="h-4 w-4 mr-1" />
                  {t("page.dns.probe_save")}
                </Button>
              </div>
            </form>
          </div>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(isOpen) => !isOpen && !deleting && setDeleteTarget(null)}
        title={t("action.delete")}
        description={t("dns.vault.delete_confirm")}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={handleDelete}
      />
    </>
  );
}
