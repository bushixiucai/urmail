package pluginhost

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

const (
	defaultMaxRequestBody int64 = 10 << 20 // 10 MiB
	defaultSigTolerance         = 5 * time.Minute
)

// ServerConfig configures the plugin host HTTP server.
type ServerConfig struct {
	InternalSecret     []byte
	SignatureTolerance time.Duration
	MaxBodyBytes       int64
	Logger             *slog.Logger
}

// Server exposes healthz, internal event/action endpoints, and declared plugin routes.
type Server struct {
	manager        *HostManager
	internalSecret []byte
	sigTolerance   time.Duration
	maxBodyBytes   int64
	logger         *slog.Logger
	handler        http.Handler
}

// NewServer creates a Server backed by manager.
func NewServer(manager *HostManager, cfg ServerConfig) *Server {
	tol := cfg.SignatureTolerance
	if tol <= 0 {
		tol = defaultSigTolerance
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxRequestBody
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		manager:        manager,
		internalSecret: append([]byte(nil), cfg.InternalSecret...),
		sigTolerance:   tol,
		maxBodyBytes:   maxBody,
		logger:         logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("POST /_internal/events/{plugin_id}", s.handleEvent)
	mux.HandleFunc("POST /_internal/actions/{plugin_id}/{action_id}", s.handleAction)
	mux.HandleFunc("POST /_internal/call/{plugin_id}", s.handleInternalCall)
	mux.HandleFunc("POST /_internal/hooks/{stage}", s.handleInternalHook)
	mux.HandleFunc("POST /_internal/filters/{hook}", s.handleInternalFilter)
	mux.HandleFunc("POST /_internal/hook-actions/{hook}", s.handleInternalHookAction)
	mux.HandleFunc("POST /_internal/lifecycle/{plugin_id}/{event}", s.handleInternalLifecycle)
	mux.HandleFunc("GET /_plugin-ui/{plugin_id}", s.handlePluginUI)
	mux.HandleFunc("GET /_plugin-ui/{plugin_id}/{path...}", s.handlePluginUI)
	mux.HandleFunc("/", s.handlePluginRoute)
	s.handler = mux
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isPluginUIRequest(r) && hasPluginUITraversal(r) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	s.handler.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"plugins": s.manager.ListStatus(),
	})
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	pluginID := r.PathValue("plugin_id")
	if pluginID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing plugin_id"})
		return
	}
	rt, ok := s.manager.Get(pluginID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}

	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}

	secret := rt.spec.EventSecret
	if len(secret) == 0 {
		secret = s.internalSecret
	}
	if len(secret) == 0 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "event signature secret not configured"})
		return
	}

	msgID := r.Header.Get("webhook-id")
	tsRaw := r.Header.Get("webhook-timestamp")
	sig := r.Header.Get("webhook-signature")
	tsUnix, err := strconv.ParseInt(strings.TrimSpace(tsRaw), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid webhook-timestamp"})
		return
	}
	ts := time.Unix(tsUnix, 0)
	if err := webhooks.Verify(secret, msgID, ts, body, sig, s.sigTolerance); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}

	var env plugingo.EventEnvelope
	if err := json.Unmarshal(body, &env); err != nil || strings.TrimSpace(env.EventType) == "" {
		hdrType := strings.TrimSpace(r.Header.Get("webhook-event-type"))
		if hdrType == "" || !json.Valid(body) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid event JSON"})
			return
		}
		env = plugingo.EventEnvelope{
			DeliveryID: msgID,
			EventType:  hdrType,
			Timestamp:  tsUnix,
			Payload:    append(json.RawMessage(nil), body...),
		}
	}
	if env.DeliveryID == "" {
		env.DeliveryID = msgID
	}
	if env.Timestamp == 0 {
		env.Timestamp = tsUnix
	}

	resp, err := s.manager.CallEvent(r.Context(), pluginID, env)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrPluginNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, plugingo.EventResponse{OK: false, Error: err.Error()})
		return
	}
	if !resp.OK {
		writeJSON(w, http.StatusBadGateway, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	pluginID := r.PathValue("plugin_id")
	actionID := r.PathValue("action_id")
	if pluginID == "" || actionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing plugin_id or action_id"})
		return
	}

	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	params := json.RawMessage(`{}`)
	if len(strings.TrimSpace(string(body))) > 0 {
		if !json.Valid(body) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid action params JSON"})
			return
		}
		params = body
	}

	resp, err := s.manager.CallAction(r.Context(), pluginID, plugingo.ActionRequest{
		ActionID: actionID,
		Params:   params,
	})
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrPluginNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, plugingo.ActionResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInternalCall(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	pluginID := r.PathValue("plugin_id")
	if pluginID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing plugin_id"})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var req plugingo.HTTPRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid call request JSON"})
		return
	}
	resp, err := s.manager.CallHTTP(r.Context(), pluginID, req)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrPluginNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInternalHook(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	stage := r.PathValue("stage")
	if stage == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing stage"})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var req plugingo.HookRequest
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid hook request JSON"})
			return
		}
	}
	resp := s.manager.ExecuteHookPipeline(r.Context(), stage, req)
	if stage == "mail.message.render_meta@1" || (resp.Action == "allow" && len(resp.Tags) == 0 && len(resp.AddHeaders) == 0 && len(resp.SetHeaders) == 0 && resp.ShortCircuitedBy == "") {
		hookName := strings.TrimSuffix(stage, "@1")
		if hookName != "" {
			initialVal := map[string]any{
				"badges":  []any{},
				"banners": []any{},
				"tags":    []string{},
			}
			fRes, fErr := s.manager.ExecuteFilterPipeline(r.Context(), hookName, initialVal, req.Metadata, plugingo.HookContext{
				Domain:      req.Domain,
				MailboxAddr: req.SASLUser,
				Metadata:    req.Metadata,
			})
			if fErr == nil && len(fRes.Value) > 0 {
				var outMap map[string]any
				if err := json.Unmarshal(fRes.Value, &outMap); err == nil && outMap != nil {
					if resp.Action == "" {
						resp.Action = "allow"
					}
					merged, mErr := json.Marshal(resp)
					if mErr == nil {
						var respMap map[string]any
						if uErr := json.Unmarshal(merged, &respMap); uErr == nil {
							for _, k := range []string{"badges", "banners", "tags"} {
								if v, ok := outMap[k]; ok {
									respMap[k] = v
								}
							}
							writeJSON(w, http.StatusOK, respMap)
							return
						}
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type internalFilterRequest struct {
	Hook         string          `json:"hook,omitempty"`
	InitialValue json.RawMessage `json:"initial_value,omitempty"`
	Args         json.RawMessage `json:"args,omitempty"`
	Context      struct {
		Domain   string         `json:"domain,omitempty"`
		TenantID int64          `json:"tenant_id,omitempty"`
		User     string         `json:"user,omitempty"`
		Metadata map[string]any `json:"metadata,omitempty"`
	} `json:"context,omitempty"`
}

func (s *Server) handleInternalFilter(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	hook := r.PathValue("hook")
	if hook == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing hook"})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var req internalFilterRequest
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid filter request JSON"})
			return
		}
	}
	res, err := s.manager.ExecuteFilterPipeline(r.Context(), hook, req.InitialValue, req.Args, plugingo.HookContext{
		Domain:      req.Context.Domain,
		TenantID:    req.Context.TenantID,
		MailboxAddr: req.Context.User,
		Metadata:    req.Context.Metadata,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInternalHookAction(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	hook := r.PathValue("hook")
	if hook == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing hook"})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var req internalFilterRequest
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid action request JSON"})
			return
		}
	}
	res, err := s.manager.ExecuteHookAction(r.Context(), hook, req.Args, plugingo.HookContext{
		Domain:      req.Context.Domain,
		TenantID:    req.Context.TenantID,
		MailboxAddr: req.Context.User,
		Metadata:    req.Context.Metadata,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInternalLifecycle(w http.ResponseWriter, r *http.Request) {
	if !s.verifyInternalSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	pluginID := r.PathValue("plugin_id")
	rawEvent := r.PathValue("event")
	if pluginID == "" || rawEvent == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing plugin_id or event"})
		return
	}
	var exportName string
	switch rawEvent {
	case "on_activate", "activate":
		exportName = "on_activate"
	case "on_deactivate", "deactivate":
		exportName = "on_deactivate"
	case "on_uninstall", "uninstall":
		exportName = "on_uninstall"
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported lifecycle event"})
		return
	}

	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var req plugingo.LifecycleEventRequest
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid lifecycle request JSON"})
			return
		}
	}
	if req.Event == "" {
		req.Event = exportName
	}
	if req.Timestamp == 0 {
		req.Timestamp = time.Now().Unix()
	}

	if err := s.manager.CallLifecycle(r.Context(), pluginID, exportName, req); err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrPluginNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, plugingo.LifecycleEventResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, plugingo.LifecycleEventResponse{OK: true})
}

func (s *Server) verifyInternalSecret(r *http.Request) bool {
	if len(s.internalSecret) == 0 {
		return false
	}
	got := r.Header.Get("X-Internal-Secret")
	if got == "" {
		got = r.Header.Get("X-Urmail-Internal-Secret")
	}
	if got == "" {
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			got = strings.TrimPrefix(auth, "Bearer ")
		}
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), s.internalSecret) == 1
}

func (s *Server) handlePluginRoute(w http.ResponseWriter, r *http.Request) {
	match, ok := s.manager.MatchRoute(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}

	switch match.Route.Kind {
	case "static":
		s.serveStatic(w, r, match)
	case "http":
		s.serveHTTP(w, r, match)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, match RouteMatch) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	prefix := strings.TrimRight(match.Route.PathPrefix, "/")
	rel := strings.TrimPrefix(r.URL.Path, prefix)
	rel = strings.TrimLeft(rel, "/")
	if rel == "" {
		rel = "index.html"
	}
	cleaned := path.Clean("/" + rel)
	cleaned = strings.TrimLeft(cleaned, "/")

	file, ok := match.Runtime.staticFiles[cleaned]
	if !ok {
		// Try index.html for directory or SPA routes without a file extension.
		if idx, hasIdx := match.Runtime.staticFiles[path.Join(cleaned, "index.html")]; hasIdx {
			file = idx
			ok = true
		} else if !strings.Contains(path.Base(cleaned), ".") {
			if idx, hasIdx := match.Runtime.staticFiles["index.html"]; hasIdx {
				file = idx
				ok = true
			}
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}

	if file.ETag != "" && r.Header.Get("If-None-Match") == file.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if file.ContentType != "" {
		w.Header().Set("Content-Type", file.ContentType)
	}
	if file.ETag != "" {
		w.Header().Set("ETag", file.ETag)
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(file.Content)
	}
}

const pluginUICSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"

func isPluginUIRequest(r *http.Request) bool {
	return r.URL.Path == "/_plugin-ui" ||
		strings.HasPrefix(r.URL.Path, "/_plugin-ui/") ||
		strings.HasPrefix(r.URL.RawPath, "/_plugin-ui/")
}

func hasPluginUITraversal(r *http.Request) bool {
	if hasRawTraversal(r.URL.Path) || hasRawTraversal(r.URL.RawPath) {
		return true
	}
	if r.RequestURI != "" {
		rawURI := r.RequestURI
		if q := strings.IndexByte(rawURI, '?'); q >= 0 {
			rawURI = rawURI[:q]
		}
		if hasRawTraversal(rawURI) {
			return true
		}
	}
	return false
}

func hasRawTraversal(p string) bool {
	if p == "" {
		return false
	}
	if strings.ContainsRune(p, '\\') || strings.ContainsRune(p, '\x00') {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
		if decoded, err := url.PathUnescape(seg); err == nil {
			if decoded == ".." || strings.ContainsRune(decoded, '\\') || strings.ContainsRune(decoded, '\x00') {
				return true
			}
		}
	}
	return false
}

func (s *Server) handlePluginUI(w http.ResponseWriter, r *http.Request) {
	pluginID := r.PathValue("plugin_id")
	relPath := r.PathValue("path")
	if pluginID == "" || hasRawTraversal(pluginID) || hasRawTraversal(relPath) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	rt, ok := s.manager.Get(pluginID)
	if !ok {
		http.NotFound(w, r)
		return
	}

	file, ok := rt.GetUIFile(relPath)
	if !ok {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Security-Policy", pluginUICSP)
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if file.ETag != "" && r.Header.Get("If-None-Match") == file.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if file.ContentType != "" {
		w.Header().Set("Content-Type", file.ContentType)
	}
	if file.ETag != "" {
		w.Header().Set("ETag", file.ETag)
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(file.Content)
	}
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request, match RouteMatch) {
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	var bodyB64 string
	if len(body) > 0 {
		bodyB64 = base64.StdEncoding.EncodeToString(body)
	}

	resp, err := s.manager.CallHTTP(r.Context(), match.PluginID, plugingo.HTTPRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.RawQuery,
		Headers: flattenHeaders(r.Header),
		BodyB64: bodyB64,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	contentType := sanitizePluginHTTPHeaders(resp.Headers, w.Header().Set)
	w.Header().Set("Content-Type", contentType)
	status := resp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if resp.BodyB64 != "" {
		decoded, decErr := base64.StdEncoding.DecodeString(resp.BodyB64)
		if decErr == nil {
			_, _ = w.Write(decoded)
		} else {
			_, _ = io.WriteString(w, resp.BodyB64)
		}
	}
}

var allowedPluginHTTPResponseHeaders = map[string]string{
	"cache-control":       "Cache-Control",
	"content-disposition": "Content-Disposition",
	"etag":                "ETag",
	"last-modified":       "Last-Modified",
	"vary":                "Vary",
	"x-request-id":        "X-Request-Id",
}

func sanitizePluginHTTPHeaders(headers map[string]string, setHeader func(k, v string)) string {
	contentType := "application/json"
	for k, v := range headers {
		trimmedVal := strings.TrimSpace(v)
		if trimmedVal == "" || strings.ContainsAny(trimmedVal, "\r\n") {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "content-type" {
			contentType = trimmedVal
			continue
		}
		if canonical, ok := allowedPluginHTTPResponseHeaders[lower]; ok {
			setHeader(canonical, trimmedVal)
		}
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		contentType = "application/octet-stream"
		setHeader("Content-Disposition", "attachment")
	} else {
		switch strings.ToLower(mediaType) {
		case "text/html", "application/xhtml+xml", "image/svg+xml":
			contentType = "application/octet-stream"
			setHeader("Content-Disposition", "attachment")
		}
	}

	setHeader("X-Content-Type-Options", "nosniff")
	setHeader("Content-Security-Policy", "default-src 'none'; sandbox")
	return contentType
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
