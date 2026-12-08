package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const pluginSDKUIBaseCSS = `/* urMail Plugin SDK Base Stylesheet (Vellum / shadcn compatible) */
:root {
  --vellum-bg: var(--background, #ffffff);
  --vellum-fg: var(--foreground, #0f172a);
  --vellum-surface: var(--card, #ffffff);
  --vellum-surface-muted: var(--muted, #f8fafc);
  --vellum-border: var(--border, #e2e8f0);
  --vellum-muted-fg: var(--muted-foreground, #64748b);
  --vellum-primary: var(--primary, #2563eb);
  --vellum-primary-fg: var(--primary-foreground, #ffffff);
  --vellum-secondary: var(--secondary, #f1f5f9);
  --vellum-secondary-fg: var(--secondary-foreground, #0f172a);
  --vellum-danger: var(--destructive, #dc2626);
  --vellum-danger-fg: var(--destructive-foreground, #ffffff);
  --vellum-ring: var(--ring, #3b82f6);
  --vellum-radius: var(--radius, 0.5rem);
  --vellum-font-sans: var(--font-sans, "Inter", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif);
  --vellum-font-mono: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace);
}

*, *::before, *::after {
  box-sizing: border-box;
}

html, body {
  margin: 0;
  padding: 0;
  background-color: var(--vellum-bg);
  color: var(--vellum-fg);
  font-family: var(--vellum-font-sans);
  font-size: 14px;
  line-height: 1.5;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
}

h1, h2, h3, h4 {
  margin: 0 0 0.5rem;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--vellum-fg);
}

p {
  margin: 0 0 0.75rem;
  color: var(--vellum-fg);
}

a {
  color: var(--vellum-primary);
  text-decoration: none;
}

a:hover {
  text-decoration: underline;
}

code, pre {
  font-family: var(--vellum-font-mono);
  font-size: 0.875em;
}

:focus-visible {
  outline: 2px solid var(--vellum-ring);
  outline-offset: 2px;
}

/* Form controls */
input[type="text"],
input[type="email"],
input[type="password"],
input[type="number"],
input[type="url"],
input[type="search"],
textarea,
select {
  display: block;
  width: 100%;
  min-height: 36px;
  padding: 0.45rem 0.75rem;
  font-family: inherit;
  font-size: 0.875rem;
  line-height: 1.4;
  color: var(--vellum-fg);
  background-color: var(--vellum-surface);
  border: 1px solid var(--vellum-border);
  border-radius: var(--vellum-radius);
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}

input:focus-visible,
textarea:focus-visible,
select:focus-visible {
  outline: none;
  border-color: var(--vellum-ring);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--vellum-ring) 20%, transparent);
}

input[type="checkbox"],
input[type="radio"] {
  width: 16px;
  height: 16px;
  accent-color: var(--vellum-primary);
  vertical-align: middle;
  cursor: pointer;
}

label {
  display: inline-block;
  margin-bottom: 0.35rem;
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--vellum-fg);
}

/* Buttons */
button, .btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 0.4rem;
  min-height: 36px;
  padding: 0.45rem 0.9rem;
  font-family: inherit;
  font-size: 0.875rem;
  font-weight: 500;
  line-height: 1.25;
  border-radius: var(--vellum-radius);
  border: 1px solid var(--vellum-border);
  background-color: var(--vellum-surface);
  color: var(--vellum-fg);
  cursor: pointer;
  transition: background-color 0.15s ease, border-color 0.15s ease, opacity 0.15s ease;
}

button:disabled, .btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

button.primary, .btn.primary {
  background-color: var(--vellum-primary);
  border-color: var(--vellum-primary);
  color: var(--vellum-primary-fg);
}

button.primary:hover:not(:disabled), .btn.primary:hover:not(:disabled) {
  filter: brightness(0.94);
}

button.secondary, .btn.secondary {
  background-color: var(--vellum-secondary);
  border-color: var(--vellum-border);
  color: var(--vellum-secondary-fg);
}

button.secondary:hover:not(:disabled), .btn.secondary:hover:not(:disabled) {
  filter: brightness(0.96);
}

button.danger, .btn.danger {
  background-color: var(--vellum-danger);
  border-color: var(--vellum-danger);
  color: var(--vellum-danger-fg);
}

button.danger:hover:not(:disabled), .btn.danger:hover:not(:disabled) {
  filter: brightness(0.92);
}

/* Cards */
.card {
  background-color: var(--vellum-surface);
  border: 1px solid var(--vellum-border);
  border-radius: var(--vellum-radius);
  padding: 1rem;
}

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 0.75rem;
}

.card-title {
  font-size: 0.9375rem;
  font-weight: 600;
}

.card-muted {
  color: var(--vellum-muted-fg);
  font-size: 0.8125rem;
}

/* Badges */
.badge {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  padding: 0.15rem 0.5rem;
  font-size: 0.75rem;
  font-weight: 500;
  line-height: 1.25;
  border-radius: 9999px;
  border: 1px solid var(--vellum-border);
  background-color: var(--vellum-surface-muted);
  color: var(--vellum-fg);
}

.badge.primary {
  background-color: color-mix(in srgb, var(--vellum-primary) 12%, transparent);
  border-color: color-mix(in srgb, var(--vellum-primary) 30%, transparent);
  color: var(--vellum-primary);
}

.badge.danger {
  background-color: color-mix(in srgb, var(--vellum-danger) 12%, transparent);
  border-color: color-mix(in srgb, var(--vellum-danger) 30%, transparent);
  color: var(--vellum-danger);
}

/* Tabs */
.tabs {
  display: flex;
  align-items: center;
  gap: 0.25rem;
  border-bottom: 1px solid var(--vellum-border);
  margin-bottom: 1rem;
}

.tab {
  padding: 0.5rem 0.85rem;
  font-size: 0.875rem;
  font-weight: 500;
  color: var(--vellum-muted-fg);
  border: none;
  border-bottom: 2px solid transparent;
  border-radius: 0;
  background: transparent;
  cursor: pointer;
}

.tab[aria-selected="true"], .tab.active {
  color: var(--vellum-primary);
  border-bottom-color: var(--vellum-primary);
}

/* Alerts */
.alert {
  padding: 0.75rem 1rem;
  border-radius: var(--vellum-radius);
  border: 1px solid var(--vellum-border);
  background-color: var(--vellum-surface-muted);
  font-size: 0.875rem;
}

.alert.danger {
  border-color: color-mix(in srgb, var(--vellum-danger) 35%, transparent);
  background-color: color-mix(in srgb, var(--vellum-danger) 8%, transparent);
  color: var(--vellum-danger);
}

/* Tables */
table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.875rem;
}

th, td {
  padding: 0.55rem 0.75rem;
  text-align: left;
  border-bottom: 1px solid var(--vellum-border);
}

th {
  font-weight: 600;
  color: var(--vellum-muted-fg);
  font-size: 0.75rem;
  text-transform: uppercase;
  letter-spacing: 0.03em;
}
`

// GetPluginSDKUIBaseCSS serves GET /_plugin-sdk/ui-base.css for plugin UI iframes.
func GetPluginSDKUIBaseCSS(c *gin.Context) {
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	c.Header("Cache-Control", "public, max-age=300")
	c.Data(http.StatusOK, "text/css; charset=utf-8", []byte(pluginSDKUIBaseCSS))
}
