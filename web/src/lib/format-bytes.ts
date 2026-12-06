export function formatBytes(bytes?: number | null): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? Math.round(val) : val.toFixed(1)} ${units[idx]}`;
}

const MB_BYTES = 1024 * 1024;
const GB_BYTES = 1024 * 1024 * 1024;

export function formatQuotaBytes(
  bytes: number,
  t: (k: string, opts?: Record<string, unknown>) => string,
): string {
  if (bytes === -1) return t("page.mailboxes.unlimited");
  if (bytes === 0) return t("page.settings.inherit");
  if (bytes >= GB_BYTES) {
    const gb = bytes / GB_BYTES;
    return `${Number.isInteger(gb) ? gb : gb.toFixed(1)} GB`;
  }
  return `${Math.round(bytes / MB_BYTES)} MB`;
}
