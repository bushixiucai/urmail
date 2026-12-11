import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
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
  Forward,
} from "lucide-react";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { workspaceKeys } from "@/lib/query/workspace-keys";

interface SieveRulesSectionProps {
  initialRuleDraft?: {
    from?: string;
    subject?: string;
    folder?: string;
  } | null;
  hideHeader?: boolean;
}

interface DraftAction {
  type:
    | "fileinto"
    | "mark_read"
    | "star"
    | "label"
    | "forward"
    | "keep"
    | "discard";
  folder?: string;
  keyword?: string;
  target?: string;
}

const DEFAULT_CONDITION: RuleCondition = {
  header: "from",
  match: "contains",
  value: "",
};

const DEFAULT_ACTION: DraftAction = {
  type: "fileinto",
  folder: "INBOX",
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
  hideHeader = false,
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
  const [draftActions, setDraftActions] = useState<DraftAction[]>(() => [
    { type: "fileinto", folder: initialRuleDraft?.folder || "INBOX" },
  ]);

  useEffect(() => {
    if (
      initialRuleDraft &&
      (initialRuleDraft.from || initialRuleDraft.subject)
    ) {
      setDraftRule(createEmptyRule(initialRuleDraft));
      setDraftActions([
        { type: "fileinto", folder: initialRuleDraft.folder || "INBOX" },
      ]);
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
      (c) =>
        c.header !== "has_attachment" &&
        c.header !== "always" &&
        !c.value.trim(),
    );
    if (conds.length === 0 || hasEmptyTextCond) return;

    const hasDiscard = draftActions.some((a) => a.type === "discard");
    const fileintoAct = draftActions.find((a) => a.type === "fileinto");
    const resolvedAction: MailboxSieveRule["action"] = hasDiscard
      ? "discard"
      : fileintoAct
        ? "fileinto"
        : "keep";

    const labelKeywords = Array.from(
      new Set(
        draftActions
          .filter((a) => a.type === "label" && a.keyword)
          .map((a) => a.keyword!),
      ),
    );
    const forwardList = Array.from(
      new Set(
        draftActions
          .filter((a) => a.type === "forward" && a.target)
          .map((a) => a.target!),
      ),
    );

    const nextRule: MailboxSieveRule = {
      ...draftRule,
      header: conds[0].header,
      match: conds[0].match,
      value: conds[0].value.trim(),
      conditions: conds.map((c) => ({ ...c, value: c.value.trim() })),
      action: resolvedAction,
      folder:
        resolvedAction === "fileinto"
          ? fileintoAct?.folder || "INBOX"
          : undefined,
      mark_read: hasDiscard
        ? false
        : draftActions.some((a) => a.type === "mark_read"),
      star: hasDiscard ? false : draftActions.some((a) => a.type === "star"),
      labels: hasDiscard ? [] : labelKeywords,
      forward_to: hasDiscard ? undefined : forwardList[0],
      forward_targets:
        hasDiscard || forwardList.length <= 1 ? undefined : forwardList,
      continue: hasDiscard ? false : Boolean(draftRule.continue),
    };

    const nextRules = [...localRules, nextRule];
    setLocalRules(nextRules);
    setShowNewForm(false);
    setDraftRule(createEmptyRule(null));
    setDraftActions([{ ...DEFAULT_ACTION }]);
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
    } else if (patch.header === "always") {
      next.match = "is";
      next.value = "true";
    }
    conds[idx] = next;
    setDraftRule({ ...draftRule, conditions: conds });
  };

  const updateDraftAction = (idx: number, patch: Partial<DraftAction>) => {
    setDraftActions((prev) => {
      const next = [...prev];
      const cur = next[idx] || { ...DEFAULT_ACTION };
      const updated: DraftAction = { ...cur, ...patch };
      if (patch.type === "fileinto" && !updated.folder) {
        updated.folder = "INBOX";
      } else if (patch.type === "label" && !updated.keyword) {
        updated.keyword = labels[0]?.keyword || "";
      } else if (patch.type === "forward" && !updated.target) {
        updated.target = forwardingTargets[0]?.target_email || "";
      }
      next[idx] = updated;
      return next;
    });
  };

  const headerActions =
    !loading && !isLegacyReadOnly ? (
      <div className="flex items-center gap-2">
        {localRules.length > 0 && (
          <Button
            data-testid="btn-apply-rules-inbox"
            type="button"
            variant="outline"
            size="sm"
            disabled={applying || saving}
            onClick={handleApplyExisting}
            className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] text-xs font-medium hover:bg-[var(--um-ground)] gap-1.5"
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
          className="h-8 px-3 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold shadow-sm gap-1"
        >
          <Plus className="w-3.5 h-3.5" />
          <span>{t("settings.rules.new_rule", "Add Filter")}</span>
        </Button>
      </div>
    ) : null;

  return (
    <div className="space-y-6" data-testid="sieve-rules-section">
      {!hideHeader ? (
        <div className="border-b border-[var(--um-border)] pb-4 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
              <Filter className="w-5 h-5 text-[var(--um-ink-secondary)]" />
              <span>{t("settings.rules.title", "Sieve Filter Rules")}</span>
            </h3>
            <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
              {t(
                "settings.rules.subtitle",
                "Automate incoming mail sorting, labels, forwarding, and flagging with server-side Sieve filters.",
              )}
            </p>
          </div>
          {headerActions}
        </div>
      ) : (
        headerActions && (
          <div className="flex flex-wrap items-center justify-end gap-2">
            {headerActions}
          </div>
        )
      )}

      {error && (
        <div className="p-3 bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border)] rounded-lg text-[var(--um-danger-text)] text-xs flex items-center gap-2">
          <AlertCircle className="w-4 h-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {success && (
        <div className="p-3 bg-[var(--um-success-fill)] border border-[var(--um-success-border)] rounded-lg text-[var(--um-color-success)] text-xs flex items-center gap-2">
          <CheckCircle2 className="w-4 h-4 shrink-0 text-[var(--um-success-text)]" />
          <span>{success}</span>
        </div>
      )}

      {loading ? (
        <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
          {t("common.loading", "Loading filter rules...")}
        </div>
      ) : (
        <div className="space-y-4">
          {rulesData?.rules?.forwarding?.enabled &&
            rulesData.rules.forwarding.target && (
              <div
                data-testid="rules-global-forwarding-banner"
                className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] px-3.5 py-2.5 text-xs"
              >
                <div className="flex items-center gap-2 text-[var(--um-ink)]">
                  <Forward className="w-4 h-4 shrink-0 text-[var(--um-ink-secondary)]" />
                  <span>
                    {t(
                      "settings.rules.global_forwarding_banner",
                      "Global auto-forwarding is active → {{target}}",
                      { target: rulesData.rules.forwarding.target },
                    )}
                  </span>
                </div>
                <Link
                  to="/workspace/settings?tab=forwarding"
                  className="font-medium text-[var(--um-ink)] underline underline-offset-4"
                >
                  {t("settings.rules.manage_forwarding", "Manage forwarding")}
                </Link>
              </div>
            )}

          {isLegacyReadOnly && (
            <div
              data-testid="legacy-sieve-banner"
              className="p-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] space-y-3"
            >
              <div className="flex items-start gap-2.5">
                <ShieldAlert className="w-4 h-4 text-[var(--um-ink-secondary)] mt-0.5 shrink-0" />
                <div className="space-y-1 flex-1">
                  <p className="text-xs font-semibold text-[var(--um-ink)]">
                    {t(
                      "settings.rules.legacy_title",
                      "Custom or legacy Sieve script is active (read-only)",
                    )}
                  </p>
                  <p className="text-xs text-[var(--um-ink-secondary)]">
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
                      className="text-xs font-medium text-[var(--um-ink)]"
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
                    className="h-auto p-0 text-xs underline text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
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
                    <pre className="mt-2 p-2.5 rounded-lg border border-[var(--um-border)] bg-[var(--um-ground)] text-[11px] font-mono overflow-x-auto max-h-40">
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
                  className="h-8 px-3 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold"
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
                  className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] text-xs font-medium"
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
              className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                  {t("settings.rules.create_rule", "Create New Rule")}
                </span>
                <div className="flex items-center gap-2 text-xs">
                  <span className="text-[var(--um-ink-secondary)]">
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
                    className="h-7 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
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
                      className="sm:col-span-3 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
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
                      <option value="always">
                        {t("settings.rules.header_always", "All messages")}
                      </option>
                    </select>

                    {cond.header !== "has_attachment" &&
                      cond.header !== "always" && (
                        <select
                          data-testid={`select-cond-match-${cIdx}`}
                          value={cond.match}
                          onChange={(e) =>
                            updateDraftCondition(cIdx, {
                              match: e.target.value as RuleMatchOperator,
                            })
                          }
                          className="sm:col-span-3 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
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
                                {t(
                                  "settings.rules.match_matches",
                                  "Matches (*)",
                                )}
                              </option>
                            </>
                          )}
                        </select>
                      )}

                    {cond.header !== "has_attachment" &&
                    cond.header !== "always" ? (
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
                        className="sm:col-span-5 h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
                      />
                    ) : (
                      <span className="sm:col-span-8 text-xs text-[var(--um-ink-secondary)] px-1">
                        {cond.header === "always"
                          ? t(
                              "settings.rules.always_hint",
                              "Matches every incoming message",
                            )
                          : t(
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
                        className="sm:col-span-1 h-7 w-7 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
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
                  className="h-auto p-0 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] underline"
                >
                  + {t("settings.rules.add_condition", "Add condition")}
                </Button>
              </div>

              {/* Multi-Action Builder */}
              <div className="space-y-2 pt-3 border-t border-[var(--um-border)]">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-semibold text-[var(--um-ink-emphasis)]">
                    {t("settings.rules.then_action", "Actions")}
                  </span>
                </div>

                {draftActions.map((act, aIdx) => (
                  <div
                    key={aIdx}
                    className="grid grid-cols-1 sm:grid-cols-12 gap-2 items-center"
                  >
                    <select
                      data-testid={`select-action-type-${aIdx}`}
                      value={act.type}
                      onChange={(e) =>
                        updateDraftAction(aIdx, {
                          type: e.target.value as DraftAction["type"],
                        })
                      }
                      className="sm:col-span-5 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
                    >
                      <option value="fileinto">
                        {t("settings.rules.action_fileinto", "Move to Folder")}
                      </option>
                      <option value="mark_read">
                        {t("settings.rules.action_mark_read", "Mark as read")}
                      </option>
                      <option value="star">
                        {t("settings.rules.action_star", "Star message")}
                      </option>
                      <option value="label">
                        {t("settings.rules.action_label", "Apply label")}
                      </option>
                      <option value="forward">
                        {t("settings.rules.action_forward", "Forward copy to")}
                      </option>
                      <option value="keep">
                        {t("settings.rules.action_keep", "Keep in Inbox")}
                      </option>
                      <option value="discard">
                        {t("settings.rules.action_discard", "Discard Message")}
                      </option>
                    </select>

                    {act.type === "fileinto" ? (
                      <select
                        data-testid={`select-action-folder-${aIdx}`}
                        value={act.folder || "INBOX"}
                        onChange={(e) =>
                          updateDraftAction(aIdx, { folder: e.target.value })
                        }
                        className="sm:col-span-6 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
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
                    ) : act.type === "label" ? (
                      labels.length > 0 ? (
                        <select
                          data-testid={`select-action-label-${aIdx}`}
                          value={act.keyword || labels[0]?.keyword || ""}
                          onChange={(e) =>
                            updateDraftAction(aIdx, { keyword: e.target.value })
                          }
                          className="sm:col-span-6 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
                        >
                          {labels.map((lbl) => (
                            <option key={lbl.id} value={lbl.keyword}>
                              {lbl.name}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <span className="sm:col-span-6 text-xs text-[var(--um-ink-secondary)] px-1">
                          {t(
                            "settings.rules.no_labels_hint",
                            "No labels available",
                          )}
                        </span>
                      )
                    ) : act.type === "forward" ? (
                      forwardingTargets.length > 0 ? (
                        <select
                          data-testid={`select-action-forward-${aIdx}`}
                          value={
                            act.target ||
                            forwardingTargets[0]?.target_email ||
                            ""
                          }
                          onChange={(e) =>
                            updateDraftAction(aIdx, { target: e.target.value })
                          }
                          className="sm:col-span-6 h-8 px-2 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)]"
                        >
                          {forwardingTargets.map((ft) => (
                            <option key={ft.id} value={ft.target_email}>
                              {ft.target_email}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <Link
                          to="/workspace/settings?tab=forwarding"
                          className="sm:col-span-6 text-xs text-[var(--um-ink)] underline underline-offset-4 px-1"
                        >
                          {t(
                            "settings.rules.no_verified_targets_hint",
                            "Verify a forwarding address first →",
                          )}
                        </Link>
                      )
                    ) : (
                      <span className="sm:col-span-6" />
                    )}

                    {draftActions.length > 1 && (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        onClick={() =>
                          setDraftActions((prev) =>
                            prev.filter((_, i) => i !== aIdx),
                          )
                        }
                        className="sm:col-span-1 h-7 w-7 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
                        aria-label={t("common.delete", "Delete")}
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </Button>
                    )}
                  </div>
                ))}

                <Button
                  data-testid="btn-add-action"
                  type="button"
                  variant="link"
                  size="sm"
                  onClick={() =>
                    setDraftActions((prev) => [...prev, { type: "mark_read" }])
                  }
                  className="h-auto p-0 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] underline"
                >
                  + {t("settings.rules.add_action", "Add action")}
                </Button>
              </div>

              {!draftActions.some((a) => a.type === "discard") && (
                <div className="flex flex-wrap items-center gap-4">
                  <label className="flex items-center gap-1.5 text-xs text-[var(--um-ink-emphasis)] cursor-pointer">
                    <Checkbox
                      checked={Boolean(draftRule.continue)}
                      onCheckedChange={(checked) =>
                        setDraftRule({
                          ...draftRule,
                          continue: checked === true,
                        })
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
              )}

              <div className="flex justify-end gap-2 pt-2">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => setShowNewForm(false)}
                  className="h-8 px-3 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                >
                  {t("common.cancel", "Cancel")}
                </Button>
                <Button
                  data-testid="btn-save-new-rule"
                  type="submit"
                  size="sm"
                  disabled={saving}
                  className="h-8 px-3 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold shadow-sm gap-1"
                >
                  <Save className="w-3.5 h-3.5" />
                  <span>{t("settings.rules.save_rule", "Save Rule")}</span>
                </Button>
              </div>
            </form>
          )}

          {/* Rules List */}
          {localRules.length === 0 ? (
            <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-6 py-10 text-center text-xs text-[var(--um-ink-muted)] shadow-[var(--um-shadow-card)]">
              {t(
                "settings.rules.empty",
                "No filter rules configured yet. Create a rule to automate sorting.",
              )}
            </div>
          ) : (
            <div className="divide-y divide-[var(--um-border)] overflow-hidden rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]">
              {localRules.map((rule, idx) => {
                const conds = rule.conditions || [
                  { header: rule.header, match: rule.match, value: rule.value },
                ];
                return (
                  <div
                    key={idx}
                    data-testid={`rule-row-${idx}`}
                    className={`px-4 py-3.5 flex items-center justify-between gap-3 ${
                      rule.disabled ? "opacity-60" : ""
                    }`}
                  >
                    <div className="space-y-1 flex-1 min-w-0">
                      <div className="text-xs font-medium text-[var(--um-ink)] flex items-center gap-1.5 flex-wrap">
                        <span className="px-1.5 py-0.5 rounded-md bg-[var(--um-surface-muted)] text-[11px] font-semibold">
                          {rule.match_type === "any" ? "OR" : "AND"}
                        </span>
                        {conds.map((c, ci) => (
                          <span
                            key={ci}
                            className="inline-flex items-center gap-1"
                          >
                            {ci > 0 && (
                              <span className="text-[var(--um-ink-secondary)]">
                                •
                              </span>
                            )}
                            <span className="font-semibold capitalize">
                              {c.header === "always"
                                ? t(
                                    "settings.rules.header_always",
                                    "All messages",
                                  )
                                : c.header}
                            </span>
                            {c.header !== "always" && (
                              <span className="text-[var(--um-ink-secondary)]">
                                {c.match}
                              </span>
                            )}
                            {c.header !== "has_attachment" &&
                              c.header !== "always" && (
                                <code className="px-1.5 py-0.5 bg-[var(--um-surface-muted)] rounded-md text-[var(--um-ink)]">
                                  &quot;{c.value}&quot;
                                </code>
                              )}
                          </span>
                        ))}
                      </div>

                      <div className="text-xs text-[var(--um-ink-secondary)] flex items-center gap-2 flex-wrap">
                        <span>→</span>
                        {rule.action === "fileinto" && (
                          <span className="text-[var(--um-ink)] font-medium">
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
                          <span className="text-[var(--um-danger-text)] font-medium">
                            {t("settings.rules.action_discard", "Discard")}
                          </span>
                        )}
                        {rule.mark_read && (
                          <span className="px-1.5 py-0.5 bg-[var(--um-surface-muted)] rounded-md text-[11px]">
                            {t("settings.rules.mark_read", "Mark read")}
                          </span>
                        )}
                        {rule.star && (
                          <span className="px-1.5 py-0.5 bg-[var(--um-surface-muted)] rounded-md text-[11px]">
                            {t("settings.rules.star", "Star")}
                          </span>
                        )}
                        {Array.from(
                          new Set([
                            ...(rule.forward_to ? [rule.forward_to] : []),
                            ...(rule.forward_targets || []),
                          ]),
                        ).map((ft) => (
                          <span
                            key={ft}
                            className="px-1.5 py-0.5 bg-[var(--um-surface-muted)] rounded-md text-[11px]"
                          >
                            → {ft}
                          </span>
                        ))}
                        {(rule.labels || []).map((slug) => (
                          <span
                            key={slug}
                            className="px-1.5 py-0.5 bg-[var(--um-surface-muted)] rounded-md text-[11px]"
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
                          className={`h-auto px-2 py-0.5 rounded-md text-[10px] font-semibold tracking-wider transition-colors ${
                            rule.disabled
                              ? "bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)]"
                              : "bg-[var(--um-success-fill)] text-[var(--um-success-text)]"
                          }`}
                          title={
                            rule.disabled
                              ? t("settings.rules.enable", "Enable")
                              : t("settings.rules.pause", "Pause")
                          }
                        >
                          {rule.disabled
                            ? t("status.disabled", "Disabled")
                            : t("status.active", "Active")}
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          disabled={idx === 0}
                          onClick={() => handleMoveRule(idx, -1)}
                          className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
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
                          className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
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
                          className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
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
