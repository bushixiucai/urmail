import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  getMailboxRules,
  saveMailboxRules,
  takeoverMailboxRules,
  applyExistingMailboxRules,
  listFolders,
  listMailboxLabels,
  listForwardingTargets,
  type MailboxSieveRule,
  type MailboxRulesView,
  type MailboxFolder,
  type MailboxLabel,
  type ForwardingTargetView,
  type RuleHeader,
  type RuleMatchOperator,
  type RuleCondition,
} from "@/features/webmail/mailbox-api";
import {
  Filter,
  Plus,
  Trash2,
  Save,
  CheckCircle2,
  AlertCircle,
  ArrowUp,
  ArrowDown,
  Play,
  ShieldAlert,
} from "lucide-react";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { workspaceKeys } from "@/lib/query/workspace-keys";

interface SieveRulesSectionProps {
  initialRuleDraft?: {
    from?: string;
    subject?: string;
    folder?: string;
  } | null;
}

const DEFAULT_CONDITION: RuleCondition = {
  header: "from",
  match: "contains",
  value: "",
};

function createEmptyRule(
  draft?: { from?: string; subject?: string; folder?: string } | null,
): MailboxSieveRule {
  const firstCond: RuleCondition = draft?.from
    ? { header: "from", match: "contains", value: draft.from }
    : draft?.subject
      ? { header: "subject", match: "contains", value: draft.subject }
      : { ...DEFAULT_CONDITION };
  return {
    disabled: false,
    header: firstCond.header,
    match: firstCond.match,
    value: firstCond.value,
    conditions: [firstCond],
    match_type: "all",
    action: "fileinto",
    folder: draft?.folder || "INBOX",
    mark_read: false,
    star: false,
    labels: [],
    forward_to: "",
    continue: false,
  };
}

function normalizeRule(rule: MailboxSieveRule): MailboxSieveRule {
  const conditions =
    rule.conditions && rule.conditions.length > 0
      ? rule.conditions
      : [
          {
            header: rule.header || "from",
            match: rule.match || "contains",
            value: rule.value || "",
          },
        ];
  return {
    ...rule,
    match_type: rule.match_type || "all",
    conditions,
    labels: rule.labels || [],
    forward_to: rule.forward_to || "",
  };
}

