package pluginhost

import (
	"context"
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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

const (
	defaultMaxRequestBody int64 = 12 << 20 // 12 MiB (accommodates 8 MiB base64 bridge payloads)
	defaultSigTolerance         = 5 * time.Minute
)

// ServerConfig configures the plugin host HTTP server.
//
// The /_internal/* endpoints are split by blast radius and authenticated with
// different secrets:
//
//   - HookSecret (URMAIL_PLUGIN_HOOK_SECRET) guards the endpoints the milters
//     and signer may call, which parse untrusted internet mail:
//     /_internal/hooks, /_internal/filters, /_internal/hook-actions and
//     /_internal/stage-policy.
//   - ControlSecret (URMAIL_PLUGIN_HOST_CONTROL_SECRET) guards the endpoints
//     that drive plugin code directly or manage its lifecycle:
//     /_internal/call, /_internal/actions, /_internal/lifecycle, and it is the
//     fallback signing secret of /_internal/events. Only urmaild holds it.
//
// The two sets never accept each other's secret. Callers resolve both through
// internal/platform/pluginsecret, which falls back to
// URMAIL_PLUGIN_INTERNAL_SECRET for deployments that predate the split.
type ServerConfig struct {
	HookSecret    []byte
	ControlSecret []byte
	// InternalSecret is the legacy single-secret mode: it stands in for
	// whichever of HookSecret / ControlSecret is empty. Production wiring sets
	// the two explicit fields.
	InternalSecret     []byte
	SignatureTolerance time.Duration
	MaxBodyBytes       int64
	Logger             *slog.Logger
}

// Server exposes healthz, internal event/action endpoints, and declared plugin routes.
type Server struct {
	manager       *HostManager
	hookSecret    []byte
	controlSecret []byte
	sigTolerance  time.Duration
	maxBodyBytes  int64
	logger        *slog.Logger
	handler       http.Handler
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
	hookSecret := cfg.HookSecret
	if len(hookSecret) == 0 {
		hookSecret = cfg.InternalSecret
	}
	controlSecret := cfg.ControlSecret
	if len(controlSecret) == 0 {
		controlSecret = cfg.InternalSecret
	}
	s := &Server{
		manager:       manager,
		hookSecret:    append([]byte(nil), hookSecret...),
		controlSecret: append([]byte(nil), controlSecret...),
		sigTolerance:  tol,
		maxBodyBytes:  maxBody,
		logger:        logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	// Prometheus counters (hook downgrades, reject-rate breaker, ...). The host
	// listens only on the internal compose network and Caddy forwards nothing
	// but /_plugin/*, so this is intra-network only; requests that carry proxy
	// headers are refused as defence in depth.
	mux.Handle("GET /metrics", internalOnly(promhttp.Handler()))
	mux.HandleFunc("POST /_internal/events/{plugin_id}", s.handleEvent)
	mux.HandleFunc("POST /_internal/actions/{plugin_id}/{action_id}", s.handleAction)
	mux.HandleFunc("POST /_internal/call/{plugin_id}", s.handleInternalCall)
	mux.HandleFunc("POST /_internal/hooks/{stage}", s.handleInternalHook)
	mux.HandleFunc("POST /_internal/filters/{hook}", s.handleInternalFilter)
	mux.HandleFunc("POST /_internal/hook-actions/{hook}", s.handleInternalHookAction)
	mux.HandleFunc("GET /_internal/stage-policy", s.handleStagePolicy)
	mux.HandleFunc("POST /_internal/lifecycle/{plugin_id}/{event}", s.handleInternalLifecycle)
	mux.HandleFunc("GET /_plugin-ui/{plugin_id}", s.handlePluginUI)
	mux.HandleFunc("GET /_plugin-ui/{plugin_id}/{path...}", s.handlePluginUI)
	// Plugin routes live exclusively under /_plugin/<id>/...; anything else is 404.
	mux.HandleFunc(pluginNamespacePrefix, s.handlePluginRoute)
	s.handler = mux
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if (isPluginUIRequest(r) || isPluginNamespaceRequest(r)) && hasPluginUITraversal(r) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	s.handler.ServeHTTP(w, r)
}

// internalOnly refuses requests that were relayed by a reverse proxy
// (X-Forwarded-* / Forwarded headers), i.e. anything that did not reach the
// host directly over the internal network.
func internalOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Forwarded"} {
			if r.Header.Get(h) != "" {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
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

	// Events are authenticated by their webhook signature. The signing secret
	// is the plugin's own event secret; the fallback is the control secret and
	// never the hook secret, which the milters hold.
	secret := rt.spec.EventSecret
	if len(secret) == 0 {
		secret = s.controlSecret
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
	if !s.verifyControlSecret(r) {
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
	if !s.verifyControlSecret(r) {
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
	if !s.verifyHookSecret(r) {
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
	// Tell the core whether this stage has an approved security_critical
	// fail-closed hook so it can fail closed itself if this host is unreachable.
	failClosed := s.manager.StageFailClosed(stage)
	resp.FailClosed = failClosed
	// Filter-mode hook contracts (contracts.HookModeFilter) are dispatched by the
	// same name through the filter pipeline as well; the filter output is merged
	// into the stage response. The host knows no concrete hook: the contract
	// registry says which stages are filter-mode and the caller supplies the
	// filter's initial value.
	if merged, ok := s.mergeFilterIntoStageResponse(r.Context(), stage, req, resp, failClosed); ok {
		writeJSON(w, http.StatusOK, merged)
		return
	}
	writeJSON(w, http.StatusOK, hookResponseWithFailClosed(resp, failClosed))
}

// metadataFilterInitial is the request metadata key under which the caller of a
// filter-mode stage supplies the filter's initial value (a JSON value).
const metadataFilterInitial = "filter_initial"

// stageResponseReservedKeys are decision / pipeline fields a filter output must
// never overwrite when it is merged into a stage response.
var stageResponseReservedKeys = map[string]struct{}{
	"action": {}, "reason": {}, "challenge_id": {}, "short_circuited_by": {},
	"fail_closed": {}, "degraded_plugins": {}, "add_headers": {}, "set_headers": {}, "folder": {},
}

var (
	filterModeStagesOnce sync.Once
	filterModeStages     map[string]struct{}
)

// isFilterModeStage reports whether the core contract registry declares stage
// as a filter-mode hook.
func isFilterModeStage(stage string) bool {
	filterModeStagesOnce.Do(func() {
		filterModeStages = make(map[string]struct{})
		for id, entry := range contracts.CurrentCoreContracts("").Hooks {
			if entry.Mode == contracts.HookModeFilter {
				filterModeStages[id] = struct{}{}
			}
		}
	})
	_, ok := filterModeStages[stage]
	return ok
}

// mergeFilterIntoStageResponse runs the same-named filter pipeline for a
// filter-mode stage and merges the resulting object into the stage response. It
// returns ok=false when stage is not filter-mode or the filters produced no
// usable object, in which case the plain stage response is used.
func (s *Server) mergeFilterIntoStageResponse(ctx context.Context, stage string, req plugingo.HookRequest, resp plugingo.HookPipelineResponse, failClosed bool) (map[string]any, bool) {
	if !isFilterModeStage(stage) {
		return nil, false
	}
	hookName, _, _ := strings.Cut(stage, "@")
	if hookName == "" {
		return nil, false
	}
	var initial any = map[string]any{}
	if v, ok := req.Metadata[metadataFilterInitial]; ok && v != nil {
		initial = v
	}
	fRes, err := s.manager.ExecuteFilterPipeline(ctx, hookName, initial, req.Metadata, plugingo.HookContext{
		Domain:      req.Domain,
		MailboxAddr: req.SASLUser,
		Metadata:    req.Metadata,
	})
	if err != nil || len(fRes.Value) == 0 {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(fRes.Value, &out); err != nil || out == nil {
		return nil, false
	}
	if resp.Action == "" {
		resp.Action = "allow"
	}
	merged := hookResponseWithFailClosed(resp, failClosed)
	for k, v := range out {
		if _, reserved := stageResponseReservedKeys[k]; reserved {
			continue
		}
		merged[k] = v
	}
	return merged, true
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
	if !s.verifyHookSecret(r) {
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
	if !s.verifyHookSecret(r) {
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
	if !s.verifyControlSecret(r) {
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

// verifyHookSecret authenticates the milter-facing endpoints (hooks, filters,
// hook-actions, stage-policy) with the HOOK secret only.
func (s *Server) verifyHookSecret(r *http.Request) bool {
	return verifySecret(r, s.hookSecret)
}

// verifyControlSecret authenticates the control endpoints (call, actions,
// lifecycle) with the CONTROL secret only.
func (s *Server) verifyControlSecret(r *http.Request) bool {
	return verifySecret(r, s.controlSecret)
}

func verifySecret(r *http.Request, secret []byte) bool {
	if len(secret) == 0 {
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
	return subtle.ConstantTimeCompare([]byte(got), secret) == 1
}

// stagePolicyResponse is the body of GET /_internal/stage-policy.
type stagePolicyResponse struct {
	// FailClosedStages lists every stage with an enabled, approved
	// security_critical fail-closed hook.
	FailClosedStages []string `json:"fail_closed_stages"`
}

// handleStagePolicy lets the milters (which have no database) learn which stages
// must defer when this host is unreachable, even before they completed a hook
// call. It is a read-only, parameterless snapshot guarded by the HOOK secret.
func (s *Server) handleStagePolicy(w http.ResponseWriter, r *http.Request) {
	if !s.verifyHookSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, stagePolicyResponse{FailClosedStages: s.manager.FailClosedStages()})
}

// pluginNamespacePrefix is the external URL namespace of every plugin route:
// "/_plugin/<plugin_id>" + routes[].path. Plugins can only ever be reached
// below their own id, so they cannot shadow core routes or each other.
const pluginNamespacePrefix = "/_plugin/"

// pluginNamespaceIDPattern mirrors the manifest plugin id rule.
var pluginNamespaceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)

// splitPluginNamespace splits "/_plugin/<id>/<rest>" into the plugin id and
// the plugin-relative path ("/<rest>", or "/" when absent).
func splitPluginNamespace(p string) (pluginID, rel string, ok bool) {
	if !strings.HasPrefix(p, pluginNamespacePrefix) {
		return "", "", false
	}
	id, tail, _ := strings.Cut(strings.TrimPrefix(p, pluginNamespacePrefix), "/")
	if !pluginNamespaceIDPattern.MatchString(id) {
		return "", "", false
	}
	return id, "/" + tail, true
}

func isPluginNamespaceRequest(r *http.Request) bool {
	return r.URL.Path == "/_plugin" ||
		strings.HasPrefix(r.URL.Path, pluginNamespacePrefix) ||
		strings.HasPrefix(r.URL.RawPath, pluginNamespacePrefix)
}

func (s *Server) handlePluginRoute(w http.ResponseWriter, r *http.Request) {
	pluginID, rel, ok := splitPluginNamespace(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	match, ok := s.manager.MatchRoute(pluginID, rel)
	if !ok {
		http.NotFound(w, r)
		return
	}

	switch match.Route.Kind {
	case "static":
		s.serveStatic(w, r, match, rel)
	case "http":
		s.serveHTTP(w, r, match, rel)
	default:
		http.NotFound(w, r)
	}
}

// staticCSP builds the Content-Security-Policy of a static plugin route.
// frame-ancestors is deliberately absent so third-party containers can embed
// the page; sandbox is deliberately absent so the page keeps its own origin
// for same-origin fetches (the path namespace is the isolation boundary).
func staticCSP(extraScriptOrigins []string) string {
	script := "'self'"
	for _, origin := range extraScriptOrigins {
		origin = strings.TrimSpace(origin)
		// Reject anything that could smuggle extra directives or keywords.
		if origin == "" || strings.ContainsAny(origin, " \t\r\n;,'\"") {
			continue
		}
		script += " " + origin
	}
	return "default-src 'self'; script-src " + script +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'"
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, match RouteMatch, relPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	prefix := strings.TrimRight(match.Route.RelPath(), "/")
	rel := strings.TrimPrefix(relPath, prefix)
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

	// Security headers are set before any early return so 304 responses carry
	// them too. Revalidation (ETag + no-cache) replaces the old shared
	// max-age so a revoked or updated plugin is never served stale.
	h := w.Header()
	h.Set("Content-Security-Policy", staticCSP(match.Route.AllowedScriptOrigins))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-cache")

	if file.ETag != "" && r.Header.Get("If-None-Match") == file.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if file.ContentType != "" {
		h.Set("Content-Type", file.ContentType)
	}
	if file.ETag != "" {
		h.Set("ETag", file.ETag)
	}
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

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request, match RouteMatch, relPath string) {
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
		Method:   r.Method,
		Path:     relPath,
		BasePath: pluginNamespacePrefix + match.PluginID,
		Query:    r.URL.RawQuery,
		Headers:  flattenPluginRequestHeaders(r.Header),
		BodyB64:  bodyB64,
	})
	if err != nil {
		// The public namespace must not leak wasm/runtime internals; the
		// detail stays in the host log.
		s.logger.Warn("plugin http route failed", "plugin_id", match.PluginID, "path", relPath, "error", err)
		status := http.StatusBadGateway
		if errors.Is(err, ErrPluginNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": "plugin unavailable"})
		return
	}

	contentType := sanitizePluginHTTPHeaders(resp.Headers, w.Header().Set)
	w.Header().Set("Content-Type", contentType)
	status := resp.Status
	switch {
	case status <= 0:
		status = http.StatusOK
	case status < 200 || status > 599:
		// A misbehaving plugin must not be able to panic WriteHeader (<100,
		// >999) or emit interim 1xx statuses to the public client.
		s.logger.Warn("plugin returned invalid http status", "plugin_id", match.PluginID, "status", resp.Status)
		status = http.StatusBadGateway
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

// pluginRequestHeaderAllowlist is the only set of browser request headers
// forwarded to plugins (case-insensitive). Everything else — Cookie,
// Authorization, X-Forwarded-*, X-Urmail-* and any other identity-bearing or
// client-forgeable header — is dropped so a plugin can neither steal
// credentials nor be fooled by spoofed trust headers.
var pluginRequestHeaderAllowlist = map[string]struct{}{
	"content-type":      {},
	"content-length":    {},
	"accept":            {},
	"accept-language":   {},
	"user-agent":        {},
	"x-request-id":      {},
	"if-none-match":     {},
	"if-modified-since": {},
	"range":             {},
	"origin":            {},
	"referer":           {},
}

// flattenPluginRequestHeaders flattens an inbound browser request's headers
// for a plugin, keeping only allowlisted names. Outbound response headers use
// flattenHeaders instead.
func flattenPluginRequestHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(pluginRequestHeaderAllowlist))
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		if _, ok := pluginRequestHeaderAllowlist[strings.ToLower(k)]; !ok {
			continue
		}
		out[http.CanonicalHeaderKey(k)] = strings.Join(vals, ", ")
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
