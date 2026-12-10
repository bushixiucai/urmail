package pluginhost

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"path"
	"strings"
)

const sandboxBridgeJS = `
(function () {
  const frame = document.querySelector("iframe[data-entry]");
  const api = frame.dataset.api;
  const src = new URL(frame.dataset.entry, window.location.origin);
  src.search = window.location.search;
  src.hash = window.location.hash;
  window.addEventListener("message", async (event) => {
    if (event.source !== frame.contentWindow || event.origin !== "null") return;
    const msg = event.data;
    if (!msg || msg.version !== 1 || msg.type !== "urmail.sandbox.request" ||
        typeof msg.id !== "string" || msg.id.length > 100 || !api ||
        typeof msg.path !== "string" || msg.path.length > 8192 ||
        (msg.body !== undefined && typeof msg.body !== "string")) return;
    const method = msg.method;
    if (!["GET", "POST", "PATCH", "PUT", "DELETE"].includes(method)) return;
    let target;
    try { target = new URL(msg.path, window.location.origin); } catch { return; }
    if (target.origin !== window.location.origin ||
        !(target.pathname === api || target.pathname.startsWith(api + "/"))) return;
    const reply = (status, body) => event.source.postMessage({
      version: 1, type: "urmail.sandbox.response", id: msg.id, status, body
    }, "*");
    try {
      const result = await fetch(target, {
        method, body: method === "GET" ? undefined : msg.body,
        headers: {"Accept": "application/json", "Content-Type": "application/json"},
        credentials: "omit", cache: "no-store", redirect: "error",
      });
      reply(result.status, await result.text());
    } catch {
      reply(502, "");
    }
  });
  frame.src = src.href;
})();`

var sandboxShell = template.Must(template.New("sandbox-shell").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Application</title><style>html,body,iframe{margin:0;padding:0;border:0;width:100%;height:100%;display:block}</style>
</head><body><iframe title="Application" data-entry="{{.Entry}}" data-api="{{.API}}" sandbox="allow-scripts allow-modals allow-downloads" referrerpolicy="no-referrer"></iframe>
<script>{{.Script}}</script></body></html>`))

func (s *Server) serveSandbox(w http.ResponseWriter, r *http.Request, match RouteMatch, rel string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	route := match.Route.RelPath()
	suffix := strings.TrimPrefix(strings.TrimPrefix(rel, route), "/")
	prefix := pluginNamespacePrefix + match.PluginID
	headers := w.Header()
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Referrer-Policy", "no-referrer")
	headers.Set("Cache-Control", "private, no-cache")
	origin := sandboxOrigin(r)
	if origin == "" {
		http.Error(w, "invalid request origin", http.StatusBadRequest)
		return
	}
	resourcePath := origin + prefix + route + "/"
	if suffix == "" {
		hash := sha256.Sum256([]byte(sandboxBridgeJS))
		connect := "'none'"
		if match.Route.BridgePath != "" {
			connect = origin + prefix + match.Route.BridgePath + "/"
		}
		headers.Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+
			"'; frame-src "+resourcePath+"; connect-src "+connect+"; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'")
		headers.Set("Content-Type", "text/html; charset=utf-8")
		headers.Set("Cache-Control", "no-store")
		entry, api := prefix+route+"/_frame", ""
		if match.Route.BridgePath != "" {
			api = prefix + match.Route.BridgePath
		}
		if r.Method == http.MethodGet {
			_ = sandboxShell.Execute(w, struct {
				Entry  string
				API    string
				Script template.JS
			}{entry, api, template.JS(sandboxBridgeJS)}) // #nosec G203 -- The bridge script is a fixed core constant and is bound by the CSP above.
		}
		return
	}
	if suffix == "_frame" {
		suffix = "index.html"
	}
	file, ok := match.Runtime.staticFiles[path.Clean(suffix)]
	if !ok {
		http.NotFound(w, r)
		return
	}
	scripts := resourcePath + " 'unsafe-inline'"
	for _, allowed := range match.Route.AllowedScriptOrigins {
		if safe, valid := normalizeOrigin(allowed); valid {
			scripts += " " + safe
		}
	}
	headers.Set("Content-Security-Policy", "default-src 'none'; sandbox allow-scripts allow-modals allow-downloads; script-src "+scripts+
		"; style-src "+resourcePath+" 'unsafe-inline'; img-src "+resourcePath+" data: blob:; font-src "+resourcePath+
		"; connect-src 'none'; base-uri 'none'; form-action 'none'")
	if !strings.HasPrefix(strings.ToLower(file.ContentType), "text/html") {
		// Opaque-origin module requests omit credentials and need readable static
		// resources. These bytes come only from the signed public package.
		headers.Set("Access-Control-Allow-Origin", "*")
		headers.Set("Cross-Origin-Resource-Policy", "cross-origin")
	}
	headers.Set("Content-Type", file.ContentType)
	headers.Set("ETag", file.ETag)
	if file.ETag != "" && r.Header.Get("If-None-Match") == file.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodGet {
		_, _ = w.Write(file.Content)
	}
}

func sandboxOrigin(r *http.Request) string {
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme != "https" && scheme != "http" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	origin, ok := normalizeOrigin(scheme + "://" + r.Host)
	if !ok {
		return ""
	}
	return origin
}
