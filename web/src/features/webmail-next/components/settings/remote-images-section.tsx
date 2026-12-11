import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  getMailboxSettings,
  saveMailboxSettings,
  listSenderRules,
  addSenderRule,
  deleteSenderRule,
  type MailboxSettingsView,
  type SenderRule,
} from "@/features/webmail/mailbox-api";
import {
  useWebmailPreferences,
  type UndoSendDelay,
} from "../../use-webmail-preferences";
import {
  ShieldAlert,
  ShieldCheck,
  CheckCircle2,
  AlertCircle,
  Loader2,
  RefreshCw,
  Plus,
  Trash2,
} from "lucide-react";

export const REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT =
  "urmail.webmail.remote-images-preference-changed";

interface RemoteImagesSectionProps {
  onPreferenceChanged?: (allowAll: boolean) => void;
  hideHeader?: boolean;
}

export function RemoteImagesSection({
  onPreferenceChanged,
  hideHeader = false,
}: RemoteImagesSectionProps) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [success, setSuccess] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [isConflict, setIsConflict] = useState(false);

  const [settings, setSettings] = useState<MailboxSettingsView | null>(null);
  const [senderRules, setSenderRules] = useState<SenderRule[]>([]);
  const [ruleValue, setRuleValue] = useState("");
  const [ruleList, setRuleList] = useState<"allow" | "deny">("allow");
  const [savingSenderRule, setSavingSenderRule] = useState(false);
  const { undoSendDelay, setUndoSendDelay } = useWebmailPreferences();

  const loadSettings = async () => {
    try {
      setLoading(true);
      setError(null);
      setIsConflict(false);
      const [data, sendersRes] = await Promise.all([
        getMailboxSettings(),
        Promise.resolve(listSenderRules?.()).then(
          (r) => r ?? { rules: [] },
          () => ({ rules: [] }),
        ),
      ]);
      setSettings(data);
      setSenderRules(sendersRes.rules || []);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.privacy.fetch_error", "Failed to load settings."),
      );
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadSettings();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Fail-closed interpretation: true only if explicitly boolean true
  const isEnabled = settings?.preferences?.allow_all_remote_images === true;

  const handleToggle = async () => {
    if (!settings || saving || loading) return;

    const targetValue = !isEnabled;

    try {
      setSaving(true);
      setError(null);
      setIsConflict(false);
      setSuccess(false);

      // Preserve entire preferences map and other DTO fields faithfully
      const updatedPreferences = {
        ...(settings.preferences || {}),
        allow_all_remote_images: targetValue,
      };

      const res = await saveMailboxSettings({
        display_name: settings.display_name,
        identity_profiles: settings.identity_profiles,
        signature_text: settings.signature_text,
        signature_html: settings.signature_html,
        preferences: updatedPreferences,
        expected_version: settings.version,
      });

      // Update local state with new version and preferences
      const nextSettings: MailboxSettingsView = {
        ...settings,
        version: res.version,
        preferences: updatedPreferences,
      };
      setSettings(nextSettings);
      setSuccess(true);

      onPreferenceChanged?.(targetValue);
      if (typeof window !== "undefined") {
        window.dispatchEvent(
          new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
            detail: { allowAll: targetValue },
          }),
        );
      }

      setTimeout(() => setSuccess(false), 3000);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      const isVersionConflict =
        msg.includes("409") ||
        msg.includes("MAILBOX_SETTINGS_VERSION_CONFLICT") ||
        msg.toLowerCase().includes("conflict");

      if (isVersionConflict) {
        setIsConflict(true);
        setError(
          t(
            "settings.privacy.conflict_error",
            "Settings were modified by another client. Refreshed to latest state. Please verify and retry.",
          ),
        );
        // Refresh to latest snapshot without blind replay
        try {
          const fresh = await getMailboxSettings();
          setSettings(fresh);
        } catch {
          // ignore refetch failure
        }
      } else {
        // Network timeout / unknown outcome: reconcile with GET
        setError(
          msg ||
            t(
              "settings.privacy.save_error",
              "Failed to save privacy settings.",
            ),
        );
        try {
          const fresh = await getMailboxSettings();
          setSettings(fresh);
        } catch {
          // ignore refetch failure
        }
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-6" data-testid="remote-images-section">
      {!hideHeader && (
        <div className="border-b border-[var(--um-border)] pb-4">
          <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
            <ShieldCheck className="w-5 h-5 text-[var(--um-ink-secondary)]" />
            <span>
              {t("settings.privacy.title", "Privacy & Remote Content")}
            </span>
          </h3>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
            {t(
              "settings.privacy.subtitle",
              "Manage loading policies for external images and remote tracking content.",
            )}
          </p>
        </div>
      )}

      {/* Privacy Warning Banner */}
      <div
        data-testid="privacy-warning-banner"
        className="p-4 bg-[var(--um-warning-fill-soft)] border border-[var(--um-warning-border)] rounded-xl flex items-start gap-3 text-xs text-[var(--um-warning-text)]"
      >
        <ShieldAlert className="w-5 h-5 text-[var(--um-color-warning)] shrink-0 mt-0.5" />
        <div className="space-y-1">
          <h4 className="font-semibold text-[var(--um-warning-text-deep)]">
            {t("settings.privacy.warning_title", "Privacy Advisory")}
          </h4>
          <p className="leading-relaxed">
            {t(
              "settings.privacy.remote_images_warning",
              "Requesting remote images discloses your email open time, IP address, ISP, and device client metadata to the sender or third parties, which can be used to track reads.",
            )}
          </p>
        </div>
      </div>

      {/* Main Switch Card */}
      <div className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-3">
        <div className="flex items-center justify-between gap-4">
          <div className="flex-1 space-y-1">
            <span
              id="remote-images-switch-label"
              className="text-sm font-semibold text-[var(--um-ink)] block"
            >
              {t(
                "settings.privacy.remote_images_title",
                "Automatically load remote images for all messages",
              )}
            </span>
            <p className="text-xs text-[var(--um-ink-secondary)] leading-relaxed">
              {t(
                "settings.privacy.remote_images_desc",
                "When enabled, remote images in opened emails will be loaded automatically. When disabled, you can manually load images per message.",
              )}
            </p>
          </div>

          {/* Accessible Switch */}
          <Button
            data-testid="switch-allow-remote-images"
            type="button"
            variant="ghost"
            role="switch"
            aria-checked={isEnabled}
            aria-labelledby="remote-images-switch-label"
            disabled={loading || saving}
            onClick={handleToggle}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                handleToggle();
              }
            }}
            className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full border-2 border-transparent p-0 transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-[var(--brand-primary)] focus:ring-offset-2 ${
              loading || saving ? "opacity-50 cursor-not-allowed" : ""
            } ${
              isEnabled
                ? "bg-[var(--um-cta)] hover:bg-[var(--um-cta)]"
                : "bg-[var(--um-border-strong)] hover:bg-[var(--um-border-strong)]"
            }`}
          >
            <span
              className={`pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-md ring-0 transition duration-200 ease-in-out ${
                isEnabled ? "translate-x-5" : "translate-x-0"
              }`}
            />
          </Button>
        </div>

        {/* State feedback indicators */}
        {saving && (
          <div
            data-testid="privacy-status-saving"
            className="flex items-center gap-1.5 text-xs text-[var(--um-ink-secondary)] pt-1"
          >
            <Loader2 className="w-3.5 h-3.5 animate-spin" />
            <span>{t("settings.privacy.saving", "Saving settings...")}</span>
          </div>
        )}

        {success && (
          <div
            data-testid="privacy-status-success"
            className="flex items-center gap-1.5 text-xs text-[var(--um-success-text)] pt-1"
          >
            <CheckCircle2 className="w-3.5 h-3.5" />
            <span>{t("settings.privacy.saved", "Settings saved")}</span>
          </div>
        )}

        {isConflict && (
          <div
            data-testid="privacy-status-conflict"
            className="flex items-center gap-1.5 text-xs text-[var(--um-color-danger)] pt-1"
          >
            <RefreshCw className="w-3.5 h-3.5" />
            <span>{error}</span>
          </div>
        )}

        {error && !isConflict && (
          <div
            data-testid="privacy-status-error"
            className="flex items-center gap-1.5 text-xs text-[var(--um-color-danger)] pt-1"
          >
            <AlertCircle className="w-3.5 h-3.5" />
            <span>{error}</span>
          </div>
        )}
      </div>

      {/* Undo Send Window */}
      <div className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl flex items-center justify-between gap-4">
        <div>
          <span className="text-sm font-semibold text-[var(--um-ink)] block">
            {t("settings.privacy.undo_send_title", "Undo Send Delay")}
          </span>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-0.5">
            {t(
              "settings.privacy.undo_send_desc",
              "Hold outbound messages briefly so you can cancel before delivery.",
            )}
          </p>
        </div>
        <select
          data-testid="select-undo-send-delay"
          value={undoSendDelay}
          onChange={(e) =>
            setUndoSendDelay(Number(e.target.value) as UndoSendDelay)
          }
          className="h-9 px-2.5 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] tabular-nums focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
        >
          <option value={0}>{t("settings.privacy.undo_off", "Off")}</option>
          <option value={5}>5 s</option>
          <option value={10}>10 s</option>
          <option value={30}>30 s</option>
        </select>
      </div>

      {/* Sender Allow / Block Rules */}
      <div className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-3">
        <div>
          <h4 className="text-sm font-semibold text-[var(--um-ink)]">
            {t(
              "settings.privacy.sender_rules_title",
              "Spam Allow & Block List",
            )}
          </h4>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-0.5">
            {t(
              "settings.privacy.sender_rules_desc",
              "Enter an email address (user@domain.com) or domain (domain.com) to always allow or block.",
            )}
          </p>
        </div>

        <form
          onSubmit={async (e) => {
            e.preventDefault();
            const val = ruleValue.trim().toLowerCase();
            if (!val) return;
            try {
              setSavingSenderRule(true);
              setError(null);
              await addSenderRule(
                val.includes("@")
                  ? { address: val, list: ruleList }
                  : { domain: val, list: ruleList },
              );
              setRuleValue("");
              const refreshed = await listSenderRules().catch(() => ({
                rules: [],
              }));
              setSenderRules(refreshed.rules || []);
            } catch (err: unknown) {
              setError(err instanceof Error ? err.message : String(err));
            } finally {
              setSavingSenderRule(false);
            }
          }}
          className="flex flex-wrap gap-2"
        >
          <Input
            data-testid="input-sender-rule"
            type="text"
            value={ruleValue}
            onChange={(e) => setRuleValue(e.target.value)}
            placeholder={t(
              "settings.privacy.sender_rule_placeholder",
              "sender@example.com or example.com",
            )}
            className="flex-1 min-w-[180px] h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
          />
          <select
            value={ruleList}
            onChange={(e) => setRuleList(e.target.value as "allow" | "deny")}
            className="h-9 px-2.5 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
          >
            <option value="allow">
              {t("settings.privacy.rule_allow", "Allow")}
            </option>
            <option value="deny">
              {t("settings.privacy.rule_deny", "Block")}
            </option>
          </select>
          <Button
            type="submit"
            size="sm"
            disabled={savingSenderRule || !ruleValue.trim()}
            className="px-3 h-9 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold gap-1"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>{t("settings.privacy.add_rule", "Add")}</span>
          </Button>
        </form>

        {senderRules.length > 0 && (
          <div className="divide-y divide-[var(--um-border)] border-t border-[var(--um-border)]">
            {senderRules.map((rule, i) => {
              const target = rule.address || rule.domain;
              return (
                <div
                  key={`${rule.scope}-${rule.list}-${target}-${i}`}
                  className="flex items-center justify-between gap-2 py-2.5 text-xs"
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`px-1.5 py-0.5 rounded-md text-[11px] font-medium ${
                        rule.list === "allow"
                          ? "bg-[var(--um-success-fill)] text-[var(--um-success-text)]"
                          : "bg-[var(--um-danger-fill-soft)] text-[var(--um-danger-text)]"
                      }`}
                    >
                      {rule.list === "allow"
                        ? t("settings.privacy.rule_allow", "Allow")
                        : t("settings.privacy.rule_deny", "Block")}
                    </span>
                    <span className="truncate font-mono">{target}</span>
                  </div>
                  {rule.scope === "mailbox" && (
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      onClick={async () => {
                        await deleteSenderRule({
                          ...(rule.address
                            ? { address: rule.address }
                            : { domain: rule.domain }),
                          list: rule.list,
                        });
                        const refreshed = await listSenderRules().catch(() => ({
                          rules: [],
                        }));
                        setSenderRules(refreshed.rules || []);
                      }}
                      className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
                      aria-label={t("common.delete", "Delete")}
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </Button>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