export function SieveRulesSection({
  initialRuleDraft,
}: SieveRulesSectionProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [applying, setApplying] = useState(false);
  const [takingOver, setTakingOver] = useState(false);
  const [success, setSuccess] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [showLegacySource, setShowLegacySource] = useState(false);

  const [rulesData, setRulesData] = useState<MailboxRulesView | null>(null);
  const [localRules, setLocalRules] = useState<MailboxSieveRule[]>([]);
  const [folders, setFolders] = useState<MailboxFolder[]>([]);
  const [labels, setLabels] = useState<MailboxLabel[]>([]);
  const [forwardingTargets, setForwardingTargets] = useState<
    ForwardingTargetView[]
  >([]);

  const [showNewForm, setShowNewForm] = useState(false);
  const [draftRule, setDraftRule] = useState<MailboxSieveRule>(() =>
    createEmptyRule(initialRuleDraft),
  );

  useEffect(() => {
    if (
      initialRuleDraft &&
      (initialRuleDraft.from || initialRuleDraft.subject)
    ) {
      setDraftRule(createEmptyRule(initialRuleDraft));
      setShowNewForm(true);
    }
  }, [initialRuleDraft]);

  const loadRules = async () => {
    try {
      setLoading(true);
      setError(null);
      const [res, folderRes, labelRes, fwdRes] = await Promise.all([
        getMailboxRules(),
        listFolders(),
        Promise.resolve(listMailboxLabels?.()).then(
          (r) => r ?? { labels: [] },
          () => ({ labels: [] }),
        ),
        Promise.resolve(listForwardingTargets?.()).then(
          (r) => r ?? { targets: [] },
          () => ({ targets: [] }),
        ),
      ]);
      setRulesData(res);
      setLocalRules((res.rules?.rules || []).map(normalizeRule));
      setFolders(folderRes.folders || []);
      setLabels(labelRes.labels || []);
      setForwardingTargets((fwdRes.targets || []).filter((t) => t.verified));
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.rules.err_fetch", "Failed to load Sieve rules."),
      );
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadRules();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const isLegacyReadOnly = Boolean(
    rulesData?.state === "legacy_managesieve" ||
      rulesData?.legacy ||
      rulesData?.read_only,
  );
  const legacyScriptPreview =
    rulesData?.legacy_script || rulesData?.legacy_source_preview || "";
  const unparsedCount =
    rulesData?.unparsed_count ?? rulesData?.warnings?.length ?? 0;
  const parsedForwardTarget = rulesData?.parsed_rules?.forwarding?.enabled
    ? rulesData.parsed_rules.forwarding.target
    : undefined;
  const parsedRulesCount = rulesData?.parsed_rules?.rules?.length ?? 0;

  const handleSaveRules = async (updatedRules: MailboxSieveRule[]) => {
    if (!rulesData || isLegacyReadOnly) return;
    try {
      setSaving(true);
      setError(null);
      setSuccess(null);

      const serialized = updatedRules.map((r) => {
        const conds =
          r.conditions && r.conditions.length > 0
            ? r.conditions
            : [{ header: r.header, match: r.match, value: r.value }];
        return {
          ...r,
          header: conds[0].header,
          match: conds[0].match,
          value: conds[0].value,
          conditions: conds,
          forward_to: r.forward_to || undefined,
        };
      });

      const res = await saveMailboxRules({
        rules: {
          ...rulesData.rules,
          rules: serialized,
        },
        confirmed: true,
        expected_version: rulesData.version,
      });

      setRulesData({
        ...rulesData,
        version: res.version,
        state: res.state,
        rules: {
          ...rulesData.rules,
          rules: serialized,
        },
      });
      setLocalRules(serialized.map(normalizeRule));
      setSuccess(
        t("settings.rules.saved_success", "Filter rules saved and compiled!"),
      );
      setTimeout(() => setSuccess(null), 3000);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.rules.err_save", "Failed to save Sieve rules."),
      );
    } finally {
      setSaving(false);
    }
  };

  const handleTakeover = async (useParsed: boolean) => {
    if (!rulesData) return;
    try {
      setTakingOver(true);
      setError(null);
      await takeoverMailboxRules({
        use_parsed: useParsed,
        confirmed: true,
        ...(useParsed
          ? {}
          : {
              rules: {
                ...rulesData.rules,
                rules: [],
              },
            }),
      });
      await loadRules();
      setSuccess(
        t(
          "settings.rules.takeover_success",
          "Legacy script replaced with visual rules.",
        ),
      );
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg ||
          t("settings.rules.err_takeover", "Failed to take over legacy rules."),
      );
    } finally {
      setTakingOver(false);
    }
  };

  const [applyConfirmOpen, setApplyConfirmOpen] = useState(false);

  const handleApplyExisting = () => {
    if (!rulesData) return;
    setApplyConfirmOpen(true);
  };

  const executeApplyExisting = async () => {
    if (!rulesData) return;
    setApplyConfirmOpen(false);
    try {
      setSuccess(null);
      setApplying(true);
      setError(null);
      const res = await applyExistingMailboxRules(rulesData.version);
      if (res.unconfirmed > 0) {
        setError(t("settings.rules.apply_partial", res));
        return;
      }
      setSuccess(
        t(
          "settings.rules.apply_success",
          "Scanned {{scanned}} Inbox messages: {{matched}} matched ({{moved}} moved, {{flagged}} flagged).",
          res,
        ),
      );
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg ||
          t(
            "settings.rules.err_apply",
            "Failed to apply rules to existing messages.",
          ),
      );
    } finally {
      // Even a lost response can follow successful writes.
      for (const queryKey of [
        ["webmail", "messages"],
        workspaceKeys.foldersAll,
        ["webmail", "detail"],
        ["thread-members"],
      ]) {
        void queryClient.invalidateQueries({ queryKey });
      }
      setApplying(false);
    }
  };

  const handleAddRule = (e: React.FormEvent) => {
    e.preventDefault();
    const conds = draftRule.conditions || [];
    const hasEmptyTextCond = conds.some(
      (c) => c.header !== "has_attachment" && !c.value.trim(),
    );
    if (conds.length === 0 || hasEmptyTextCond) return;

    const nextRule: MailboxSieveRule = {
      ...draftRule,
      header: conds[0].header,
      match: conds[0].match,
      value: conds[0].value.trim(),
      conditions: conds.map((c) => ({ ...c, value: c.value.trim() })),
      folder:
        draftRule.action === "fileinto"
          ? draftRule.folder || "INBOX"
          : undefined,
    };

    const nextRules = [...localRules, nextRule];
    setLocalRules(nextRules);
    setShowNewForm(false);
    setDraftRule(createEmptyRule(null));
    void handleSaveRules(nextRules);
  };

  const handleDeleteRule = (idx: number) => {
    const nextRules = localRules.filter((_, i) => i !== idx);
    setLocalRules(nextRules);
    void handleSaveRules(nextRules);
  };

  const handleToggleRuleDisabled = (idx: number) => {
    const nextRules = localRules.map((r, i) =>
      i === idx ? { ...r, disabled: !r.disabled } : r,
    );
    setLocalRules(nextRules);
    void handleSaveRules(nextRules);
  };

  const handleMoveRule = (idx: number, direction: -1 | 1) => {
    const target = idx + direction;
    if (target < 0 || target >= localRules.length) return;
    const nextRules = [...localRules];
    const [moved] = nextRules.splice(idx, 1);
    nextRules.splice(target, 0, moved);
    setLocalRules(nextRules);
    void handleSaveRules(nextRules);
  };

  const updateDraftCondition = (idx: number, patch: Partial<RuleCondition>) => {
    const conds = [...(draftRule.conditions || [])];
    const current = conds[idx] || { ...DEFAULT_CONDITION };
    const next = { ...current, ...patch };
    if (
      patch.header === "size" &&
      next.match !== "over" &&
      next.match !== "under"
    ) {
      next.match = "over";
    } else if (
      patch.header &&
      patch.header !== "size" &&
      (next.match === "over" || next.match === "under")
    ) {
      next.match = "contains";
    }
    if (patch.header === "has_attachment") {
      next.match = "is";
      next.value = "true";
    }
    conds[idx] = next;
    setDraftRule({ ...draftRule, conditions: conds });
  };

  const toggleDraftLabel = (slug: string) => {
    const current = draftRule.labels || [];
    const exists = current.includes(slug);
    setDraftRule({
      ...draftRule,
      labels: exists ? current.filter((s) => s !== slug) : [...current, slug],
    });
  };

  return (
    <div className="space-y-6" data-testid="sieve-rules-section">
      <div className="border-b border-[var(--vellum-border)] pb-4 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-base font-semibold text-[var(--vellum-ink)] flex items-center gap-2">
            <Filter className="w-5 h-5 text-[var(--vellum-ink-secondary)]" />
            <span>{t("settings.rules.title", "Sieve Filter Rules")}</span>
          </h3>
          <p className="text-xs text-[var(--vellum-ink-secondary)] mt-1">
            {t(
              "settings.rules.subtitle",
              "Automate incoming mail sorting, labels, forwarding, and flagging with server-side Sieve filters.",
            )}
          </p>
        </div>

        {!loading && !isLegacyReadOnly && (
          <div className="flex items-center gap-2">
            {localRules.length > 0 && (
              <Button
                data-testid="btn-apply-rules-inbox"
                type="button"
                variant="outline"
                size="sm"
                disabled={applying || saving}
                onClick={handleApplyExisting}
                className="h-8 px-3 border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)] text-xs font-medium hover:bg-[var(--vellum-ground)] gap-1.5"
              >
                <Play className="w-3.5 h-3.5" />
                <span>
                  {applying
                    ? t("settings.rules.applying", "Applying...")
                    : t("settings.rules.apply_inbox", "Run on Inbox")}
                </span>
              </Button>
            )}
            <Button
              data-testid="btn-new-rule"
              type="button"
              size="sm"
              onClick={() => setShowNewForm(!showNewForm)}
              className="h-8 px-3 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold shadow-sm gap-1"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>{t("settings.rules.new_rule", "Add Filter")}</span>
            </Button>
          </div>
        )}
      </div>

      {error && (
        <div className="p-3 bg-[var(--vellum-danger-fill-soft)] border border-[var(--vellum-danger-border)] rounded-lg text-[var(--vellum-danger-text)] text-xs flex items-center gap-2">
          <AlertCircle className="w-4 h-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {success && (
        <div className="p-3 bg-[var(--vellum-success-fill)] border border-[var(--vellum-success-border)] rounded-lg text-[var(--vellum-color-success)] text-xs flex items-center gap-2">
          <CheckCircle2 className="w-4 h-4 shrink-0 text-[var(--vellum-success-text)]" />
          <span>{success}</span>
        </div>
      )}

      {loading ? (
        <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
          {t("common.loading", "Loading filter rules...")}
        </div>
      ) : (
        <div className="space-y-4">
          {isLegacyReadOnly && (
            <div
              data-testid="legacy-sieve-banner"
              className="p-4 rounded-xl border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] space-y-3"
            >
              <div className="flex items-start gap-2.5">
                <ShieldAlert className="w-4 h-4 text-[var(--vellum-ink-secondary)] mt-0.5 shrink-0" />
                <div className="space-y-1 flex-1">
                  <p className="text-xs font-semibold text-[var(--vellum-ink)]">
                    {t(
                      "settings.rules.legacy_title",
                      "Custom or legacy Sieve script is active (read-only)",
                    )}
                  </p>
                  <p className="text-xs text-[var(--vellum-ink-secondary)]">
                    {t(
                      "settings.rules.legacy_desc",
                      "To prevent overwriting custom rules, editing is locked until you import supported rules or start fresh.",
                    )}
                    {unparsedCount > 0
                      ? ` (${t("settings.rules.legacy_unparsed", "{{count}} advanced blocks cannot be imported visually", { count: unparsedCount })})`
                      : ""}
                  </p>
                  {(parsedForwardTarget || parsedRulesCount > 0) && (
                    <p
                      data-testid="legacy-sieve-summary"
                      className="text-xs font-medium text-[var(--vellum-ink)]"
                    >
                      {parsedForwardTarget
                        ? t(
                            "settings.rules.legacy_detected_forwarding",
                            "Detected forwarding: {{target}}",
                            { target: parsedForwardTarget },
                          )
                        : ""}
                      {parsedForwardTarget && parsedRulesCount > 0 ? " · " : ""}
                      {parsedRulesCount > 0
                        ? t(
                            "settings.rules.legacy_detected_rules",
                            "Detected rules: {{count}}",
                            { count: parsedRulesCount },
                          )
                        : ""}
                    </p>
                  )}
                </div>
              </div>

              {legacyScriptPreview && (
                <div>
                  <Button
                    type="button"
                    variant="link"
                    size="sm"
                    onClick={() => setShowLegacySource((v) => !v)}
                    className="h-auto p-0 text-xs underline text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                  >
                    {showLegacySource
                      ? t(
                          "settings.rules.hide_legacy_source",
                          "Hide script preview",
                        )
                      : t(
                          "settings.rules.show_legacy_source",
                          "Preview current script",
                        )}
                  </Button>
                  {showLegacySource && (
                    <pre className="mt-2 p-2.5 rounded border border-[var(--vellum-border)] bg-[var(--vellum-surface)] text-[11px] font-mono overflow-x-auto max-h-40">
                      {legacyScriptPreview}
                    </pre>
                  )}
                </div>
              )}

              <div className="flex flex-wrap gap-2">
                <Button
                  data-testid="btn-takeover-parsed"
                  type="button"
                  size="sm"
                  disabled={takingOver}
                  onClick={() => handleTakeover(true)}
                  className="h-8 px-3 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold"
                >
                  {t(
                    "settings.rules.takeover_parsed",
                    "Import supported rules & take over",
                  )}
                </Button>
                <Button
                  data-testid="btn-takeover-fresh"
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={takingOver}
                  onClick={() => handleTakeover(false)}
                  className="h-8 px-3 border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)] text-xs font-medium"
                >
                  {t("settings.rules.takeover_fresh", "Start fresh")}
                </Button>
              </div>
            </div>
          )}

          {/* New Rule Builder Form */}
          {showNewForm && !isLegacyReadOnly && (
            <form
              data-testid="new-rule-form"
              onSubmit={handleAddRule}
              className="p-4 bg-[var(--vellum-ground)] border border-[var(--vellum-border-strong)] rounded-xl space-y-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-bold text-[var(--vellum-ink)]">
                  {t("settings.rules.create_rule", "Create New Rule")}
                </span>
                <div className="flex items-center gap-2 text-xs">
                  <span className="text-[var(--vellum-ink-secondary)]">
                    {t("settings.rules.match_mode", "Match:")}
                  </span>
                  <select
                    data-testid="select-rule-match-type"
                    value={draftRule.match_type || "all"}
                    onChange={(e) =>
                      setDraftRule({
                        ...draftRule,
                        match_type: e.target.value as "all" | "any",
                      })
                    }
                    className="h-7 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                  >
                    <option value="all">
                      {t("settings.rules.match_all", "All conditions (AND)")}
                    </option>
                    <option value="any">
                      {t("settings.rules.match_any", "Any condition (OR)")}
                    </option>
                  </select>
                </div>
              </div>

              <div className="space-y-2">
                {(draftRule.conditions || []).map((cond, cIdx) => (
                  <div
                    key={cIdx}
                    className="grid grid-cols-1 sm:grid-cols-12 gap-2 items-center"
                  >
                    <select
                      data-testid={`select-cond-header-${cIdx}`}
                      value={cond.header}
                      onChange={(e) =>
                        updateDraftCondition(cIdx, {
                          header: e.target.value as RuleHeader,
                        })
                      }
                      className="sm:col-span-3 h-8 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                    >
                      <option value="from">
                        {t("settings.rules.header_from", "From")}
                      </option>
                      <option value="to">
                        {t("settings.rules.header_to", "To")}
                      </option>
                      <option value="cc">
                        {t("settings.rules.header_cc", "Cc")}
                      </option>
                      <option value="subject">
                        {t("settings.rules.header_subject", "Subject")}
                      </option>
                      <option value="body">
                        {t("settings.rules.header_body", "Body")}
                      </option>
                      <option value="subaddress">
                        {t(
                          "settings.rules.header_subaddress",
                          "Subaddress (+tag)",
                        )}
                      </option>
                      <option value="has_attachment">
                        {t(
                          "settings.rules.header_attachment",
                          "Has attachment",
                        )}
                      </option>
                      <option value="size">
                        {t("settings.rules.header_size", "Size (KB)")}
                      </option>
                    </select>

                    {cond.header !== "has_attachment" && (
                      <select
                        data-testid={`select-cond-match-${cIdx}`}
                        value={cond.match}
                        onChange={(e) =>
                          updateDraftCondition(cIdx, {
                            match: e.target.value as RuleMatchOperator,
                          })
                        }
                        className="sm:col-span-3 h-8 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                      >
                        {cond.header === "size" ? (
                          <>
                            <option value="over">
                              {t("settings.rules.match_over", "Greater than")}
                            </option>
                            <option value="under">
                              {t("settings.rules.match_under", "Less than")}
                            </option>
                          </>
                        ) : (
                          <>
                            <option value="contains">
                              {t("settings.rules.match_contains", "Contains")}
                            </option>
                            <option value="not_contains">
                              {t(
                                "settings.rules.match_not_contains",
                                "Does not contain",
                              )}
                            </option>
                            <option value="is">
                              {t("settings.rules.match_is", "Equals")}
                            </option>
                            <option value="is_not">
                              {t(
                                "settings.rules.match_is_not",
                                "Does not equal",
                              )}
                            </option>
                            <option value="matches">
                              {t("settings.rules.match_matches", "Matches (*)")}
                            </option>
                          </>
                        )}
                      </select>
                    )}

                    {cond.header !== "has_attachment" ? (
                      <Input
                        data-testid={`input-cond-value-${cIdx}`}
                        type={cond.header === "size" ? "number" : "text"}
                        value={cond.value}
                        onChange={(e) =>
                          updateDraftCondition(cIdx, { value: e.target.value })
                        }
                        placeholder={
                          cond.header === "size"
                            ? "1024"
                            : t(
                                "settings.rules.value_placeholder",
                                "e.g. newsletter@domain.com",
                              )
                        }
                        required
                        className="sm:col-span-5 h-8 px-2.5 text-xs border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                      />
                    ) : (
                      <span className="sm:col-span-8 text-xs text-[var(--vellum-ink-secondary)] px-1">
                        {t(
                          "settings.rules.has_attachment_hint",
                          "Matches messages containing file attachments",
                        )}
                      </span>
                    )}

                    {(draftRule.conditions?.length || 0) > 1 && (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        onClick={() =>
                          setDraftRule({
                            ...draftRule,
                            conditions: (draftRule.conditions || []).filter(
                              (_, i) => i !== cIdx,
                            ),
                          })
                        }
                        className="sm:col-span-1 h-7 w-7 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-text)]"
                        aria-label={t("common.delete", "Delete")}
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </Button>
                    )}
                  </div>
                ))}

                <Button
                  data-testid="btn-add-condition"
                  type="button"
                  variant="link"
                  size="sm"
                  onClick={() =>
                    setDraftRule({
                      ...draftRule,
                      conditions: [
                        ...(draftRule.conditions || []),
                        { ...DEFAULT_CONDITION },
                      ],
                    })
                  }
                  className="h-auto p-0 text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] underline"
                >
                  + {t("settings.rules.add_condition", "Add condition")}
                </Button>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-2 border-t border-[var(--vellum-border)]">
                <div>
                  <label className="block text-xs font-semibold text-[var(--vellum-ink-emphasis)] mb-1">
                    {t("settings.rules.then_action", "Action")}
                  </label>
                  <select
                    data-testid="select-rule-action"
                    value={draftRule.action}
                    onChange={(e) =>
                      setDraftRule({
                        ...draftRule,
                        action: e.target.value as MailboxSieveRule["action"],
                      })
                    }
                    className="w-full h-8 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                  >
                    <option value="fileinto">
                      {t("settings.rules.action_fileinto", "Move to Folder")}
                    </option>
                    <option value="keep">
                      {t("settings.rules.action_keep", "Keep in Inbox")}
                    </option>
                    <option value="discard">
                      {t("settings.rules.action_discard", "Discard Message")}
                    </option>
                  </select>
                </div>

                {draftRule.action === "fileinto" && (
                  <div>
                    <label className="block text-xs font-semibold text-[var(--vellum-ink-emphasis)] mb-1">
                      {t("settings.rules.target_folder", "Target Folder")}
                    </label>
                    <select
                      data-testid="select-rule-folder"
                      value={draftRule.folder || "INBOX"}
                      onChange={(e) =>
                        setDraftRule({ ...draftRule, folder: e.target.value })
                      }
                      className="w-full h-8 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                    >
                      <option value="INBOX">INBOX</option>
                      {folders
                        .filter((f) => f.name.toUpperCase() !== "INBOX")
                        .map((f) => (
                          <option key={f.name} value={f.name}>
                            {f.name}
                          </option>
                        ))}
                    </select>
                  </div>
                )}

                {forwardingTargets.length > 0 && (
                  <div>
                    <label className="block text-xs font-semibold text-[var(--vellum-ink-emphasis)] mb-1">
                      {t("settings.rules.forward_to", "Also forward copy to")}
                    </label>
                    <select
                      data-testid="select-rule-forward"
                      value={draftRule.forward_to || ""}
                      onChange={(e) =>
                        setDraftRule({
                          ...draftRule,
                          forward_to: e.target.value,
                        })
                      }
                      className="w-full h-8 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                    >
                      <option value="">
                        {t("settings.rules.no_forward", "Do not forward")}
                      </option>
                      {forwardingTargets.map((ft) => (
                        <option key={ft.id} value={ft.target_email}>
                          {ft.target_email}
                        </option>
                      ))}
                    </select>
                  </div>
                )}
              </div>

              {labels.length > 0 && (
                <div className="space-y-1">
                  <span className="block text-xs font-semibold text-[var(--vellum-ink-emphasis)]">
                    {t("settings.rules.apply_labels", "Apply labels")}
                  </span>
                  <div className="flex flex-wrap gap-1.5">
                    {labels.map((lbl) => {
                      const active = (draftRule.labels || []).includes(
                        lbl.keyword,
                      );
                      return (
                        <Button
                          key={lbl.id}
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => toggleDraftLabel(lbl.keyword)}
                          className={`h-auto px-2 py-0.5 rounded-full text-[11px] transition-colors ${
                            active
                              ? "bg-[var(--vellum-row-selected)] border-[var(--vellum-border-strong)] font-semibold text-[var(--vellum-ink)]"
                              : "bg-[var(--vellum-surface)] border-[var(--vellum-border)] font-normal text-[var(--vellum-ink-secondary)]"
                          }`}
                        >
                          {lbl.name}
                        </Button>
                      );
                    })}
                  </div>
                </div>
              )}

              <div className="flex flex-wrap items-center gap-4">
                <label className="flex items-center gap-1.5 text-xs text-[var(--vellum-ink-emphasis)] cursor-pointer">
                  <Checkbox
                    checked={Boolean(draftRule.mark_read)}
                    onCheckedChange={(checked) =>
                      setDraftRule({
                        ...draftRule,
                        mark_read: checked === true,
                      })
                    }
                  />
                  <span>{t("settings.rules.mark_read", "Mark as read")}</span>
                </label>

                <label className="flex items-center gap-1.5 text-xs text-[var(--vellum-ink-emphasis)] cursor-pointer">
                  <Checkbox
                    checked={Boolean(draftRule.star)}
                    onCheckedChange={(checked) =>
                      setDraftRule({ ...draftRule, star: checked === true })
                    }
                  />
                  <span>{t("settings.rules.star", "Star message")}</span>
                </label>

                <label className="flex items-center gap-1.5 text-xs text-[var(--vellum-ink-emphasis)] cursor-pointer">
                  <Checkbox
                    checked={Boolean(draftRule.continue)}
                    onCheckedChange={(checked) =>
                      setDraftRule({ ...draftRule, continue: checked === true })
                    }
                  />
                  <span>
                    {t(
                      "settings.rules.continue_evaluating",
                      "Continue evaluating next rules",
                    )}
                  </span>
                </label>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => setShowNewForm(false)}
                  className="h-8 px-3 text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                >
                  {t("common.cancel", "Cancel")}
                </Button>
                <Button
                  data-testid="btn-save-new-rule"
                  type="submit"
                  size="sm"
                  disabled={saving}
                  className="h-8 px-3 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold shadow-sm gap-1"
                >
                  <Save className="w-3.5 h-3.5" />
                  <span>{t("settings.rules.save_rule", "Save Rule")}</span>
                </Button>
              </div>
            </form>
          )}

          {/* Rules List */}
          {localRules.length === 0 ? (
            <div className="p-8 text-center border border-dashed border-[var(--vellum-border-strong)] rounded-xl text-xs text-[var(--vellum-ink-secondary)]">
              {t(
                "settings.rules.empty",
                "No filter rules configured yet. Create a rule to automate sorting.",
              )}
            </div>
          ) : (
            <div className="space-y-2">
              {localRules.map((rule, idx) => {
                const conds = rule.conditions || [
                  { header: rule.header, match: rule.match, value: rule.value },
                ];
                return (
                  <div
                    key={idx}
                    data-testid={`rule-row-${idx}`}
                    className={`p-3.5 bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-xl flex items-center justify-between gap-3 ${
                      rule.disabled ? "opacity-60" : ""
                    }`}
                  >
                    <div className="space-y-1 flex-1 min-w-0">
                      <div className="text-xs font-medium text-[var(--vellum-ink)] flex items-center gap-1.5 flex-wrap">
                        <span className="px-1.5 py-0.5 rounded bg-[var(--vellum-ground)] text-[11px] font-semibold">
                          {rule.match_type === "any" ? "OR" : "AND"}
                        </span>
                        {conds.map((c, ci) => (
                          <span
                            key={ci}
                            className="inline-flex items-center gap-1"
                          >
                            {ci > 0 && (
                              <span className="text-[var(--vellum-ink-secondary)]">
                                •
                              </span>
                            )}
                            <span className="font-semibold capitalize">
                              {c.header}
                            </span>
                            <span className="text-[var(--vellum-ink-secondary)]">
                              {c.match}
                            </span>
                            {c.header !== "has_attachment" && (
                              <code className="px-1.5 py-0.5 bg-[var(--vellum-ground)] rounded text-[var(--vellum-ink)]">
                                &quot;{c.value}&quot;
                              </code>
                            )}
                          </span>
                        ))}
                      </div>

                      <div className="text-xs text-[var(--vellum-ink-secondary)] flex items-center gap-2 flex-wrap">
                        <span>→</span>
                        {rule.action === "fileinto" && (
                          <span className="text-[var(--vellum-ink)] font-medium">
                            {t("settings.rules.move_to", "Move to")}:{" "}
                            {rule.folder || "INBOX"}
                          </span>
                        )}
                        {rule.action === "keep" && (
                          <span>
                            {t("settings.rules.action_keep", "Keep in Inbox")}
                          </span>
                        )}
                        {rule.action === "discard" && (
                          <span className="text-[var(--vellum-danger-text)] font-medium">
                            {t("settings.rules.action_discard", "Discard")}
                          </span>
                        )}
                        {rule.mark_read && (
                          <span className="px-1.5 py-0.5 bg-[var(--vellum-ground)] rounded text-[11px]">
                            {t("settings.rules.mark_read", "Mark read")}
                          </span>
                        )}
                        {rule.star && (
                          <span className="px-1.5 py-0.5 bg-[var(--vellum-ground)] rounded text-[11px]">
                            {t("settings.rules.star", "Star")}
                          </span>
                        )}
                        {rule.forward_to && (
                          <span className="px-1.5 py-0.5 bg-[var(--vellum-ground)] rounded text-[11px]">
                            → {rule.forward_to}
                          </span>
                        )}
                        {(rule.labels || []).map((slug) => (
                          <span
                            key={slug}
                            className="px-1.5 py-0.5 bg-[var(--vellum-row-selected)] rounded text-[11px]"
                          >
                            #{slug}
                          </span>
                        ))}
                      </div>
                    </div>

                    {!isLegacyReadOnly && (
                      <div className="flex items-center gap-1 shrink-0">
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() => handleToggleRuleDisabled(idx)}
                          className={`h-auto px-2 py-0.5 rounded text-[10px] font-bold tracking-wider transition-colors ${
                            rule.disabled
                              ? "bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)]"
                              : "bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]"
                          }`}
                          title={
                            rule.disabled
                              ? t("settings.rules.enable", "Enable")
                              : t("settings.rules.pause", "Pause")
                          }
                        >
                          {rule.disabled ? "DISABLED" : "ACTIVE"}
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          disabled={idx === 0}
                          onClick={() => handleMoveRule(idx, -1)}
                          className="h-6 w-6 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                          aria-label={t("settings.rules.move_up", "Move up")}
                        >
                          <ArrowUp className="w-3.5 h-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          disabled={idx === localRules.length - 1}
                          onClick={() => handleMoveRule(idx, 1)}
                          className="h-6 w-6 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                          aria-label={t(
                            "settings.rules.move_down",
                            "Move down",
                          )}
                        >
                          <ArrowDown className="w-3.5 h-3.5" />
                        </Button>
                        <Button
                          data-testid={`btn-delete-rule-${idx}`}
                          type="button"
                          size="icon"
                          variant="ghost"
                          onClick={() => handleDeleteRule(idx)}
                          className="h-6 w-6 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-text)]"
                          aria-label={t("common.delete", "Delete")}
                        >
                          <Trash2 className="w-4 h-4" />
                        </Button>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
      <ConfirmDialog
        open={applyConfirmOpen}
        onOpenChange={setApplyConfirmOpen}
        title={t("settings.rules.apply_existing", "Apply to existing mail")}
        description={t("settings.rules.apply_confirm")}
        onConfirm={executeApplyExisting}
      />
    </div>
  );
}
