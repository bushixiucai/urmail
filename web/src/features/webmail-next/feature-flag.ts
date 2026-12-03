// web/src/features/webmail-next/feature-flag.ts

export function isWebmailNextEnabled(
  _preferences?: Record<string, unknown> | null,
): boolean {
  return true;
}

export function setWebmailNextEnabled(_enabled: boolean): void {
  // Single-track Vellum v2 is always active.
}
