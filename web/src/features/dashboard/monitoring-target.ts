const home = "/dashboard/";
const entryKey = "__urmail_enter";
// Keep in sync with the Caddy document matcher. Check the raw path before
// URL parsing can normalize backslashes, dot segments or encoded separators.
const documentPath =
  /^\/dashboard\/(|d(-solo)?\/[a-zA-Z0-9_-]+(\/[a-zA-Z0-9_-]+)?\/?|dashboards(\/f\/[a-zA-Z0-9_-]+(\/[a-zA-Z0-9_-]+)?)?\/?|explore\/?|alerting\/(list|groups|history|silences|notifications|routes|grafana\/[a-zA-Z0-9_-]+\/view)\/?)$/;

export function monitoringTarget(value: string | null): string {
  if (!value || !documentPath.test(value.split(/[?#]/, 1)[0])) return home;
  if (
    Array.from(value).some(
      (c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127,
    )
  )
    return home;
  const url = new URL(value, window.location.origin);
  if (url.searchParams.has(entryKey)) url.searchParams.delete(entryKey);
  return url.pathname + url.search + url.hash;
}

export function grafanaEntry(target: string): string {
  const url = new URL(monitoringTarget(target), window.location.origin);
  url.search += (url.search ? "&" : "?") + entryKey + "=1";
  return url.pathname + url.search + url.hash;
}

export function isGrafanaEntry(search: string): boolean {
  return new URLSearchParams(search).getAll(entryKey).includes("1");
}
