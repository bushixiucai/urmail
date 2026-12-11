import { useTranslation } from "react-i18next";

const GROUPS: Array<{ title: string; rows: Array<[string, string]> }> = [
  {
    title: "webmail_next.shortcut_group_move",
    rows: [
      ["j / k", "webmail_next.shortcut_move"],
      ["o / Enter", "webmail_next.shortcut_open"],
      ["g i", "webmail_next.shortcut_inbox"],
    ],
  },
  {
    title: "webmail_next.shortcut_group_act",
    rows: [
      ["x", "webmail_next.shortcut_check"],
      ["e", "webmail_next.shortcut_archive"],
      ["#", "webmail_next.shortcut_trash"],
      ["s", "webmail_next.shortcut_star"],
      ["Shift+I", "webmail_next.shortcut_read"],
      ["Shift+U", "webmail_next.shortcut_unread"],
    ],
  },
  {
    title: "webmail_next.shortcut_group_compose",
    rows: [
      ["c", "webmail_next.shortcut_compose"],
      ["r / a / f", "webmail_next.shortcut_reply"],
      ["⌘/Ctrl+Enter", "webmail_next.shortcut_send"],
      ["/", "webmail_next.shortcut_search"],
      ["⌘/Ctrl+K", "webmail_next.shortcut_command_palette"],
      ["?", "webmail_next.shortcut_help"],
    ],
  },
];

export function WebmailShortcutHelp({
  isOpen,
  onClose,
}: {
  isOpen: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  if (!isOpen) return null;
  return (
    <div
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/40 p-3"
      onMouseDown={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={t("webmail_next.shortcut_help_title")}
        data-testid="webmail-shortcut-help"
        className="w-[560px] max-w-full max-h-[88dvh] overflow-y-auto bg-[var(--um-surface)] border border-[var(--um-border-strong)] rounded-xl shadow-[var(--elev-dock)] p-5"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="flex items-center justify-between border-b border-[var(--um-border)] pb-3 mb-4">
          <h2 className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
            {t("webmail_next.shortcut_help_title")}
          </h2>
          <button
            type="button"
            data-testid="shortcut-help-close"
            onClick={onClose}
            className="rounded-md border border-[var(--um-border)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
          >
            Esc
          </button>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          {GROUPS.map((group) => (
            <section key={group.title}>
              <h3 className="text-[11px] font-medium tracking-[0.02em] text-[var(--um-ink-muted)] mb-2">
                {t(group.title)}
              </h3>
              <ul className="space-y-2">
                {group.rows.map(([keys, label]) => (
                  <li
                    key={keys}
                    className="flex items-center justify-between gap-2 text-xs"
                  >
                    <span className="rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--um-ink)]">
                      {keys}
                    </span>
                    <span className="text-[var(--um-ink-secondary)] text-right">
                      {t(label)}
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </div>
      </div>
    </div>
  );
}
