import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import type {
  DeclarativeAppRecord,
  PermissionDiff,
  PermissionSnapshot,
} from "./types";

/** [snapshot field, diff field, i18n key] — display order matters. */
const SECTIONS = [
  ["collections", "added_collections", "declarative_app.perm.collections"],
  ["scopes", "added_scopes", "declarative_app.perm.scopes"],
  [
    "delegated_scopes",
    "added_delegated_scopes",
    "declarative_app.perm.delegated_scopes",
  ],
  [
    "published_events",
    "added_published_events",
    "declarative_app.perm.published_events",
  ],
  [
    "declarative_ops",
    "added_declarative_ops",
    "declarative_app.perm.declarative_ops",
  ],
  [
    "allowed_hosts",
    "added_allowed_hosts",
    "declarative_app.perm.allowed_hosts",
  ],
  [
    "host_capabilities",
    "added_host_capabilities",
    "declarative_app.perm.host_capabilities",
  ],
  ["routes", "added_routes", "declarative_app.perm.routes"],
  [
    "provider_access",
    "added_provider_access",
    "declarative_app.perm.provider_access",
  ],
  ["provides", "added_provides", "declarative_app.perm.provides"],
  ["requires", "added_requires", "declarative_app.perm.requires"],
] as const satisfies readonly [
  keyof PermissionSnapshot,
  keyof PermissionDiff,
  string,
][];

/** Builds the requested-permission snapshot of a stored app from its manifest. */
export function snapshotFromRecord(
  record: DeclarativeAppRecord,
): PermissionSnapshot {
  const m = record.manifest;
  return {
    scopes: m.scopes ?? [],
    allowed_hosts: m.allowed_hosts ?? [],
    collections: (m.collections ?? []).flatMap((c) => (c.name ? [c.name] : [])),
    published_events: (m.events_published ?? []).flatMap((e) =>
      e.name ? [`${e.name}:${e.subject ?? ""}`] : [],
    ),
    declarative_ops: (m.operations ?? []).map(
      (o) => `op:${o.id}:${o.kind}${o.collection ? `:${o.collection}` : ""}`,
    ),
  };
}

/**
 * What an app asks for, grouped by kind. Entries that expand beyond what is
 * already approved are highlighted, so a reviewer sees exactly what changed.
 */
export function PermissionSummary({
  permissions,
  diff,
}: {
  permissions: PermissionSnapshot;
  diff?: PermissionDiff | null;
}) {
  const { t } = useTranslation();
  const rows = SECTIONS.flatMap(([field, diffField, labelKey]) => {
    const items = permissions[field] ?? [];
    if (items.length === 0) return [];
    return [
      { field, labelKey, items, added: new Set(diff?.[diffField] ?? []) },
    ];
  });
  if (rows.length === 0) {
    return (
      <p className="text-xs text-muted-foreground">
        {t("declarative_app.perm.none")}
      </p>
    );
  }
  return (
    <dl className="space-y-3 text-xs" data-testid="declarative-permissions">
      {rows.map((row) => (
        <div key={row.field} className="space-y-1">
          <dt className="font-medium">{t(row.labelKey)}</dt>
          <dd className="flex flex-wrap gap-1">
            {row.items.map((item) => (
              <Badge
                key={item}
                variant={row.added.has(item) ? "warning" : "secondary"}
                className="font-mono text-[10px]"
                title={
                  row.added.has(item)
                    ? t("declarative_app.perm.new")
                    : undefined
                }
              >
                {item}
              </Badge>
            ))}
          </dd>
        </div>
      ))}
    </dl>
  );
}
