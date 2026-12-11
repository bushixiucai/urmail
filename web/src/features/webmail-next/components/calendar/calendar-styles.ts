/**
 * Vellum Editorial class recipes for the calendar surface.
 *
 * Everything resolves to `--um-*` tokens. Calendar colors are user data, so
 * they are only applied as a 2px accent bar and a mixed-in soft fill — never
 * as a saturated block.
 */

/** Soft event fill: the calendar color diluted into the paper surface. */
export function eventSoftBackground(color: string): string {
  return `color-mix(in srgb, ${color} 14%, var(--um-surface))`;
}

/** Slightly stronger fill for hover / selected state. */
export function eventSoftBackgroundStrong(color: string): string {
  return `color-mix(in srgb, ${color} 22%, var(--um-surface))`;
}

/** Ghost toolbar button (icon or text) on canvas ground. */
export const calGhostBtn =
  "h-8 rounded-lg border border-transparent bg-transparent px-2.5 text-xs font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:ring-[var(--brand-primary)]";

/** Secondary (hairline-strong, paper) toolbar button. */
export const calSecondaryBtn =
  "h-8 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] px-2.5 text-xs font-medium text-[var(--um-ink)] shadow-none hover:bg-[var(--um-surface-muted)] hover:text-[var(--um-ink)] focus-visible:ring-[var(--brand-primary)]";

/** Primary: solid ink. */
export const calPrimaryBtn =
  "h-8 rounded-lg bg-[var(--um-cta)] px-3 text-xs font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] focus-visible:ring-[var(--brand-primary)]";

/** Segmented pill group (view switcher, week start). */
export const calSegGroup =
  "inline-flex items-center gap-0.5 rounded-full border border-[var(--um-border)] bg-[var(--um-surface-muted)] p-0.5";
export const calSegItem =
  "h-7 rounded-full border border-transparent px-3 text-xs font-medium shadow-none transition-colors focus-visible:ring-[var(--brand-primary)]";
export const calSegItemActive =
  "bg-[var(--um-surface)] text-[var(--um-ink)] shadow-[var(--um-shadow-card)] hover:bg-[var(--um-surface)] hover:text-[var(--um-ink)]";
export const calSegItemIdle =
  "bg-transparent text-[var(--um-ink-muted)] hover:bg-transparent hover:text-[var(--um-ink)]";

/** Hairline input on ground. */
export const calInput =
  "rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[13px] text-[var(--um-ink)] placeholder:text-[var(--um-ink-muted)] shadow-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]";

/** Dialog surface: vellum paper sheet. */
export const calDialogContent =
  "gap-0 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] p-0 text-[var(--um-ink)] shadow-[var(--um-shadow-card)]";
export const calDialogHeader =
  "border-b border-[var(--um-border)] px-5 py-4 text-left";
export const calDialogTitle =
  "text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]";
export const calDialogBody = "px-5 py-4";
export const calDialogFooter =
  "border-t border-[var(--um-border)] px-5 py-3 sm:items-center";

/** Field label inside forms. */
export const calLabel = "text-xs font-medium text-[var(--um-ink-secondary)]";

/** Section eyebrow in sidebars. */
export const calSectionTitle =
  "text-[11px] font-medium tracking-[0.04em] text-[var(--um-ink-muted)]";
