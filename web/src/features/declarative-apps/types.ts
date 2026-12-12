/**
 * Wire types for declarative (code-less) apps. They mirror the Go structs in
 * `internal/services/integration/declarative` (member runtime) and
 * `internal/services/integration/plugin/declarative_service.go` (admin).
 */

// ---- Member runtime (M2-B) -------------------------------------------------

export interface DeclarativeAppSummary {
  id: string;
  name: string;
  version: string;
  description?: string;
  publisher: string;
  unsigned: boolean;
  digest?: string;
}

export interface DeclarativeViewInfo {
  id: string;
  title: string;
  description?: string;
  /** The approved DSL v1 document (untrusted JSON; the renderer validates it). */
  dsl: unknown;
}

export interface DeclarativeNavItem {
  id: string;
  label: string;
  icon?: string;
  view: string;
  order?: number;
}

export interface DeclarativeWidget {
  id: string;
  title: string;
  view: string;
  size?: string;
}

export interface DeclarativeViewsResponse {
  app: DeclarativeAppSummary;
  views: DeclarativeViewInfo[];
  forms?: unknown[];
  nav?: DeclarativeNavItem[];
  dashboard_widgets?: DeclarativeWidget[];
  operations?: unknown[];
  search_collections?: string[];
  granted?: { read: boolean; write: boolean };
}

export interface DeclarativeQueryRequest {
  view: string;
  source: string;
  state?: Record<string, unknown>;
  /** Slot context (whitelisted scalar keys only; see `SLOT_CTX_KEYS`). */
  ctx?: Record<string, string | number | boolean>;
  cursor?: string;
  limit?: number;
}

export interface DeclarativeQueryResponse {
  items: Record<string, unknown>[];
  count: number;
  value?: unknown;
  next_cursor?: string;
  truncated?: boolean;
}

export interface DeclarativeActionRequest {
  view?: string;
  /** JSON Pointer of the action inside the view document (starts with `/root`). */
  path?: string;
  operation?: string;
  params?: Record<string, unknown>;
  state?: Record<string, unknown>;
  ctx?: Record<string, string | number | boolean>;
  input?: Record<string, unknown>;
  row?: Record<string, unknown>;
  request_id?: string;
  confirmed?: boolean;
}

export interface DeclarativeActionResponse {
  effect: string;
  data?: unknown;
  replayed?: boolean;
  target?: string;
  prefill?: Record<string, unknown>;
}

// ---- Admin (console) -------------------------------------------------------

export interface DeclarativeIssue {
  path: string;
  code: string;
  message: string;
}

export interface PermissionSnapshot {
  scopes?: string[];
  delegated_scopes?: string[];
  host_capabilities?: string[];
  allowed_hosts?: string[];
  routes?: string[];
  provider_access?: string[];
  published_events?: string[];
  provides?: string[];
  requires?: string[];
  collections?: string[];
  declarative_ops?: string[];
}

export interface PermissionDiff {
  added_scopes?: string[];
  added_delegated_scopes?: string[];
  added_host_capabilities?: string[];
  added_allowed_hosts?: string[];
  added_routes?: string[];
  added_provider_access?: string[];
  added_published_events?: string[];
  added_provides?: string[];
  added_requires?: string[];
  added_collections?: string[];
  added_declarative_ops?: string[];
}

export type DeclarativePreviewAction =
  "install" | "new_version" | "unchanged" | "blocked";

export interface DeclarativePreview {
  valid: boolean;
  issues: DeclarativeIssue[];
  app_id?: string;
  name?: string;
  version?: string;
  digest?: string;
  unsigned: boolean;
  action?: DeclarativePreviewAction;
  conflict?: string;
  compatible?: boolean;
  compatibility?: { reasons?: unknown[] } | null;
  permissions: PermissionSnapshot;
  permission_diff: PermissionDiff;
  existing?: {
    active_version: string;
    active_digest: string;
    staged_version?: string;
    enabled: boolean;
    approved: boolean;
    status?: string;
  };
  summary?: {
    collections: number;
    views: number;
    forms: number;
    operations: number;
    reminders: number;
    bytes: number;
  };
}

export interface DeclarativeManifestLite {
  id: string;
  name?: string;
  version: string;
  description?: string;
  publisher?: string;
  scopes?: string[];
  allowed_hosts?: string[];
  collections?: { name?: string; schema?: unknown }[];
  events_published?: { name?: string; subject?: string; version?: number }[];
  views?: { id: string; title: string; dsl?: unknown }[];
  operations?: { id: string; kind: string; collection?: string }[];
  nav?: DeclarativeNavItem[];
  dashboard_widgets?: DeclarativeWidget[];
}

export interface DeclarativeAppRecord {
  id: string;
  version: string;
  active_version?: string;
  staged_version?: string;
  image_digest?: string;
  manifest: DeclarativeManifestLite;
  approved_by_operator: boolean;
  enabled: boolean;
  status?: string;
  last_error?: string;
  domain_scope?: string;
  domain_ids?: number[];
  install_source?: string;
  permission_diff?: PermissionDiff | null;
  installed_at?: string;
  updated_at?: string;
}

export interface DeclarativeVersionRecord {
  version: string;
  digest: string;
  installed_at: string;
  active: boolean;
  staged: boolean;
}

export interface DeclarativePackageInfo {
  plugin_id: string;
  version: string;
  digest: string;
  installed_at: string;
}

/** `POST /declarative-apps` (201 created / staged, 200 unchanged). */
export interface DeclarativeImportResult {
  staged: boolean;
  unchanged: boolean;
  plugin: DeclarativeAppRecord;
  /** Absent when `unchanged` (nothing was written). */
  package?: DeclarativePackageInfo;
}

/**
 * `GET /declarative-apps/{id}`. While a new version is staged,
 * `plugin.manifest` is still the running one; what awaits approval is
 * described by the `pending_*` fields (also present for a first install that
 * has not been approved yet).
 */
export interface DeclarativeAppDetail {
  plugin: DeclarativeAppRecord;
  unsigned: boolean;
  pending_digest?: string;
  pending_version?: string;
  pending_permissions?: PermissionSnapshot;
}

/** `GET /declarative-apps/{id}/export`. */
export interface DeclarativeExportResult {
  plugin_id: string;
  version: string;
  digest: string;
  /** The running version's manifest object. */
  manifest: unknown;
}
