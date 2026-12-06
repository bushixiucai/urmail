export interface PaginatedResponse<T> {
  total: number;
  page: number;
  page_size: number;
  items?: T[];
}

export const consoleQueryKeys = {
  overview: ["console", "overview"] as const,
  search: (q: string) => ["console", "search", q] as const,
  domains: (params?: Record<string, unknown>) =>
    ["console", "domains", params ?? {}] as const,
  domainDetail: (id: number) => ["console", "domains", "detail", id] as const,
  domainDnsStatus: (id: number) =>
    ["console", "domains", "dns-status", id] as const,
  mailboxes: (params?: Record<string, unknown>) =>
    ["console", "mailboxes", params ?? {}] as const,
  aliases: (params?: Record<string, unknown>) =>
    ["console", "aliases", params ?? {}] as const,
  admins: (params?: Record<string, unknown>) =>
    ["console", "admins", params ?? {}] as const,
  deliveryHealth: (window: string) =>
    ["console", "delivery", "health", window] as const,
  deliveryQueue: ["console", "delivery", "queue"] as const,
  caddySites: (params?: Record<string, unknown>) =>
    ["console", "sites", params ?? {}] as const,
  certificates: (params?: Record<string, unknown>) =>
    ["console", "certificates", params ?? {}] as const,
  acmeSettings: ["console", "acme-settings"] as const,
  backupOffsite: ["console", "backup", "offsite"] as const,
  backupRuns: (params?: Record<string, unknown>) =>
    ["console", "backup", "runs", params ?? {}] as const,
  systemSettings: ["console", "system", "settings"] as const,
  systemBrands: ["console", "system", "brands"] as const,
  systemBrandHosts: ["console", "system", "brand-hosts"] as const,
  systemAnnouncements: ["console", "system", "announcements"] as const,
  dnsCredentials: ["console", "dns-credentials"] as const,
  aiConfig: ["console", "ai", "config"] as const,
  aiBudget: ["console", "ai", "budget"] as const,
  aiUsage: (params?: Record<string, unknown>) =>
    ["console", "ai", "usage", params ?? {}] as const,
  auditLogs: (params?: Record<string, unknown>) =>
    ["console", "audit", params ?? {}] as const,
  archiveEntries: (params?: Record<string, unknown>) =>
    ["console", "archive", params ?? {}] as const,
  notifications: (params?: Record<string, unknown>) =>
    ["console", "notifications", params ?? {}] as const,
  marketing: ["console", "marketing"] as const,
  openPlatform: ["console", "open-platform"] as const,
  account: ["console", "account"] as const,
};
