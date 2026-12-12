import { mailboxRequest } from "./mailbox-api";

/**
 * 邮件管线（M4）的成员侧接口：应用规则条件 / 动作、应用规则 CRUD、撰写模板。
 * 租户与邮箱一律取自会话，请求里只带规则本身。
 */

export type RuleExtensionKind = "condition" | "action";

export interface RuleExtension {
  /** 命名空间类型名：plugin.<app_id>.<name>。 */
  type: string;
  kind: RuleExtensionKind;
  app_id: string;
  id: string;
  label_key: string;
  description_key?: string;
  /** 只含标量属性的 JSON Schema（清单安装时已校验）。 */
  params_schema?: ParamsSchema;
}

export interface ParamsSchemaProperty {
  type: "string" | "integer" | "number" | "boolean";
  title?: string;
  description?: string;
  enum?: Array<string | number>;
  default?: string | number | boolean;
  minimum?: number;
  maximum?: number;
  maxLength?: number;
}

export interface ParamsSchema {
  type: "object";
  properties?: Record<string, ParamsSchemaProperty>;
  required?: string[];
}

export interface AppRuleItem {
  type: string;
  params?: Record<string, unknown>;
}

export interface AppRule {
  id: number;
  name: string;
  enabled: boolean;
  match: "all" | "any";
  conditions: AppRuleItem[];
  actions: AppRuleItem[];
  position: number;
  created_at?: string;
  updated_at?: string;
}

export type AppRuleDraft = Omit<AppRule, "id" | "position"> & {
  id?: number;
  position?: number;
};

export interface ComposeTemplate {
  app_id: string;
  id: string;
  label_key: string;
  kind: "static" | "dynamic" | string;
  variables: string[];
}

export interface RenderedTemplate {
  subject: string;
  body_text: string;
  /** 已整体转义的安全 HTML 片段。 */
  body_html: string;
}

const BASE = "/api/v1/mailbox/pipeline";

export async function listRuleExtensions(
  signal?: AbortSignal,
): Promise<RuleExtension[]> {
  const res = await mailboxRequest<{ extensions?: RuleExtension[] }>(
    `${BASE}/rule-extensions`,
    { signal },
  );
  return res?.extensions ?? [];
}

export async function listAppRules(signal?: AbortSignal): Promise<AppRule[]> {
  const res = await mailboxRequest<{ rules?: AppRule[] }>(`${BASE}/rules`, {
    signal,
  });
  return res?.rules ?? [];
}

export async function saveAppRule(rule: AppRuleDraft): Promise<AppRule> {
  const path = rule.id ? `${BASE}/rules/${rule.id}` : `${BASE}/rules`;
  const res = await mailboxRequest<{ rule: AppRule }>(path, {
    method: rule.id ? "PUT" : "POST",
    body: rule,
  });
  return res.rule;
}

export async function deleteAppRule(id: number): Promise<void> {
  await mailboxRequest(`${BASE}/rules/${id}`, { method: "DELETE" });
}

export async function listComposeTemplates(
  signal?: AbortSignal,
): Promise<ComposeTemplate[]> {
  const res = await mailboxRequest<{ templates?: ComposeTemplate[] }>(
    `${BASE}/compose-templates`,
    { signal },
  );
  return res?.templates ?? [];
}

export async function renderComposeTemplate(
  appId: string,
  templateId: string,
  variables: Record<string, string>,
): Promise<RenderedTemplate> {
  return mailboxRequest<RenderedTemplate>(`${BASE}/compose-templates/render`, {
    method: "POST",
    body: { app_id: appId, template_id: templateId, variables },
  });
}

/** 用应用文案包解析 label_key；缺失时退回稳定的 ID，避免界面出现空白。 */
export function appLabel(
  bundle: Record<string, string> | undefined,
  labelKey: string,
  fallback: string,
): string {
  return bundle?.[labelKey] || fallback;
}
