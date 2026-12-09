import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  getMailboxRules,
  saveMailboxRules,
  takeoverMailboxRules,
  listForwardingTargets,
  createForwardingTarget,
  verifyForwardingTarget,
  deleteForwardingTarget,
  type MailboxRulesView,
  type MailboxForwarding,
  type ForwardingTargetView,
} from "@/features/webmail/mailbox-api";
import {
  Forward,
  Save,
  CheckCircle2,
  AlertCircle,
  ShieldAlert,
  Plus,
  Trash2,
  ShieldCheck,
} from "lucide-react";
import { formatFullDate } from "../../lib/format-list-date";

export function ForwardingSection() {
  const { t, i18n } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [success, setSuccess] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [rulesView, setRulesView] = useState<MailboxRulesView | null>(null);
  const [targets, setTargets] = useState<ForwardingTargetView[]>([]);

  const [enabled, setEnabled] = useState(false);
  const [target, setTarget] = useState("");
  const [keepCopy, setKeepCopy] = useState(true);
  const [initialTarget, setInitialTarget] = useState("");

  // Verified target creation & verification state
  const [newTargetEmail, setNewTargetEmail] = useState("");
  const [addingTarget, setAddingTarget] = useState(false);
  const [verifyCodes, setVerifyCodes] = useState<Record<string, string>>({});
  const [verifyingEmail, setVerifyingEmail] = useState<string | null>(null);

  // Confirmation dialog modal state
  const [showConfirmModal, setShowConfirmModal] = useState(false);
  const [takingOver, setTakingOver] = useState(false);

  const loadData = async () => {
    try {
      setLoading(true);
      setError(null);
      const [res, fwdRes] = await Promise.all([
        getMailboxRules(),
        Promise.resolve(listForwardingTargets?.()).then(
          (r) => r ?? { targets: [] },
          () => ({ targets: [] }),
        ),
      ]);
      setRulesView(res);
      setTargets(fwdRes.targets || []);
      const fwd = res.rules?.forwarding;
      if (fwd) {
        setEnabled(fwd.enabled || false);
        setTarget(fwd.target || "");
        setKeepCopy(fwd.keep_copy ?? true);
        setInitialTarget(fwd.target || "");
      }
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg ||
          t(
            "settings.forwarding.err_fetch",
            "Failed to load forwarding configuration.",
          ),
      );
    } finally {
      setLoading(false);
    }
  };

  const isLegacyReadOnly = Boolean(
    rulesView?.state === "legacy_managesieve" ||
      rulesView?.legacy ||
      rulesView?.read_only,
  );
  const legacyForwarding = rulesView?.parsed_rules?.forwarding?.enabled
    ? rulesView.parsed_rules.forwarding
    : undefined;

  const handleLegacyTakeover = async () => {
    try {
      setTakingOver(true);
      setError(null);
      await takeoverMailboxRules({
        use_parsed: Boolean(
          rulesView?.legacy_script || rulesView?.legacy_source_preview,
        ),
        confirmed: true,
      });
      await loadData();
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

  useEffect(() => {
    loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleAddTarget = async (e: React.FormEvent) => {
    e.preventDefault();
    const email = newTargetEmail.trim();
    if (!email) return;
    try {
      setAddingTarget(true);
      setError(null);
      await createForwardingTarget(email);
      setNewTargetEmail("");
      const fwdRes = await listForwardingTargets().catch(() => ({
        targets: [],
      }));
      setTargets(fwdRes.targets || []);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.forwarding.err_add_target", "Failed to add target."),
      );
    } finally {
      setAddingTarget(false);
    }
  };

  const handleVerifyTarget = async (email: string) => {
    const code = (verifyCodes[email] || "").trim();
    if (!code) return;
    try {
      setVerifyingEmail(email);
      setError(null);
      await verifyForwardingTarget(email, code);
      const fwdRes = await listForwardingTargets().catch(() => ({
        targets: [],
      }));
      setTargets(fwdRes.targets || []);
      if (!target) {
        setTarget(email);
      }
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg ||
          t("settings.forwarding.err_verify", "Invalid verification code."),
      );
    } finally {
      setVerifyingEmail(null);
    }
  };

  const handleDeleteTarget = async (id: number) => {
    try {
      setError(null);
      await deleteForwardingTarget(id);
      const fwdRes = await listForwardingTargets().catch(() => ({
        targets: [],
      }));
      setTargets(fwdRes.targets || []);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.forwarding.err_delete", "Failed to delete target."),
      );
    }
  };

  const handlePreSave = (e: React.FormEvent) => {
    e.preventDefault();
    if (!rulesView) return;

    if (enabled && !target.trim()) {
      setError(
        t(
          "settings.forwarding.err_target_required",
          "Forwarding address cannot be empty.",
        ),
      );
      return;
    }

    // If forwarding is enabled and target is changed or newly set, require anti-hijack confirmation
    if (enabled && target.trim() !== initialTarget.trim()) {
      setShowConfirmModal(true);
      return;
    }

    void executeSave();
  };

  const executeSave = async () => {
    if (!rulesView) return;
    try {
      setSaving(true);
      setError(null);
      setSuccess(false);
      setShowConfirmModal(false);

      const updatedForwarding: MailboxForwarding = {
        enabled,
        target: target.trim(),
        keep_copy: keepCopy,
      };

      const res = await saveMailboxRules({
        rules: {
          ...rulesView.rules,
          forwarding: updatedForwarding,
        },
        confirmed: true,
        expected_version: rulesView.version,
      });

      setRulesView({
        ...rulesView,
        version: res.version,
        state: res.state,
      });
      setInitialTarget(target.trim());
      setSuccess(true);
      setTimeout(() => setSuccess(false), 3000);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg ||
          t(
            "settings.forwarding.err_save",
            "Failed to save forwarding configuration.",
          ),
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-6" data-testid="forwarding-section">
      <div className="border-b border-[var(--vellum-border)] pb-4">
        <h3 className="text-base font-semibold text-[var(--vellum-ink)] flex items-center gap-2">
          <Forward className="w-5 h-5 text-[var(--vellum-ink-secondary)]" />
          <span>{t("settings.forwarding.title", "Email Auto-Forwarding")}</span>
        </h3>
        <p className="text-xs text-[var(--vellum-ink-secondary)] mt-1">
          {t(
            "settings.forwarding.subtitle",
            "Automatically redirect inbound messages to a verified external email destination.",
          )}
        </p>
      </div>

      {loading ? (
        <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
          {t("common.loading", "Loading forwarding settings...")}
        </div>
      ) : (
        <div className="space-y-6 max-w-xl">
          {isLegacyReadOnly && (
            <div
              data-testid="legacy-forwarding-banner"
              className="p-4 rounded-xl border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] space-y-3"
            >
              <div className="flex items-start gap-2.5">
                <ShieldAlert className="w-4 h-4 text-[var(--vellum-ink-secondary)] mt-0.5 shrink-0" />
                <div className="space-y-1 flex-1">
                  <p className="text-xs font-semibold text-[var(--vellum-ink)]">
                    {t(
                      "settings.forwarding.legacy_title",
                      "Legacy Sieve forwarding script is active (read-only)",
                    )}
                  </p>
                  <p className="text-xs text-[var(--vellum-ink-secondary)]">
                    {t(
                      "settings.forwarding.legacy_desc",
                      "Import the legacy script into managed mode to edit or disable forwarding here.",
                    )}
                  </p>
                  {legacyForwarding?.target && (
                    <p
                      data-testid="legacy-forwarding-target"
                      className="text-xs font-medium text-[var(--vellum-ink)]"
                    >
                      {t(
                        "settings.forwarding.legacy_target",
                        "Current legacy forwarding target: {{target}}",
                        { target: legacyForwarding.target },
                      )}
                    </p>
                  )}
                </div>
              </div>
              <Button
                data-testid="btn-forwarding-takeover"
                type="button"
                size="sm"
                disabled={takingOver}
                onClick={handleLegacyTakeover}
                className="h-8 px-3 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold"
              >
                {t(
                  "settings.forwarding.takeover_btn",
                  "Import & take over",
                )}
              </Button>
            </div>
          )}

          {/* Verified Forwarding Destinations */}
          <div className="p-4 bg-[var(--vellum-ground)] border border-[var(--vellum-border)] rounded-xl space-y-3">
            <div>
              <h4 className="text-xs font-semibold text-[var(--vellum-ink)] flex items-center gap-1.5">
                <ShieldCheck className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
                <span>
                  {t(
                    "settings.forwarding.verified_targets_title",
                    "Verified Forwarding Addresses",
                  )}
                </span>
              </h4>
              <p className="text-xs text-[var(--vellum-ink-secondary)] mt-0.5">
                {t(
                  "settings.forwarding.verified_targets_desc",
                  "Add an external address and confirm the 6-digit verification code sent to it before enabling forwarding.",
                )}
              </p>
            </div>

            <form onSubmit={handleAddTarget} className="flex gap-2">
              <Input
                data-testid="input-new-forwarding-target"
                type="email"
                value={newTargetEmail}
                onChange={(e) => setNewTargetEmail(e.target.value)}
                placeholder={t(
                  "settings.forwarding.target_placeholder",
                  "backup@example.com",
                )}
                className="flex-1 h-8 px-3 text-xs border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
              />
              <Button
                data-testid="btn-add-forwarding-target"
                type="submit"
                size="sm"
                disabled={addingTarget || !newTargetEmail.trim()}
                className="px-3 h-8 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold gap-1"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{t("settings.forwarding.add_target", "Add")}</span>
              </Button>
            </form>

            {targets.length > 0 && (
              <div className="space-y-2 pt-1">
                {targets.map((item) => (
                  <div
                    key={item.id}
                    data-testid={`forwarding-target-${item.id}`}
                    className="p-2.5 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] space-y-2"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="text-xs font-medium text-[var(--vellum-ink)] truncate">
                            {item.target_email}
                          </span>
                          <span
                            className={`px-1.5 py-0.5 rounded text-[11px] font-medium ${
                              item.verified
                                ? "bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]"
                                : "bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]"
                            }`}
                          >
                            {item.verified
                              ? t(
                                  "settings.forwarding.verified_badge",
                                  "Verified",
                                )
                              : t(
                                  "settings.forwarding.pending_badge",
                                  "Pending",
                                )}
                          </span>
                        </div>
                        {(item.last_forwarded_at || item.last_error) && (
                          <div className="text-[11px] text-[var(--vellum-ink-secondary)] mt-0.5 flex flex-wrap gap-2">
                            {item.last_forwarded_at && (
                              <span>
                                {t(
                                  "settings.forwarding.last_ok",
                                  "Last forwarded",
                                )}
                                :{" "}
                                {formatFullDate(
                                  item.last_forwarded_at,
                                  i18n.language,
                                )}
                              </span>
                            )}
                            {item.last_error && (
                              <span className="text-[var(--vellum-danger-text)]">
                                {item.last_error}
                              </span>
                            )}
                          </div>
                        )}
                      </div>

                      <div className="flex items-center gap-1.5 shrink-0">
                        {item.verified && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => setTarget(item.target_email)}
                            className="h-auto px-2 py-1 text-[11px] font-normal border-[var(--vellum-border-strong)] hover:bg-[var(--vellum-ground)]"
                          >
                            {t("settings.forwarding.use_target", "Use")}
                          </Button>
                        )}
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          onClick={() => handleDeleteTarget(item.id)}
                          className="h-6 w-6 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-text)]"
                          aria-label={t("common.delete", "Delete")}
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </Button>
                      </div>
                    </div>

                    {!item.verified && (
                      <div className="flex items-center gap-2 pt-1">
                        <Input
                          type="text"
                          inputMode="numeric"
                          maxLength={6}
                          value={verifyCodes[item.target_email] || ""}
                          onChange={(e) =>
                            setVerifyCodes({
                              ...verifyCodes,
                              [item.target_email]: e.target.value,
                            })
                          }
                          placeholder={t(
                            "settings.forwarding.code_placeholder",
                            "6-digit code",
                          )}
                          className="w-32 h-7 px-2 text-xs border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] tabular-nums"
                        />
                        <Button
                          type="button"
                          size="sm"
                          disabled={verifyingEmail === item.target_email}
                          onClick={() => handleVerifyTarget(item.target_email)}
                          className="px-2.5 h-7 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold"
                        >
                          {t("settings.forwarding.verify_btn", "Verify")}
                        </Button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          <form onSubmit={handlePreSave} className="space-y-5">
            {error && (
              <div className="p-3 bg-[var(--vellum-danger-fill-soft)] border border-[var(--vellum-danger-border)] rounded-lg text-[var(--vellum-danger-text)] text-xs flex items-center gap-2">
                <AlertCircle className="w-4 h-4 shrink-0" />
                <span>{error}</span>
              </div>
            )}

            {success && (
              <div className="p-3 bg-[var(--vellum-success-fill)] border border-[var(--vellum-success-border)] rounded-lg text-[var(--vellum-color-success)] text-xs flex items-center gap-2">
                <CheckCircle2 className="w-4 h-4 shrink-0 text-[var(--vellum-success-text)]" />
                <span>
                  {t(
                    "settings.forwarding.saved_success",
                    "Forwarding settings updated successfully!",
                  )}
                </span>
              </div>
            )}

            {/* Master Toggle */}
            <div className="p-4 bg-[var(--vellum-ground)] border border-[var(--vellum-border)] rounded-xl flex items-center justify-between">
              <div>
                <span className="text-xs font-semibold text-[var(--vellum-ink)]">
                  {t(
                    "settings.forwarding.enable_toggle",
                    "Enable Automatic Forwarding",
                  )}
                </span>
                <p className="text-xs text-[var(--vellum-ink-secondary)] mt-0.5">
                  {enabled
                    ? t(
                        "settings.forwarding.status_active",
                        "Inbound messages will be redirected to destination.",
                      )
                    : t(
                        "settings.forwarding.status_inactive",
                        "Auto-forwarding is disabled.",
                      )}
                </p>
              </div>
              <label className="relative inline-flex items-center cursor-pointer">
                <input
                  data-testid="forwarding-switch"
                  type="checkbox"
                  checked={enabled}
                  onChange={(e) => setEnabled(e.target.checked)}
                  className="sr-only peer"
                />
                <div className="w-11 h-6 bg-[var(--vellum-border)] peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-gray-300 after:border after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:bg-[var(--vellum-cta)]" />
              </label>
            </div>

            <div
              className={`space-y-4 transition-opacity ${
                enabled ? "opacity-100" : "opacity-40 pointer-events-none"
              }`}
            >
              {/* Target Address */}
              <div>
                <label className="block text-xs font-semibold text-[var(--vellum-ink-emphasis)] mb-1">
                  {t(
                    "settings.forwarding.target_address",
                    "Forward Inbound Mail To",
                  )}
                </label>
                <Input
                  data-testid="input-forwarding-target"
                  type="email"
                  value={target}
                  onChange={(e) => setTarget(e.target.value)}
                  placeholder={t(
                    "settings.forwarding.forward_placeholder",
                    "colleague@example.com",
                  )}
                  className="h-9 px-3 text-xs border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)]"
                />
              </div>

              {/* Keep Copy Checkbox */}
              <div className="flex items-start gap-2 pt-1">
                <Checkbox
                  data-testid="checkbox-keep-copy"
                  id="keep-copy-checkbox"
                  checked={keepCopy}
                  onCheckedChange={(checked) => setKeepCopy(checked === true)}
                  className="mt-0.5"
                />
                <label
                  htmlFor="keep-copy-checkbox"
                  className="text-xs text-[var(--vellum-ink-emphasis)] cursor-pointer"
                >
                  <span className="font-semibold">
                    {t(
                      "settings.forwarding.keep_copy_label",
                      "Keep a copy in this mailbox",
                    )}
                  </span>
                  <p className="text-xs text-[var(--vellum-ink-secondary)] mt-0.5">
                    {t(
                      "settings.forwarding.keep_copy_desc",
                      "A copy will remain in your Inbox when mail is forwarded to the remote address.",
                    )}
                  </p>
                </label>
              </div>
            </div>

            <Button
              data-testid="btn-save-forwarding"
              type="submit"
              size="sm"
              disabled={saving}
              className="h-9 px-4 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)] text-xs font-semibold shadow-sm gap-1.5"
            >
              <Save className="w-3.5 h-3.5" />
              <span>
                {saving
                  ? t("common.saving", "Saving...")
                  : t("settings.forwarding.save_btn", "Save Forwarding Rule")}
              </span>
            </Button>
          </form>
          {/* Conditional Forwarding Rules Summary */}
          {(() => {
            const ruleForwards = Array.from(
              new Set(
                (rulesView?.rules?.rules || [])
                  .filter((r) => !r.disabled)
                  .flatMap((r) => [
                    ...(r.forward_to ? [r.forward_to] : []),
                    ...(r.forward_targets || []),
                  ]),
              ),
            );
            if (ruleForwards.length === 0) return null;
            return (
              <div
                data-testid="forwarding-conditional-rules-summary"
                className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-4 py-3 text-xs"
              >
                <div className="space-y-0.5">
                  <p className="font-semibold text-[var(--vellum-ink)]">
                    {t(
                      "settings.forwarding.conditional_rules_title",
                      "Conditional forwarding in Sieve rules",
                    )}
                  </p>
                  <p className="text-[var(--vellum-ink-secondary)]">
                    {ruleForwards.join(", ")}
                  </p>
                </div>
                <Link
                  to="/workspace/settings?tab=rules"
                  className="font-medium text-primary hover:underline"
                >
                  {t("settings.forwarding.manage_rules", "Manage Sieve rules")}
                </Link>
              </div>
            );
          })()}
        </div>
      )}

      {/* Anti-hijack Safety Confirmation Modal */}
      {showConfirmModal && (
        <div
          data-testid="forwarding-confirm-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 backdrop-blur-xs p-4"
        >
          <div className="bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-xl max-w-md w-full p-5 space-y-4 shadow-xl">
            <div className="flex items-center gap-2 text-[var(--vellum-color-danger)]">
              <ShieldAlert className="w-5 h-5" />
              <h4 className="text-sm font-bold text-[var(--vellum-ink)]">
                {t(
                  "settings.forwarding.security_alert_title",
                  "Security Confirmation",
                )}
              </h4>
            </div>

            <p className="text-xs text-[var(--vellum-ink-secondary)] leading-relaxed">
              {t(
                "settings.forwarding.security_alert_text",
                "All inbound messages will be automatically forwarded to the specified destination ({{target}}). Please confirm that this address is fully trusted and authorized by you.",
                { target },
              )}
            </p>

            <div className="flex justify-end gap-2 pt-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setShowConfirmModal(false)}
                className="h-8 px-3 text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] border-[var(--vellum-border)]"
              >
                {t("common.cancel", "Cancel")}
              </Button>
              <Button
                data-testid="btn-confirm-forwarding-hijack"
                type="button"
                variant="destructive"
                size="sm"
                onClick={() => void executeSave()}
                className="h-8 px-3 text-xs bg-[var(--vellum-danger-strong)] text-white font-semibold shadow-sm hover:bg-[var(--vellum-danger-strong-hover)]"
              >
                {t(
                  "settings.forwarding.confirm_btn",
                  "I Trust This Address & Enable",
                )}
              </Button>
            </div>
          </div>
          {/* Conditional Forwarding Rules Summary */}
          {(() => {
            const ruleForwards = Array.from(
              new Set(
                (rulesView?.rules?.rules || [])
                  .filter((r) => !r.disabled)
                  .flatMap((r) => [
                    ...(r.forward_to ? [r.forward_to] : []),
                    ...(r.forward_targets || []),
                  ]),
              ),
            );
            if (ruleForwards.length === 0) return null;
            return (
              <div
                data-testid="forwarding-conditional-rules-summary"
                className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-4 py-3 text-xs"
              >
                <div className="space-y-0.5">
                  <p className="font-semibold text-[var(--vellum-ink)]">
                    {t(
                      "settings.forwarding.conditional_rules_title",
                      "Conditional forwarding in Sieve rules",
                    )}
                  </p>
                  <p className="text-[var(--vellum-ink-secondary)]">
                    {ruleForwards.join(", ")}
                  </p>
                </div>
                <Link
                  to="/workspace/settings?tab=rules"
                  className="font-medium text-primary hover:underline"
                >
                  {t("settings.forwarding.manage_rules", "Manage Sieve rules")}
                </Link>
              </div>
            );
          })()}
        </div>
      )}
    </div>
  );
}
