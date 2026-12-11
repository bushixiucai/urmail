import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  listMailboxIdentities,
  getMailboxSettings,
  saveMailboxSettings,
  type MailboxIdentity,
  type MailboxIdentityProfile,
  type MailboxSettingsView,
} from "@/features/webmail/mailbox-api";
import { sanitizeHtmlMail } from "@/features/webmail/sanitize-html-mail";
import {
  Users,
  PenTool,
  Save,
  CheckCircle2,
  AlertCircle,
  Eye,
  Type,
  Code,
  Bold,
  Italic,
  Link as LinkIcon,
} from "lucide-react";

export interface IdentitiesSignaturesSectionProps {
  hideHeader?: boolean;
}

export function IdentitiesSignaturesSection({
  hideHeader = false,
}: IdentitiesSignaturesSectionProps = {}) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [success, setSuccess] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [settings, setSettings] = useState<MailboxSettingsView | null>(null);
  const [identities, setIdentities] = useState<MailboxIdentity[]>([]);
  const [currentAddress, setCurrentAddress] = useState<string>("");

  // Editor states
  const [displayName, setDisplayName] = useState("");
  const [replyTo, setReplyTo] = useState("");
  const [autoBcc, setAutoBcc] = useState("");
  const [signatureText, setSignatureText] = useState("");
  const [signatureHtml, setSignatureHtml] = useState("");
  const [editorMode, setEditorMode] = useState<"visual" | "html">("visual");

  const loadData = async () => {
    try {
      setLoading(true);
      setError(null);
      const [identitiesRes, settingsRes] = await Promise.all([
        listMailboxIdentities(),
        getMailboxSettings(),
      ]);

      setIdentities(identitiesRes.identities || []);
      setSettings(settingsRes);

      // Default to primary or settings address
      const primary =
        identitiesRes.identities.find((id) => id.primary)?.address ||
        settingsRes.address ||
        identitiesRes.identities[0]?.address ||
        "";
      setCurrentAddress(primary);

      // Sync form with initial identity
      syncProfileForAddress(primary, settingsRes);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.identities.err_fetch", "Failed to load identities."),
      );
    } finally {
      setLoading(false);
    }
  };

  const syncProfileForAddress = (
    addr: string,
    currentSettings: MailboxSettingsView | null,
  ) => {
    if (!currentSettings) return;
    const profile = currentSettings.identity_profiles?.[addr];
    if (profile) {
      setDisplayName(profile.display_name || "");
      setReplyTo(profile.reply_to || "");
      setAutoBcc(profile.auto_bcc || "");
      setSignatureText(profile.signature_text || "");
      setSignatureHtml(profile.signature_html || "");
    } else {
      // Default to top-level
      setDisplayName(currentSettings.display_name || "");
      setReplyTo(currentSettings.preferences?.reply_to_address || "");
      setAutoBcc(currentSettings.preferences?.auto_bcc_address || "");
      setSignatureText(currentSettings.signature_text || "");
      setSignatureHtml(currentSettings.signature_html || "");
    }
  };

  useEffect(() => {
    loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleSelectIdentity = (addr: string) => {
    // Save draft of current identity before switching
    if (settings && currentAddress) {
      const updatedProfiles: Record<string, MailboxIdentityProfile> = {
        ...(settings.identity_profiles || {}),
        [currentAddress]: {
          display_name: displayName,
          reply_to: replyTo.trim() || undefined,
          auto_bcc: autoBcc.trim() || undefined,
          signature_text: signatureText,
          signature_html: signatureHtml,
        },
      };
      setSettings({
        ...settings,
        identity_profiles: updatedProfiles,
      });
    }

    setCurrentAddress(addr);
    syncProfileForAddress(addr, settings);
  };

  const handleFormatText = (prefix: string, suffix: string) => {
    if (editorMode === "visual") {
      setSignatureHtml((prev) => `${prev}${prefix}${suffix}`);
    } else {
      setSignatureHtml((prev) => `${prev}${prefix}${suffix}`);
    }
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!settings) return;

    try {
      setSaving(true);
      setError(null);
      setSuccess(false);

      const updatedProfiles: Record<string, MailboxIdentityProfile> = {
        ...(settings.identity_profiles || {}),
        [currentAddress]: {
          display_name: displayName,
          reply_to: replyTo.trim() || undefined,
          auto_bcc: autoBcc.trim() || undefined,
          signature_text: signatureText,
          signature_html: signatureHtml,
        },
      };

      const res = await saveMailboxSettings({
        identity_profiles: updatedProfiles,
        display_name:
          currentAddress === settings.address
            ? displayName
            : settings.display_name,
        signature_text:
          currentAddress === settings.address
            ? signatureText
            : settings.signature_text,
        signature_html:
          currentAddress === settings.address
            ? signatureHtml
            : settings.signature_html,
        preferences: settings.preferences,
        expected_version: settings.version,
      });

      setSettings({
        ...settings,
        version: res.version,
        identity_profiles: updatedProfiles,
      });
      setSuccess(true);
      setTimeout(() => setSuccess(false), 3000);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.identities.err_save", "Failed to save settings."),
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-6" data-testid="identities-signatures-section">
      {!hideHeader && (
        <div className="border-b border-[var(--um-border)] pb-4">
          <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
            <PenTool className="w-5 h-5 text-[var(--um-ink-secondary)]" />
            <span>
              {t("settings.identities.title", "Identities & Signatures")}
            </span>
          </h3>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
            {t(
              "settings.identities.subtitle",
              "Configure display names, aliases, and tailored HTML/text signatures for each sending address.",
            )}
          </p>
        </div>
      )}

      {loading ? (
        <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
          {t("common.loading", "Loading identities...")}
        </div>
      ) : (
        <form onSubmit={handleSave} className="space-y-5">
          {error && (
            <div className="p-3 bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border)] rounded-lg text-[var(--um-danger-text)] text-xs flex items-center gap-2">
              <AlertCircle className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {success && (
            <div className="p-3 bg-[var(--um-success-fill)] border border-[var(--um-success-border)] rounded-lg text-[var(--um-color-success)] text-xs flex items-center gap-2">
              <CheckCircle2 className="w-4 h-4 shrink-0 text-[var(--um-success-text)]" />
              <span>
                {t(
                  "settings.identities.saved_success",
                  "Signature and identity saved successfully!",
                )}
              </span>
            </div>
          )}

          <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 space-y-5">
            {/* Identity Address Dropdown */}
            <div>
              <label className="text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1 flex items-center gap-1.5">
                <Users className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
                <span>
                  {t("settings.identities.select_identity", "Sending Identity")}
                </span>
              </label>
              <Select
                value={currentAddress}
                onValueChange={handleSelectIdentity}
              >
                <SelectTrigger
                  data-testid="select-identity"
                  className="h-9 w-full max-w-sm rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {identities.map((id) => (
                    <SelectItem key={id.address} value={id.address}>
                      {id.address}
                      {id.primary ? ` (${t("common.primary", "Primary")})` : ""}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            {/* Display Name */}
            <div>
              <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
                {t("settings.identities.display_name", "Display Name")}
              </label>
              <Input
                data-testid="input-display-name"
                type="text"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                placeholder={t("webmail_next.settings.identities.name_ph")}
                className="max-w-sm h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
                  {t("settings.identities.reply_to", "Reply-To Address")}
                </label>
                <Input
                  data-testid="input-identity-reply-to"
                  type="email"
                  value={replyTo}
                  onChange={(e) => setReplyTo(e.target.value)}
                  placeholder={t(
                    "settings.identities.reply_to_placeholder",
                    "Optional Reply-To address",
                  )}
                  className="h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
                />
              </div>

              <div>
                <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
                  {t("settings.identities.auto_bcc", "Auto-BCC Address")}
                </label>
                <Input
                  data-testid="input-identity-auto-bcc"
                  type="email"
                  value={autoBcc}
                  onChange={(e) => setAutoBcc(e.target.value)}
                  placeholder={t(
                    "settings.identities.auto_bcc_placeholder",
                    "Optional Auto-BCC address",
                  )}
                  className="h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
                />
              </div>
            </div>

            {/* Signature Editor */}
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <label className="text-xs font-semibold text-[var(--um-ink-emphasis)]">
                  {t("settings.identities.signature_editor", "Email Signature")}
                </label>

                {/* Editor Tabs: Visual / HTML Source */}
                <div className="flex items-center gap-1 text-xs bg-[var(--um-surface-muted)] p-0.5 rounded-lg">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setEditorMode("visual")}
                    className={`h-auto px-2 py-0.5 text-xs rounded-md transition-colors ${
                      editorMode === "visual"
                        ? "bg-[var(--um-surface)] text-[var(--um-ink)] font-semibold shadow-xs hover:bg-[var(--um-surface)]"
                        : "font-normal text-[var(--um-ink-secondary)] hover:bg-transparent hover:text-[var(--um-ink)]"
                    }`}
                  >
                    <Type className="w-3 h-3 inline mr-1" />
                    {t("settings.identities.mode_visual", "Visual / Plain")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setEditorMode("html")}
                    className={`h-auto px-2 py-0.5 text-xs rounded-md transition-colors ${
                      editorMode === "html"
                        ? "bg-[var(--um-surface)] text-[var(--um-ink)] font-semibold shadow-xs hover:bg-[var(--um-surface)]"
                        : "font-normal text-[var(--um-ink-secondary)] hover:bg-transparent hover:text-[var(--um-ink)]"
                    }`}
                  >
                    <Code className="w-3 h-3 inline mr-1" />
                    {t("settings.identities.mode_html", "HTML Code")}
                  </Button>
                </div>
              </div>

              {/* Quick formatting toolbar */}
              <div className="flex items-center gap-1 p-1 bg-[var(--um-surface-muted)] border border-[var(--um-border)] rounded-t-lg text-xs">
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  onClick={() => handleFormatText("<b>", "</b>")}
                  className="h-6 w-6 p-1 hover:bg-[var(--um-border)] text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                  title={t("webmail_next.settings.identities.bold")}
                >
                  <Bold className="w-3.5 h-3.5" />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  onClick={() => handleFormatText("<i>", "</i>")}
                  className="h-6 w-6 p-1 hover:bg-[var(--um-border)] text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                  title={t("webmail_next.settings.identities.italic")}
                >
                  <Italic className="w-3.5 h-3.5" />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  onClick={() =>
                    handleFormatText('<a href="https://">', "</a>")
                  }
                  className="h-6 w-6 p-1 hover:bg-[var(--um-border)] text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                  title={t("webmail_next.settings.identities.insert_link")}
                >
                  <LinkIcon className="w-3.5 h-3.5" />
                </Button>
              </div>

              {editorMode === "visual" ? (
                <div className="space-y-3">
                  <textarea
                    data-testid="textarea-signature-html"
                    value={signatureHtml}
                    onChange={(e) => {
                      setSignatureHtml(e.target.value);
                      setSignatureText(e.target.value.replace(/<[^>]+>/g, ""));
                    }}
                    rows={4}
                    placeholder={t(
                      "settings.identities.signature_placeholder",
                      "Best regards,\nAlex Example\nEmail: alex@example.com",
                    )}
                    className="w-full p-3 text-xs rounded-b-lg border border-t-0 border-[var(--um-border-strong)] bg-[var(--um-ground)] focus:outline-none focus:border-[var(--brand-primary)] font-sans"
                  />
                </div>
              ) : (
                <textarea
                  data-testid="textarea-signature-html-raw"
                  value={signatureHtml}
                  onChange={(e) => setSignatureHtml(e.target.value)}
                  rows={5}
                  className="w-full p-3 text-xs rounded-b-lg border border-t-0 border-[var(--um-border-strong)] bg-[var(--um-ground)] font-mono text-[var(--um-ink)] focus:outline-none focus:border-[var(--brand-primary)]"
                />
              )}
            </div>
          </div>

          {/* Live Signature Bottom Preview Box */}
          <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 space-y-3">
            <div className="flex items-center gap-1.5 text-xs font-semibold text-[var(--um-ink-emphasis)]">
              <Eye className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
              <span>
                {t(
                  "settings.identities.live_preview",
                  "Live Email Signature Preview",
                )}
              </span>
            </div>
            <div className="rounded-lg bg-[var(--um-ground)] p-3 text-xs">
              <div className="text-[var(--um-ink-secondary)] select-none text-xs mb-2">
                ---{" "}
                {t(
                  "settings.identities.email_content_placeholder",
                  "Simulated email body content...",
                )}{" "}
                ---
              </div>
              <div className="text-[var(--um-ink-secondary)] text-xs mb-1.5 select-none">
                --{" "}
              </div>
              {signatureHtml ? (
                <iframe
                  data-testid="signature-rendered-preview"
                  title={t(
                    "settings.identities.live_preview",
                    "Live Email Signature Preview",
                  )}
                  sandbox=""
                  referrerPolicy="no-referrer"
                  className="w-full min-h-[120px] border-0 bg-transparent"
                  srcDoc={sanitizeHtmlMail(signatureHtml, {
                    allowRemoteImages: true,
                  })}
                />
              ) : (
                <div className="text-xs text-[var(--um-ink-secondary)] italic">
                  {t(
                    "settings.identities.no_signature",
                    "No signature configured for this identity.",
                  )}
                </div>
              )}
            </div>
          </div>

          {/* Submit */}
          <Button
            data-testid="btn-save-identity"
            type="submit"
            size="sm"
            disabled={saving}
            className="h-9 px-4 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold shadow-sm gap-1.5"
          >
            <Save className="w-3.5 h-3.5" />
            <span>
              {saving
                ? t("common.saving", "Saving...")
                : t("settings.identities.save_btn", "Save Signature")}
            </span>
          </Button>
        </form>
      )}
    </div>
  );
}
