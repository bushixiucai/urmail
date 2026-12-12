import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ShieldAlert } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatH23DateTime } from "@/lib/format-h23";
import type {
  RemoteAllowBody,
  RemoteAllowKind,
  RemoteBreakerState,
  RemoteCredentialBody,
  RemoteKeyState,
  RemoteServiceStatusCode,
} from "./remote-api";

/** 「超级管理员 + Step-Up」操作的醒目标记。 */
export function SensitiveBadge() {
  const { t } = useTranslation();
  return (
    <Badge
      variant="warning"
      className="text-[11px]"
      title={t("page.plugins.remote.sensitive_hint")}
      data-testid="remote-sensitive-badge"
    >
      <ShieldAlert className="h-3 w-3" />
      {t("page.plugins.remote.sensitive")}
    </Badge>
  );
}

export function useStatusLabel() {
  const { t } = useTranslation();
  return (status: RemoteServiceStatusCode): string => {
    switch (status) {
      case "enabled":
        return t("page.plugins.remote.status_enabled");
      case "disabled":
        return t("page.plugins.remote.status_disabled");
      case "unconfigured":
        return t("page.plugins.remote.status_unconfigured");
      case "unsupported":
        return t("page.plugins.remote.status_unsupported");
      default:
        return status;
    }
  };
}

export function useBreakerLabel() {
  const { t } = useTranslation();
  return (state: RemoteBreakerState): string => {
    switch (state) {
      case "closed":
        return t("page.plugins.remote.breaker_closed");
      case "open":
        return t("page.plugins.remote.breaker_open");
      case "half_open":
        return t("page.plugins.remote.breaker_half_open");
      default:
        return t("page.plugins.remote.breaker_unknown");
    }
  };
}

export function useKeyStateLabel() {
  const { t } = useTranslation();
  return (state: RemoteKeyState): string => {
    switch (state) {
      case "active":
        return t("page.plugins.remote.key_state_active");
      case "retiring":
        return t("page.plugins.remote.key_state_retiring");
      case "revoked":
        return t("page.plugins.remote.key_state_revoked");
      default:
        return state;
    }
  };
}

export function useAllowKindLabel() {
  const { t } = useTranslation();
  return (kind: RemoteAllowKind): string =>
    kind === "cidr"
      ? t("page.plugins.remote.allow_kind_cidr")
      : t("page.plugins.remote.allow_kind_host");
}

export function fmtTime(value?: string): string {
  return value ? formatH23DateTime(value) : "—";
}

