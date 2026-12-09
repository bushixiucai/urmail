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
  --vellum-radius-sm: var(--radius-sm, 0.375rem);
  --vellum-radius-md: var(--radius-md, var(--vellum-radius));
  --vellum-radius-lg: var(--radius-lg, 0.75rem);
  --vellum-shadow-sm: 0 1px 2px rgba(15, 23, 42, 0.05);
  --vellum-shadow-md: 0 4px 12px rgba(15, 23, 42, 0.08);
  --vellum-brand-soft: color-mix(in srgb, var(--vellum-primary) 12%, transparent);
  --vellum-brand-border: color-mix(in srgb, var(--vellum-primary) 30%, transparent);
  --vellum-glass-surface: var(--vellum-surface);
  --vellum-glass-blur: 0px;
  --vellum-font-sans: var(--vellum-font-family, var(--font-sans, "Inter", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif));
  --vellum-font-mono: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace);
}

* {
  scrollbar-width: thin;
  scrollbar-color: var(--vellum-border) transparent;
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
  background-color: var(--vellum-glass-surface, var(--vellum-surface));
  backdrop-filter: blur(var(--vellum-glass-blur, 0px));
  -webkit-backdrop-filter: blur(var(--vellum-glass-blur, 0px));
  border: 1px solid var(--vellum-border);
  border-radius: var(--vellum-radius-lg, var(--vellum-radius));
  box-shadow: var(--vellum-shadow-sm);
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

const pluginSDKUIJS = `/**
 * @urmail/plugin-ui-sdk — Hosted zero-dependency postMessage Bridge client for
 * opaque-origin sandboxed plugin UI iframes (v1.2).
 */
(function (global) {
  "use strict";

  var PLUGIN_UI_BRIDGE_CHANNEL = "urmail:plugin-ui-bridge";
  var DEFAULT_TIMEOUT_MS = 15000;
  var BASE_CSS_HREF = "/_plugin-sdk/ui-base.css";
  var FALLBACK_STYLE_ID = "urmail-plugin-sdk-fallback";

  function injectBaseStylesheet() {
    if (typeof document === "undefined" || !document.head) return;

    if (!document.getElementById(FALLBACK_STYLE_ID)) {
      var fallback = document.createElement("style");
      fallback.id = FALLBACK_STYLE_ID;
      fallback.textContent =
        ":root{" +
        "--bg:var(--background,#f8fafc);" +
        "--surface:var(--card,#ffffff);" +
        "--surface-muted:var(--muted,#f1f5f9);" +
        "--ink:var(--foreground,#0f172a);" +
        "--muted:var(--muted-foreground,#64748b);" +
        "--border:var(--border,#e2e8f0);" +
        "--cta:var(--primary,#0369a1);" +
        "--cta-fg:var(--primary-foreground,#ffffff);" +
        "--danger:var(--destructive,#dc2626);" +
        "--ring:var(--ring,#0369a1);" +
        "--radius:0.5rem;" +
        "--vellum-radius-sm:0.375rem;" +
        "--vellum-radius-md:0.5rem;" +
        "--vellum-radius-lg:0.75rem;" +
        "--vellum-font-family:system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif" +
        "}" +
        "*,*::before,*::after{box-sizing:border-box}" +
        "body{margin:0;background:var(--bg);color:var(--ink);font-family:var(--vellum-font-family);font-size:14px;line-height:1.5}";
      document.head.appendChild(fallback);
    }

    if (!document.querySelector('link[href="' + BASE_CSS_HREF + '"]')) {
      var link = document.createElement("link");
      link.rel = "stylesheet";
      link.href = BASE_CSS_HREF;
      document.head.appendChild(link);
    }
  }

  function applyThemeMode(mode) {
    if (typeof document === "undefined" || !document.documentElement) return;
    if (typeof mode !== "string" || !mode.trim()) return;
    var normalized = mode.trim().toLowerCase();
    document.documentElement.dataset.theme = normalized;
    if (normalized === "dark") {
      document.documentElement.classList.add("dark");
    } else if (normalized === "light") {
      document.documentElement.classList.remove("dark");
    }
  }

  function applyThemeTokens(tokens) {
    if (typeof document === "undefined" || !document.documentElement) return;
    if (!tokens || typeof tokens !== "object") return;
    var root = document.documentElement.style;
    var setIfValid = function (prop, value) {
      if (typeof value === "string" && value.trim() !== "") {
        root.setProperty(prop, value.trim());
      }
    };
    var keys = Object.keys(tokens);
    for (var idx = 0; idx < keys.length; idx++) {
      var k = keys[idx];
      if (k.indexOf("--") === 0) {
        setIfValid(k, tokens[k]);
      }
    }
    var pick = function () {
      for (var i = 0; i < arguments.length; i++) {
        var val = tokens[arguments[i]];
        if (typeof val === "string" && val.trim() !== "") {
          return val.trim();
        }
      }
      return "";
    };

    var bg = pick("--vellum-ground", "--background");
    var surface = pick("--vellum-surface", "--card");
    var surfaceMuted = pick("--vellum-surface-muted", "--muted", "--secondary");
    var ink = pick("--vellum-ink", "--foreground");
    var mutedFg = pick(
      "--vellum-ink-secondary",
      "--vellum-ink-muted",
      "--muted-foreground"
    );
    var border = pick("--vellum-border", "--border");
    var cta = pick("--primary", "--brand-primary", "--vellum-cta");
    var ctaFg = pick("--vellum-cta-foreground", "--primary-foreground");
    var danger = pick("--vellum-danger", "--destructive");
    var ring = pick("--ring", "--vellum-ring", "--primary", "--brand-primary");
    var accent = pick("--accent", "--vellum-accent", "--secondary");
    var radius = pick("--radius", "--vellum-radius-md", "--vellum-radius");
    var radiusSm = pick("--vellum-radius-sm", "--radius-sm", "--radius");
    var radiusMd = pick("--vellum-radius-md", "--radius", "--radius-md");
    var radiusLg = pick("--vellum-radius-lg", "--radius-lg", "--radius");
    var fontFamily = pick("--vellum-font-family", "--font-sans");

    setIfValid("--bg", bg);
    setIfValid("--background", bg);
    setIfValid("--surface", surface);
    setIfValid("--card", surface);
    setIfValid("--surface-muted", surfaceMuted);
    setIfValid("--muted", mutedFg);
    setIfValid("--muted-foreground", mutedFg);
    setIfValid("--ink", ink);
    setIfValid("--foreground", ink);
    setIfValid("--border", border);
    setIfValid("--cta", cta);
    setIfValid("--primary", cta);
    setIfValid("--cta-fg", ctaFg);
    setIfValid("--primary-foreground", ctaFg);
    setIfValid("--danger", danger);
    setIfValid("--destructive", danger);
    setIfValid("--ring", ring);
    setIfValid("--accent", accent);
    setIfValid("--radius", radius);
    setIfValid("--vellum-radius-sm", radiusSm);
    setIfValid("--vellum-radius-md", radiusMd);
    setIfValid("--vellum-radius-lg", radiusLg);
    setIfValid("--vellum-font-family", fontFamily);
    setIfValid("--font-sans", fontFamily);
  }

  function createTranslator(messages) {
    var dict = messages && typeof messages === "object" ? messages : {};
    return function t(key, fallbackOrParams, maybeParams) {
      var fallback = key;
      var params = null;
      if (typeof fallbackOrParams === "string") {
        fallback = fallbackOrParams;
        if (maybeParams && typeof maybeParams === "object") {
          params = maybeParams;
        }
      } else if (fallbackOrParams && typeof fallbackOrParams === "object") {
        params = fallbackOrParams;
      }

      var raw =
        Object.prototype.hasOwnProperty.call(dict, key) &&
        typeof dict[key] === "string" &&
        dict[key] !== ""
          ? dict[key]
          : fallback;

      if (!params) return raw;
      return raw.replace(/\{\{\s*([\w.-]+)\s*\}\}|\{\s*([\w.-]+)\s*\}/g, function (match, k1, k2) {
        var name = k1 || k2;
        if (Object.prototype.hasOwnProperty.call(params, name) && params[name] !== undefined && params[name] !== null) {
          return String(params[name]);
        }
        return match;
      });
    };
  }

  function applyDomTranslations(t, root) {
    if (typeof t !== "function") return;
    var container = root || (typeof document !== "undefined" ? document : null);
    if (!container || typeof container.querySelectorAll !== "function") return;

    var textNodes = container.querySelectorAll("[data-i18n]");
    for (var i = 0; i < textNodes.length; i++) {
      var el = textNodes[i];
      var key = el.getAttribute("data-i18n");
      if (!key) continue;
      var fallback = el.getAttribute("data-i18n-default");
      if (fallback === null) {
        fallback = el.textContent || key;
        el.setAttribute("data-i18n-default", fallback);
      }
      el.textContent = t(key, fallback);
    }

    var placeholderNodes = container.querySelectorAll("[data-i18n-placeholder]");
    for (var j = 0; j < placeholderNodes.length; j++) {
      var pEl = placeholderNodes[j];
      var pKey = pEl.getAttribute("data-i18n-placeholder");
      if (!pKey) continue;
      var pFallback = pEl.getAttribute("data-i18n-placeholder-default");
      if (pFallback === null) {
        pFallback = pEl.getAttribute("placeholder") || pKey;
        pEl.setAttribute("data-i18n-placeholder-default", pFallback);
      }
      pEl.setAttribute("placeholder", t(pKey, pFallback));
    }

    var titleNodes = container.querySelectorAll("[data-i18n-title]");
    for (var k = 0; k < titleNodes.length; k++) {
      var tEl = titleNodes[k];
      var tKey = tEl.getAttribute("data-i18n-title");
      if (!tKey) continue;
      var tFallback = tEl.getAttribute("data-i18n-title-default");
      if (tFallback === null) {
        tFallback = tEl.getAttribute("title") || tKey;
        tEl.setAttribute("data-i18n-title-default", tFallback);
      }
      tEl.setAttribute("title", t(tKey, tFallback));
    }
  }

  function createPluginUIBridge(options) {
    var opts = options || {};
    var timeoutMs =
      typeof opts.timeoutMs === "number" ? opts.timeoutMs : DEFAULT_TIMEOUT_MS;
    var targetOrigin = opts.targetOrigin || "*";
    var pending = new Map();
    var themeListeners = new Set();
    var sequence = 0;
    var destroyed = false;

    if (opts.injectBaseCSS !== false) {
      injectBaseStylesheet();
    }

    function getTargetWindow() {
      if (opts.targetWindow) return opts.targetWindow;
      if (
        typeof window !== "undefined" &&
        window.parent &&
        window.parent !== window
      ) {
        return window.parent;
      }
      return null;
    }

    function dispatchThemeUpdate(themeMode, tokens) {
      if (themeMode) applyThemeMode(themeMode);
      if (tokens) applyThemeTokens(tokens);
      var payload = {
        theme_mode: themeMode,
        tokens: tokens,
        themeTokens: tokens
      };
      themeListeners.forEach(function (listener) {
        try {
          listener(payload);
        } catch (_) {
          // Ignore listener errors so other subscribers continue receiving updates.
        }
      });
    }

    function handleMessage(event) {
      var target = getTargetWindow();
      if (target && event.source && event.source !== target) {
        return;
      }
      var data = event.data;
      if (!data || typeof data !== "object") return;

      if (data.channel === PLUGIN_UI_BRIDGE_CHANNEL) {
        var evName = data.event || data.type;
        if (evName === "themeChanged" || evName === "theme_update" || evName === "context_update") {
          var mode =
            data.theme_mode ||
            (data.payload && data.payload.theme_mode) ||
            (data.context && data.context.theme_mode);
          var tokens =
            data.tokens ||
            data.themeTokens ||
            (data.payload && (data.payload.tokens || data.payload.themeTokens)) ||
            (data.context && (data.context.tokens || data.context.themeTokens));
          dispatchThemeUpdate(mode, tokens);
          return;
        }
      }

      if (typeof data.id !== "string") return;
      var entry = pending.get(data.id);
      if (!entry) return;
      pending.delete(data.id);
      if (entry.timer !== null) {
        clearTimeout(entry.timer);
      }
      if (data.error !== undefined) {
        var msg =
          typeof data.error === "string"
            ? data.error
            : (data.error && data.error.message) || "Plugin UI bridge error";
        var err = new Error(msg);
        if (typeof data.error === "object" && data.error && data.error.code) {
          err.code = data.error.code;
        }
        entry.reject(err);
        return;
      }
      entry.resolve(data.result);
    }

    if (typeof window !== "undefined") {
      window.addEventListener("message", handleMessage);
    }

    function call(method, params) {
      if (destroyed) {
        return Promise.reject(new Error("Plugin UI bridge has been destroyed"));
      }
      var target = getTargetWindow();
      if (!target) {
        return Promise.reject(
          new Error("Plugin UI bridge host window unavailable")
        );
      }
      var id = "urmail-ui-" + ++sequence + "-" + Date.now().toString(36);
      return new Promise(function (resolve, reject) {
        var timer =
          timeoutMs > 0
            ? setTimeout(function () {
                if (!pending.has(id)) return;
                pending.delete(id);
                reject(new Error("Plugin UI bridge call timed out: " + method));
              }, timeoutMs)
            : null;

        pending.set(id, {
          resolve: resolve,
          reject: reject,
          timer: timer
        });

        target.postMessage(
          {
            channel: PLUGIN_UI_BRIDGE_CHANNEL,
            id: id,
            method: method,
            params: params
          },
          targetOrigin
        );
      });
    }

    function subscribeTheme(listener) {
      if (typeof listener !== "function") {
        return function () {};
      }
      themeListeners.add(listener);
      return function () {
        themeListeners.delete(listener);
      };
    }

    var bridge = {
      t: createTranslator({}),
      messages: {},
      rpc: function (method, path, body) {
        return call("rpc", { method: method, path: path, body: body });
      },
      getThemeTokens: function () {
        return call("getThemeTokens");
      },
      getContext: function () {
        return call("getContext").then(function (ctx) {
          if (ctx && typeof ctx === "object") {
            if (ctx.theme_mode) applyThemeMode(ctx.theme_mode);
            if (ctx.tokens || ctx.themeTokens) {
              applyThemeTokens(ctx.tokens || ctx.themeTokens);
            }
          }
          return ctx;
        });
      },
      getTranslations: function (locale) {
        return call("getTranslations", locale ? { locale: locale } : {});
      },
      loadTranslations: function (locale, root) {
        return bridge.getTranslations(locale).then(function (res) {
          var messages =
            res && typeof res === "object" && res.messages && typeof res.messages === "object"
              ? res.messages
              : res && typeof res === "object"
                ? res
                : {};
          var translator = createTranslator(messages);
          bridge.messages = messages;
          bridge.t = translator;
          applyDomTranslations(translator, root);
          return {
            locale: (res && res.locale) || locale || "en",
            messages: messages,
            t: translator
          };
        }).catch(function () {
          var translator = createTranslator(bridge.messages || {});
          bridge.t = translator;
          applyDomTranslations(translator, root);
          return {
            locale: locale || "en",
            messages: bridge.messages || {},
            t: translator
          };
        });
      },
      getLocale: function () {
        return bridge.getContext().then(function (ctx) {
          if (ctx && typeof ctx.locale === "string" && ctx.locale.trim()) {
            return ctx.locale.trim();
          }
          if (typeof navigator !== "undefined" && navigator.language) {
            return navigator.language;
          }
          return "en";
        });
      },
      emitAction: function (type, payload) {
        return call("emitAction", { type: type, payload: payload });
      },
      resize: function (height) {
        return call("resize", { height: height });
      },
      notify: function (level, messageKey, params) {
        return call("notify", {
          level: level,
          messageKey: messageKey,
          params: params
        });
      },
      onThemeChanged: subscribeTheme,
      onThemeChange: subscribeTheme,
      syncThemeTokens: function (initial) {
        if (initial && typeof initial === "object") {
          if (initial.theme_mode) applyThemeMode(initial.theme_mode);
          if (initial.tokens || initial.themeTokens) {
            applyThemeTokens(initial.tokens || initial.themeTokens);
          }
          return Promise.resolve(initial);
        }
        return Promise.all([
          bridge.getContext().catch(function () {
            return null;
          }),
          bridge.getThemeTokens().catch(function () {
            return null;
          })
        ]).then(function (pair) {
          var ctx = pair[0];
          var tokens = pair[1] || (ctx && (ctx.tokens || ctx.themeTokens));
          if (ctx && ctx.theme_mode) applyThemeMode(ctx.theme_mode);
          if (tokens) applyThemeTokens(tokens);
          return {
            theme_mode: ctx && ctx.theme_mode,
            tokens: tokens
          };
        });
      },
      destroy: function () {
        if (destroyed) return;
        destroyed = true;
        if (typeof window !== "undefined") {
          window.removeEventListener("message", handleMessage);
        }
        themeListeners.clear();
        pending.forEach(function (entry, id) {
          if (entry.timer !== null) {
            clearTimeout(entry.timer);
          }
          entry.reject(new Error("Plugin UI bridge destroyed"));
          pending.delete(id);
        });
      }
    };

    return bridge;
  }

  var api = {
    PLUGIN_UI_BRIDGE_CHANNEL: PLUGIN_UI_BRIDGE_CHANNEL,
    createPluginUIBridge: createPluginUIBridge,
    createPluginBridge: createPluginUIBridge,
    applyThemeMode: applyThemeMode,
    applyThemeTokens: applyThemeTokens,
    injectBaseStylesheet: injectBaseStylesheet,
    createTranslator: createTranslator,
    applyDomTranslations: applyDomTranslations
  };

  global.UrmailPluginUISDK = api;
  global.urmailPluginUI = api;
})(typeof window !== "undefined" ? window : globalThis);
`

// GetPluginSDKUIJS serves GET /_plugin-sdk/plugin-ui-sdk.js for plugin UI iframes.
func GetPluginSDKUIJS(c *gin.Context) {
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	c.Header("Cache-Control", "public, max-age=3600")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/javascript; charset=utf-8", []byte(pluginSDKUIJS))
}
