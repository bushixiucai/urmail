import { useTranslation } from "react-i18next";
import { AlertTriangle } from "lucide-react";
import { Badge } from "@/components/ui/badge";

interface ScopeOption {
  scope: string;
  group: string;
  bodyRead?: boolean;
}

const ADMIN_SCOPES: ScopeOption[] = [
  { scope: "tenants:read", group: "platform" },
  { scope: "tenants:write", group: "platform" },
  { scope: "ops:read", group: "platform" },
  { scope: "ops:write", group: "platform" },
  { scope: "domains:read", group: "provisioning" },
  { scope: "domains:write", group: "provisioning" },
  { scope: "mailboxes:read", group: "provisioning" },
  { scope: "mailboxes:write", group: "provisioning" },
  { scope: "aliases:read", group: "provisioning" },
  { scope: "aliases:write", group: "provisioning" },
  { scope: "directory:sync", group: "provisioning" },
  { scope: "api_keys:read", group: "credentials" },
  { scope: "api_keys:write", group: "credentials" },
  { scope: "pats:read", group: "credentials" },
  { scope: "pats:write", group: "credentials" },
  { scope: "webhooks:read", group: "integration" },
  { scope: "webhooks:write", group: "integration" },
  { scope: "plugins:read", group: "integration" },
  { scope: "plugins:write", group: "integration" },
  { scope: "sso:read", group: "identity" },
  { scope: "sso:write", group: "identity" },
  { scope: "compliance:read", group: "compliance" },
  { scope: "compliance:write", group: "compliance" },
  { scope: "messages:send", group: "messaging" },
  { scope: "mail:read", group: "forbidden_body", bodyRead: true },
  { scope: "messages:read", group: "forbidden_body", bodyRead: true },
  { scope: "attachments:read", group: "forbidden_body", bodyRead: true },
];

const PAT_SCOPES: ScopeOption[] = [
  { scope: "mail:read", group: "mailbox" },
  { scope: "mail:send", group: "mailbox" },
  { scope: "messages:read", group: "mailbox" },
  { scope: "attachments:read", group: "mailbox" },
  { scope: "pats:read", group: "credentials" },
  { scope: "pats:write", group: "credentials" },
];

interface ScopeSelectorProps {
  kind: "api_key" | "pat";
  scopeLevel?: "tenant" | "platform";
  selected: string[];
  onChange: (scopes: string[]) => void;
}

export function ScopeSelector({
  kind,
  scopeLevel = "tenant",
  selected,
  onChange,
}: ScopeSelectorProps) {
  const { t } = useTranslation();

  const options =
    kind === "pat"
      ? PAT_SCOPES
      : ADMIN_SCOPES.filter(
          (o) => scopeLevel === "platform" || o.group !== "platform",
        );

  const toggle = (scope: string, disabled?: boolean) => {
    if (disabled) return;
    if (selected.includes(scope)) {
      onChange(selected.filter((s) => s !== scope));
    } else {
      onChange([...selected, scope]);
    }
  };

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap gap-1.5 rounded-md border bg-muted/20 p-2.5">
        {options.map((opt) => {
          const active = selected.includes(opt.scope);
          const disabled = kind === "api_key" && Boolean(opt.bodyRead);
          return (
            <button
              key={opt.scope}
              type="button"
              disabled={disabled}
              onClick={() => toggle(opt.scope, disabled)}
              title={
                disabled
                  ? t("page.open_platform.api_keys.body_read_forbidden_hint")
                  : opt.scope
              }
              className={`inline-flex items-center gap-1 rounded px-2 py-1 text-[11px] font-mono border transition-colors ${
                disabled
                  ? "opacity-45 cursor-not-allowed border-dashed border-muted-foreground/40 text-muted-foreground"
                  : active
                    ? "bg-primary text-primary-foreground border-primary cursor-pointer"
                    : "bg-background hover:bg-muted border-border text-foreground cursor-pointer"
              }`}
            >
              <span>{opt.scope}</span>
            </button>
          );
        })}
      </div>
      {kind === "api_key" && (
        <p className="flex items-center gap-1.5 text-[11px] text-amber-700 dark:text-amber-400">
          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
          <span>
            {t("page.open_platform.api_keys.body_read_forbidden_hint")}
          </span>
        </p>
      )}
      {selected.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {selected.map((s) => (
            <Badge key={s} variant="secondary" className="font-mono text-[10px]">
              {s}
            </Badge>
          ))}
        </div>
      )}
    </div>
  );
}