/** 简单的确认对话框（关闭后再执行，避免与 Step-Up 对话框叠加）。 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  destructive,
  testId,
  onCancel,
  onConfirm,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  destructive?: boolean;
  testId: string;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            variant={destructive ? "destructive" : "default"}
            onClick={onConfirm}
            data-testid={testId}
          >
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function EndpointDialog({
  open,
  initial,
  defaultEndpoint,
  busy,
  onCancel,
  onSubmit,
}: {
  open: boolean;
  initial: string;
  defaultEndpoint?: string;
  busy: boolean;
  onCancel: () => void;
  onSubmit: (endpoint: string) => void;
}) {
  const { t } = useTranslation();
  const [value, setValue] = useState(initial);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            {t("page.plugins.remote.endpoint_edit")}
            <SensitiveBadge />
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.remote.endpoint_edit_desc")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          <Label htmlFor="remote-endpoint-input">
            {t("page.plugins.remote.endpoint")}
          </Label>
          <Input
            id="remote-endpoint-input"
            value={value}
            placeholder={defaultEndpoint || "https://app.example.com/urmail"}
            onChange={(e) => setValue(e.target.value)}
            data-testid="remote-endpoint-input"
          />
          <p className="text-xs text-muted-foreground">
            {t("page.plugins.remote.endpoint_clear_hint")}
          </p>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            disabled={busy}
            onClick={() => onSubmit(value.trim())}
            data-testid="remote-endpoint-save"
          >
            {t("action.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function parsePorts(raw: string): number[] | null {
  const parts = raw
    .split(/[\s,]+/)
    .map((p) => p.trim())
    .filter(Boolean);
  const ports = parts.map((p) => Number(p));
  if (ports.some((p) => !Number.isInteger(p) || p < 1 || p > 65535)) {
    return null;
  }
  return ports;
}

export function AllowDialog({
  open,
  busy,
  onCancel,
  onSubmit,
}: {
  open: boolean;
  busy: boolean;
  onCancel: () => void;
  onSubmit: (body: RemoteAllowBody) => void;
}) {
  const { t } = useTranslation();
  const [kind, setKind] = useState<RemoteAllowKind>("host");
  const [value, setValue] = useState("");
  const [ports, setPorts] = useState("");
  const [note, setNote] = useState("");
  const parsed = parsePorts(ports);
  const valid = value.trim() !== "" && parsed !== null;
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            {t("page.plugins.remote.allow_add")}
            <SensitiveBadge />
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.remote.allow_add_desc")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          <div className="flex gap-4" role="radiogroup">
            {(["host", "cidr"] as const).map((k) => (
              <label key={k} className="flex items-center gap-1.5 text-sm">
                <input
                  type="radio"
                  name="remote-allow-kind"
                  checked={kind === k}
                  onChange={() => setKind(k)}
                  data-testid={`remote-allow-kind-${k}`}
                />
                {k === "cidr"
                  ? t("page.plugins.remote.allow_kind_cidr")
                  : t("page.plugins.remote.allow_kind_host")}
              </label>
            ))}
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="remote-allow-value">
              {t("page.plugins.remote.allow_value")}
            </Label>
            <Input
              id="remote-allow-value"
              value={value}
              placeholder={kind === "cidr" ? "10.20.0.0/16" : "crm.internal"}
              onChange={(e) => setValue(e.target.value)}
              data-testid="remote-allow-value"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="remote-allow-ports">
              {t("page.plugins.remote.allow_ports")}
            </Label>
            <Input
              id="remote-allow-ports"
              value={ports}
              placeholder="443, 8443"
              onChange={(e) => setPorts(e.target.value)}
              aria-invalid={parsed === null}
              data-testid="remote-allow-ports"
            />
            <p className="text-xs text-muted-foreground">
              {t("page.plugins.remote.allow_ports_hint")}
            </p>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="remote-allow-note">
              {t("page.plugins.remote.allow_note")}
            </Label>
            <Input
              id="remote-allow-note"
              value={note}
              maxLength={200}
              onChange={(e) => setNote(e.target.value)}
            />
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            disabled={busy || !valid}
            onClick={() =>
              onSubmit({
                kind,
                value: value.trim(),
                ports: parsed ?? [],
                note: note.trim(),
              })
            }
            data-testid="remote-allow-save"
          >
            {t("action.add")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function CredentialDialog({
  open,
  approvedScopes,
  busy,
  onCancel,
  onSubmit,
}: {
  open: boolean;
  approvedScopes: string[];
  busy: boolean;
  onCancel: () => void;
  onSubmit: (body: RemoteCredentialBody) => void;
}) {
  const { t } = useTranslation();
  const [label, setLabel] = useState("");
  const [days, setDays] = useState("90");
  const [scopes, setScopes] = useState<string[]>([]);
  const ttl = Number(days);
  // The core rejects credentials without an explicit scope (an empty set would
  // silently widen with every later approval), so require at least one here.
  const valid =
    Number.isInteger(ttl) && ttl >= 1 && ttl <= 365 && scopes.length > 0;
  const ttlValid = Number.isInteger(ttl) && ttl >= 1 && ttl <= 365;
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            {t("page.plugins.remote.cred_create")}
            <SensitiveBadge />
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.remote.cred_create_desc")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          <div className="space-y-1.5">
            <Label htmlFor="remote-cred-label">
              {t("page.plugins.remote.cred_label")}
            </Label>
            <Input
              id="remote-cred-label"
              value={label}
              maxLength={80}
              onChange={(e) => setLabel(e.target.value)}
              data-testid="remote-cred-label"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="remote-cred-days">
              {t("page.plugins.remote.cred_ttl_days")}
            </Label>
            <Input
              id="remote-cred-days"
              inputMode="numeric"
              value={days}
              onChange={(e) => setDays(e.target.value)}
              aria-invalid={!ttlValid}
              data-testid="remote-cred-days"
            />
          </div>
          <div className="space-y-1.5">
            <Label>{t("page.plugins.remote.cred_scopes")}</Label>
            <div className="grid max-h-40 gap-1.5 overflow-y-auto rounded-md border border-border p-3 sm:grid-cols-2">
              {approvedScopes.map((s) => (
                <label key={s} className="flex items-center gap-2 text-xs">
                  <Checkbox
                    checked={scopes.includes(s)}
                    onCheckedChange={() =>
                      setScopes((cur) =>
                        cur.includes(s)
                          ? cur.filter((x) => x !== s)
                          : [...cur, s],
                      )
                    }
                    data-testid={`remote-cred-scope-${s}`}
                  />
                  <span className="truncate font-mono">{s}</span>
                </label>
              ))}
            </div>
            <p className="text-xs text-muted-foreground">
              {t("page.plugins.remote.cred_scopes_hint")}
            </p>
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            disabled={busy || !valid}
            onClick={() =>
              onSubmit({ label: label.trim(), scopes, ttl_days: ttl })
            }
            data-testid="remote-cred-save"
          >
            {t("action.confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** 新建凭据后一次性展示密钥。 */
export function SecretDialog({
  credId,
  secret,
  onClose,
}: {
  credId: string;
  secret: string;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(secret);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>
            {t("page.plugins.remote.cred_created_title")}
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.remote.cred_created_desc")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2 text-sm">
          <div>
            <span className="text-xs text-muted-foreground">
              {t("page.plugins.remote.col_cred_id")}
            </span>
            <code
              className="block break-all font-mono text-xs"
              data-testid="remote-cred-id"
            >
              {credId}
            </code>
          </div>
          <div>
            <span className="text-xs text-muted-foreground">
              {t("page.plugins.remote.cred_secret")}
            </span>
            <code
              className="block break-all rounded-md border border-border bg-muted p-2 font-mono text-xs"
              data-testid="remote-cred-secret"
            >
              {secret}
            </code>
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => void copy()}>
            {copied ? t("page.plugins.remote.copied") : t("action.copy")}
          </Button>
          <Button
            type="button"
            onClick={onClose}
            data-testid="remote-secret-done"
          >
            {t("action.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
