import { useTranslation } from "react-i18next";
import { AlertTriangle } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { Badge } from "@/components/ui/badge";

interface ScopeOption {
  scope: string;
  group: string;
  requiredPerm?: string;
  bodyRead?: boolean;
}

const ADMIN_SCOPES: ScopeOption[] = [
  { scope: "ops:read", group: "platform", requiredPerm: "system:read" },
  { scope: "ops:write", group: "platform", requiredPerm: "system:manage" },
  {
    scope: "domains:read",
    group: "provisioning",
    requiredPerm: "domains:read",
  },
  {
    scope: "domains:write",
    group: "provisioning",
    requiredPerm: "domains:write",
  },
  {
    scope: "mailboxes:read",
    group: "provisioning",
    requiredPerm: "mailboxes:read",
  },
  {
    scope: "mailboxes:write",
    group: "provisioning",
    requiredPerm: "mailboxes:write",
  },
  {
    scope: "aliases:read",
    group: "provisioning",
    requiredPerm: "aliases:read",
  },
  {
    scope: "aliases:write",
    group: "provisioning",
    requiredPerm: "aliases:write",
  },
  {
    scope: "directory:sync",
    group: "provisioning",
    requiredPerm: "mailboxes:write",
  },
  {
    scope: "api_keys:read",
    group: "credentials",
    requiredPerm: "open_api:read",
  },
  {
    scope: "api_keys:write",
    group: "credentials",
    requiredPerm: "open_api:write",
  },
  { scope: "pats:read", group: "credentials", requiredPerm: "open_api:read" },
  { scope: "pats:write", group: "credentials", requiredPerm: "open_api:write" },
  {
    scope: "webhooks:read",
    group: "integration",
    requiredPerm: "open_api:read",
  },
  {
    scope: "webhooks:write",
    group: "integration",
    requiredPerm: "open_api:write",
  },
  { scope: "plugins:read", group: "integration", requiredPerm: "plugins:read" },
  {
    scope: "plugins:write",
    group: "integration",
    requiredPerm: "plugins:write",
  },
  { scope: "sso:read", group: "identity", requiredPerm: "sso:read" },
  { scope: "sso:write", group: "identity", requiredPerm: "sso:write" },
  {
    scope: "compliance:read",
    group: "compliance",
    requiredPerm: "archive:read",
  },
  {
    scope: "compliance:write",
    group: "compliance",
    requiredPerm: "archive:manage",
  },
  {
    scope: "messages:send",
    group: "messaging",
    requiredPerm: "delivery:manage",
  },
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
  selected,
  onChange,
}: ScopeSelectorProps) {
  const { t } = useTranslation();
  const auth = useOptionalAuth();

  const options =
    kind === "pat"
      ? PAT_SCOPES
      : ADMIN_SCOPES.filter((o) => {
          if (o.bodyRead) return true;
          if (!auth || auth.isSuperAdmin || !o.requiredPerm) return true;
          return auth.hasPermission(o.requiredPerm);
        });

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
            <Badge
              key={s}
              variant="secondary"
              className="font-mono text-[10px]"
            >
              {s}
            </Badge>
          ))}
        </div>
      )}
    </div>
  );
}
