package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/platform/resourcetoken"
	"github.com/bushixiucai/urmail/internal/services/integration/push"
	mailsync "github.com/bushixiucai/urmail/internal/services/mailbox/sync"
)

const (
	// HeaderMinClientVersion is returned on all /api/client/v1 responses for version negotiation.
	HeaderMinClientVersion = "X-Min-Client-Version"
	// HeaderClientVersion is optionally sent by clients to advertise their semantic version.
	HeaderClientVersion = "X-Client-Version"
	// HeaderIdempotencyKey is required on POST /sync/batch.
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderIdempotencyReplayed indicates whether a POST /sync/batch response came from cache.
	HeaderIdempotencyReplayed = "X-Idempotency-Replayed"

	defaultMinClientVersion = "1.0.0"
	defaultDeltaLimit       = 100
	maxDeltaLimit           = 500
	maxBatchOperations      = 200
)

var (
	// ErrDeviceNotFound is returned by ClientDeviceStore.DeleteDevice when a device
	// does not exist under the caller's profile.
	ErrDeviceNotFound = errors.New("client_bff: device not found")
)

// DeltaQuery describes a parsed GET /sync/delta request.
type DeltaQuery struct {
	ProfileID int64
	Cursor    *mailsync.CompositeCursor
	Limit     int
	AccountID int64
	Folder    string
}

// AccountSyncState describes per-account sync status in SyncDeltaResponse.
type AccountSyncState struct {
	LinkedAccountID int64  `json:"linked_account_id"`
	Provider        string `json:"provider"`
	DisplayAddress  string `json:"display_address,omitempty"`
	ResetRequired   bool   `json:"reset_required"`
	ResetReason     string `json:"reset_reason,omitempty"`
}

// SyncChangeItem represents a single message metadata delta entry.
type SyncChangeItem struct {
	LinkedAccountID int64     `json:"linked_account_id"`
	Provider        string    `json:"provider"`
	MessageID       string    `json:"message_id"`
	Folder          string    `json:"folder"`
	UID             int64     `json:"uid,omitempty"`
	ModSeq          int64     `json:"modseq"`
	Subject         string    `json:"subject,omitempty"`
	From            string    `json:"from,omitempty"`
	Snippet         string    `json:"snippet,omitempty"`
	Flags           []string  `json:"flags,omitempty"`
	Deleted         bool      `json:"deleted"`
	ReceivedAt      time.Time `json:"received_at"`
}

// DeltaResult is returned by ClientSyncBackend.Delta.
type DeltaResult struct {
	ResetRequired bool
	Accounts      []AccountSyncState
	Changes       []SyncChangeItem
	HasMore       bool
	NextCursor    mailsync.CompositeCursor
	ServerTime    time.Time
}

// SyncDeltaResponse is the wire JSON response for GET /sync/delta.
type SyncDeltaResponse struct {
	AccountProfileID int64              `json:"account_profile_id"`
	Cursor           string             `json:"cursor,omitempty"`
	NextCursor       string             `json:"next_cursor"`
	HasMore          bool               `json:"has_more"`
	ResetRequired    bool               `json:"reset_required"`
	Accounts         []AccountSyncState `json:"accounts"`
	Changes          []SyncChangeItem   `json:"changes"`
	ServerTime       time.Time          `json:"server_time"`
}

// SyncBatchOperation represents a single offline mutation in POST /sync/batch.
type SyncBatchOperation struct {
	OpID            string `json:"op_id"`
	LinkedAccountID int64  `json:"linked_account_id"`
	MessageID       string `json:"message_id"`
	Action          string `json:"action"`
	TargetFolder    string `json:"target_folder,omitempty"`
	ExpectedModSeq  int64  `json:"expected_modseq,omitempty"`
	ClientTS        string `json:"client_ts,omitempty"`
}

// SyncBatchRequest is the request payload for POST /sync/batch.
type SyncBatchRequest struct {
	AccountProfileID int64                `json:"account_profile_id,omitempty"`
	Operations       []SyncBatchOperation `json:"operations"`
}

// SyncBatchOperationResult reports the server-authoritative outcome of one operation.
type SyncBatchOperationResult struct {
	OpID         string   `json:"op_id"`
	Status       string   `json:"status"`
	ServerModSeq int64    `json:"server_modseq,omitempty"`
	ServerFolder string   `json:"server_folder,omitempty"`
	ServerFlags  []string `json:"server_flags,omitempty"`
	ErrorCode    string   `json:"error_code,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

// BatchResult is returned by ClientSyncBackend.ApplyBatch.
type BatchResult struct {
	Applied    int
	Results    []SyncBatchOperationResult
	NextCursor mailsync.CompositeCursor
}

// SyncBatchResponse is the wire JSON response for POST /sync/batch.
type SyncBatchResponse struct {
	AccountProfileID int64                      `json:"account_profile_id"`
	Applied          int                        `json:"applied"`
	Results          []SyncBatchOperationResult `json:"results"`
	NextCursor       string                     `json:"next_cursor,omitempty"`
}

// EventsTicketRequest is the optional request body for POST /events/ticket.
type EventsTicketRequest struct {
	Transport        string `json:"transport,omitempty"`
	AccountProfileID int64  `json:"account_profile_id,omitempty"`
}

// EventsTicketResponse is returned by POST /events/ticket.
type EventsTicketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresIn int64     `json:"expires_in"`
	ExpiresAt time.Time `json:"expires_at"`
	Transport string    `json:"transport"`
	Origin    string    `json:"origin"`
}

// RegisterDeviceRequest is the request payload for POST /devices.
type RegisterDeviceRequest struct {
	AccountProfileID int64  `json:"account_profile_id,omitempty"`
	DeviceID         string `json:"device_id"`
	Platform         string `json:"platform"`
	DeviceName       string `json:"device_name,omitempty"`
	AppVersion       string `json:"app_version,omitempty"`
	PushProvider     string `json:"push_provider"`
	PushToken        string `json:"push_token,omitempty"`
	EndpointURL      string `json:"endpoint_url,omitempty"`
}

// DeviceRegistration is returned by POST /devices.
type DeviceRegistration struct {
	AccountProfileID int64     `json:"account_profile_id"`
	DeviceID         string    `json:"device_id"`
	Platform         string    `json:"platform"`
	DeviceName       string    `json:"device_name,omitempty"`
	AppVersion       string    `json:"app_version,omitempty"`
	PushProvider     string    `json:"push_provider"`
	RegisteredAt     time.Time `json:"registered_at"`
}

// ClientEvent represents a real-time SSE event pushed to a subscribed client.
type ClientEvent struct {
	Event string
	Data  any
}

// ClientSyncBackend executes delta queries and offline batch mutations for a profile.
type ClientSyncBackend interface {
	Delta(ctx context.Context, query DeltaQuery) (DeltaResult, error)
	ApplyBatch(ctx context.Context, profileID int64, ops []SyncBatchOperation) (BatchResult, error)
}

// ClientDeviceStore persists device registrations for wake push delivery.
type ClientDeviceStore interface {
	RegisterDevice(ctx context.Context, profileID int64, req RegisterDeviceRequest) (DeviceRegistration, error)
	DeleteDevice(ctx context.Context, profileID int64, deviceID string) error
}

// ClientEventBroker streams real-time profile events for GET /events.
type ClientEventBroker interface {
	Subscribe(ctx context.Context, profileID int64) (<-chan ClientEvent, func())
}

// ClientBFFDeps configures a ClientBFFHandler.
type ClientBFFDeps struct {
	CursorCodec      *mailsync.Codec
	TicketSigner     *resourcetoken.Signer
	SyncBackend      ClientSyncBackend
	DeviceStore      ClientDeviceStore
	EventBroker      ClientEventBroker
	IdempotencyStore IdempotencyBackend
	MinClientVersion string
	Now              func() time.Time
}

// ClientBFFHandler implements /api/client/v1 routes.
type ClientBFFHandler struct {
	cursorCodec      *mailsync.Codec
	ticketSigner     *resourcetoken.Signer
	syncBackend      ClientSyncBackend
	deviceStore      ClientDeviceStore
	eventBroker      ClientEventBroker
	idempotency      IdempotencyBackend
	minClientVersion string
	now              func() time.Time
}

// NewClientBFFHandler constructs a ClientBFFHandler.
func NewClientBFFHandler(deps ClientBFFDeps) (*ClientBFFHandler, error) {
	if deps.CursorCodec == nil {
		return nil, errors.New("client_bff: CursorCodec is required")
	}
	if deps.TicketSigner == nil {
		return nil, errors.New("client_bff: TicketSigner is required")
	}
	if deps.SyncBackend == nil {
		return nil, errors.New("client_bff: SyncBackend is required")
	}
	if deps.DeviceStore == nil {
		return nil, errors.New("client_bff: DeviceStore is required")
	}

	minVer := strings.TrimSpace(deps.MinClientVersion)
	if minVer == "" {
		minVer = defaultMinClientVersion
	}
	if _, err := parseSemver(minVer); err != nil {
		return nil, fmt.Errorf("client_bff: invalid MinClientVersion %q: %w", minVer, err)
	}

	idem := deps.IdempotencyStore
	if idem == nil {
		idem = newIdempotencyStore()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &ClientBFFHandler{
		cursorCodec:      deps.CursorCodec,
		ticketSigner:     deps.TicketSigner,
		syncBackend:      deps.SyncBackend,
		deviceStore:      deps.DeviceStore,
		eventBroker:      deps.EventBroker,
		idempotency:      idem,
		minClientVersion: minVer,
		now:              nowFn,
	}, nil
}

// RegisterRoutes mounts the /api/client/v1 endpoints onto rg.
func (h *ClientBFFHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.Use(h.versionNegotiationMiddleware())
	rg.GET("/sync/delta", h.handleSyncDelta)
	rg.POST("/sync/batch", h.handleSyncBatch)
	rg.POST("/events/ticket", h.handleEventsTicket)
	rg.GET("/events", h.handleEventsStream)
	rg.POST("/devices", h.handleRegisterDevice)
	rg.DELETE("/devices/:device_id", h.handleDeleteDevice)
}

func (h *ClientBFFHandler) versionNegotiationMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header(HeaderMinClientVersion, h.minClientVersion)
		raw := strings.TrimSpace(c.GetHeader(HeaderClientVersion))
		if raw != "" {
			clientVer, err := parseSemver(raw)
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_CLIENT_VERSION", "Bad Request", "invalid X-Client-Version header"))
				c.Abort()
				return
			}
			minVer, _ := parseSemver(h.minClientVersion)
			if compareSemver(clientVer, minVer) < 0 {
				problem.Write(c, problem.New(
					http.StatusUpgradeRequired,
					"CLIENT_UPGRADE_REQUIRED",
					"Upgrade Required",
					fmt.Sprintf("client version %s is below minimum supported version %s", raw, h.minClientVersion),
				))
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

func (h *ClientBFFHandler) handleSyncDelta(c *gin.Context) {
	p, ok := requireClientProfilePrincipal(c)
	if !ok {
		return
	}

	if rawProfileID := strings.TrimSpace(c.Query("account_profile_id")); rawProfileID != "" {
		pid, err := strconv.ParseInt(rawProfileID, 10, 64)
		if err != nil || pid <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_PROFILE_ID", "Bad Request", "invalid account_profile_id"))
			return
		}
		if pid != p.AccountProfileID {
			problem.Write(c, problem.Forbidden("PROFILE_MISMATCH", "Forbidden", "cross-profile access is forbidden"))
			return
		}
	}

	var decodedCursor *mailsync.CompositeCursor
	rawCursor := strings.TrimSpace(c.Query("cursor"))
	if rawCursor != "" {
		cur, err := h.cursorCodec.DecodeForProfile(rawCursor, p.AccountProfileID)
		if err != nil {
			if errors.Is(err, mailsync.ErrProfileMismatch) {
				problem.Write(c, problem.Forbidden("PROFILE_MISMATCH", "Forbidden", "cursor belongs to a different account profile"))
				return
			}
			problem.Write(c, problem.BadRequest("INVALID_CURSOR", "Bad Request", "invalid or tampered composite cursor"))
			return
		}
		decodedCursor = &cur
	}

	limit := defaultDeltaLimit
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxDeltaLimit {
			problem.Write(c, problem.BadRequest("INVALID_LIMIT", "Bad Request", "limit must be between 1 and 500"))
			return
		}
		limit = parsed
	}

	var accountID int64
	if rawAccountID := strings.TrimSpace(c.Query("account_id")); rawAccountID != "" {
		parsed, err := strconv.ParseInt(rawAccountID, 10, 64)
		if err != nil || parsed <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_ACCOUNT_ID", "Bad Request", "invalid account_id"))
			return
		}
		accountID = parsed
	}

	res, err := h.syncBackend.Delta(c.Request.Context(), DeltaQuery{
		ProfileID: p.AccountProfileID,
		Cursor:    decodedCursor,
		Limit:     limit,
		AccountID: accountID,
		Folder:    strings.TrimSpace(c.Query("folder")),
	})
	if err != nil {
		problem.Write(c, problem.InternalError("SYNC_DELTA_FAILED", "Internal Server Error", err.Error()))
		return
	}

	nextCur := res.NextCursor
	if nextCur.AccountProfileID == 0 {
		nextCur.AccountProfileID = p.AccountProfileID
	}
	if nextCur.Version == 0 {
		nextCur.Version = mailsync.CursorVersionV1
	}
	encodedNext, err := h.cursorCodec.Encode(nextCur)
	if err != nil {
		problem.Write(c, problem.InternalError("CURSOR_ENCODE_FAILED", "Internal Server Error", err.Error()))
		return
	}

	accounts := res.Accounts
	if accounts == nil {
		accounts = []AccountSyncState{}
	}
	changes := res.Changes
	if changes == nil {
		changes = []SyncChangeItem{}
	}
	serverTime := res.ServerTime
	if serverTime.IsZero() {
		serverTime = h.now().UTC()
	}

	c.JSON(http.StatusOK, SyncDeltaResponse{
		AccountProfileID: p.AccountProfileID,
		Cursor:           rawCursor,
		NextCursor:       encodedNext,
		HasMore:          res.HasMore,
		ResetRequired:    res.ResetRequired,
		Accounts:         accounts,
		Changes:          changes,
		ServerTime:       serverTime,
	})
}

func (h *ClientBFFHandler) handleSyncBatch(c *gin.Context) {
	p, ok := requireClientProfilePrincipal(c)
	if !ok {
		return
	}

	idemKey := strings.TrimSpace(c.GetHeader(HeaderIdempotencyKey))
	if idemKey == "" {
		problem.Write(c, problem.BadRequest("MISSING_IDEMPOTENCY_KEY", "Bad Request", "Idempotency-Key header is required"))
		return
	}
	if len(idemKey) > 128 {
		problem.Write(c, problem.BadRequest("INVALID_IDEMPOTENCY_KEY", "Bad Request", "Idempotency-Key must be at most 128 characters"))
		return
	}

	scopedKey := fmt.Sprintf("client_bff:batch:%d:%s", p.AccountProfileID, idemKey)
	if status, cachedBody, hit := h.idempotency.Get(c.Request.Context(), scopedKey); hit {
		c.Header(HeaderIdempotencyReplayed, "true")
		c.Data(status, "application/json; charset=utf-8", cachedBody)
		return
	}

	var req SyncBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if req.AccountProfileID > 0 && req.AccountProfileID != p.AccountProfileID {
		problem.Write(c, problem.Forbidden("PROFILE_MISMATCH", "Forbidden", "cross-profile batch mutation is forbidden"))
		return
	}
	if len(req.Operations) == 0 || len(req.Operations) > maxBatchOperations {
		problem.Write(c, problem.BadRequest("INVALID_BATCH", "Bad Request", "operations must contain between 1 and 200 items"))
		return
	}
	for _, op := range req.Operations {
		if strings.TrimSpace(op.OpID) == "" || op.LinkedAccountID <= 0 || strings.TrimSpace(op.MessageID) == "" || !isValidBatchAction(op.Action) {
			problem.Write(c, problem.BadRequest("INVALID_OPERATION", "Bad Request", "invalid batch operation fields"))
			return
		}
	}

	res, err := h.syncBackend.ApplyBatch(c.Request.Context(), p.AccountProfileID, req.Operations)
	if err != nil {
		problem.Write(c, problem.InternalError("SYNC_BATCH_FAILED", "Internal Server Error", err.Error()))
		return
	}

	var nextCursorToken string
	if res.NextCursor.AccountProfileID > 0 {
		nextCursorToken, err = h.cursorCodec.Encode(res.NextCursor)
		if err != nil {
			problem.Write(c, problem.InternalError("CURSOR_ENCODE_FAILED", "Internal Server Error", err.Error()))
			return
		}
	}

	results := res.Results
	if results == nil {
		results = []SyncBatchOperationResult{}
	}
	resp := SyncBatchResponse{
		AccountProfileID: p.AccountProfileID,
		Applied:          res.Applied,
		Results:          results,
		NextCursor:       nextCursorToken,
	}
	body, err := json.Marshal(resp)
	if err != nil {
		problem.Write(c, problem.InternalError("RESPONSE_ENCODE_FAILED", "Internal Server Error", err.Error()))
		return
	}

	h.idempotency.Put(c.Request.Context(), scopedKey, p.TenantID, http.StatusOK, body)
	c.Header(HeaderIdempotencyReplayed, "false")
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func (h *ClientBFFHandler) handleEventsTicket(c *gin.Context) {
	p, ok := requireClientProfilePrincipal(c)
	if !ok {
		return
	}

	origin := strings.TrimSpace(c.GetHeader("Origin"))
	if origin == "" {
		problem.Write(c, problem.BadRequest("MISSING_ORIGIN", "Bad Request", "Origin header is required"))
		return
	}

	var req EventsTicketRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
			return
		}
	}
	if req.AccountProfileID > 0 && req.AccountProfileID != p.AccountProfileID {
		problem.Write(c, problem.Forbidden("PROFILE_MISMATCH", "Forbidden", "cross-profile event ticket is forbidden"))
		return
	}

	transport := strings.TrimSpace(req.Transport)
	if transport == "" {
		transport = "sse"
	}
	if transport != "sse" && transport != "ws" {
		problem.Write(c, problem.BadRequest("INVALID_TRANSPORT", "Bad Request", "transport must be sse or ws"))
		return
	}

	subType := p.SubType
	if subType == "" {
		subType = principal.SubTypeMailbox
	}
	now := h.now().UTC()
	exp := now.Add(resourcetoken.DefaultTicketTTL)
	ticket, err := h.ticketSigner.SignStreamTicket(resourcetoken.StreamTicket{
		SubType:          subType,
		UserID:           p.UserID,
		MailboxID:        p.MailboxID,
		AccountProfileID: p.AccountProfileID,
		Origin:           origin,
		IssuedAt:         now.Unix(),
		ExpiresAt:        exp.Unix(),
	})
	if err != nil {
		problem.Write(c, problem.InternalError("TICKET_SIGN_FAILED", "Internal Server Error", err.Error()))
		return
	}

	c.JSON(http.StatusCreated, EventsTicketResponse{
		Ticket:    ticket,
		ExpiresIn: int64(resourcetoken.DefaultTicketTTL.Seconds()),
		ExpiresAt: exp,
		Transport: transport,
		Origin:    origin,
	})
}

func (h *ClientBFFHandler) handleEventsStream(c *gin.Context) {
	rawTicket := strings.TrimSpace(c.Query("ticket"))
	if rawTicket == "" {
		problem.Write(c, problem.Unauthorized("MISSING_TICKET", "Unauthorized", "ticket query parameter is required"))
		return
	}
	origin := strings.TrimSpace(c.GetHeader("Origin"))
	if origin == "" {
		problem.Write(c, problem.Forbidden("MISSING_ORIGIN", "Forbidden", "Origin header is required"))
		return
	}

	ticket, err := h.ticketSigner.ConsumeStreamTicket(rawTicket, origin, h.now().UTC())
	if err != nil {
		switch {
		case errors.Is(err, resourcetoken.ErrOriginMismatch):
			problem.Write(c, problem.Forbidden("ORIGIN_MISMATCH", "Forbidden", "Origin does not match stream ticket"))
		case errors.Is(err, resourcetoken.ErrTicketReplayed):
			problem.Write(c, problem.Unauthorized("TICKET_REPLAYED", "Unauthorized", "stream ticket has already been consumed"))
		case errors.Is(err, resourcetoken.ErrExpiredToken):
			problem.Write(c, problem.Unauthorized("TICKET_EXPIRED", "Unauthorized", "stream ticket expired"))
		default:
			problem.Write(c, problem.Unauthorized("INVALID_TICKET", "Unauthorized", "invalid stream ticket"))
		}
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Status(http.StatusOK)

	writeSSEEvent(c.Writer, "connected", map[string]any{
		"account_profile_id": ticket.AccountProfileID,
		"sub_type":           ticket.SubType,
	})
	c.Writer.Flush()

	if h.eventBroker == nil {
		return
	}

	ch, unsubscribe := h.eventBroker.Subscribe(c.Request.Context(), ticket.AccountProfileID)
	defer unsubscribe()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			writeSSEEvent(c.Writer, ev.Event, ev.Data)
			c.Writer.Flush()
		}
	}
}

func (h *ClientBFFHandler) handleRegisterDevice(c *gin.Context) {
	p, ok := requireClientProfilePrincipal(c)
	if !ok {
		return
	}

	var req RegisterDeviceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if req.AccountProfileID > 0 && req.AccountProfileID != p.AccountProfileID {
		problem.Write(c, problem.Forbidden("PROFILE_MISMATCH", "Forbidden", "cross-profile device registration is forbidden"))
		return
	}
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	if req.DeviceID == "" || len(req.DeviceID) > 128 {
		problem.Write(c, problem.BadRequest("INVALID_DEVICE_ID", "Bad Request", "device_id must be 1..128 characters"))
		return
	}
	if !isValidDevicePlatform(req.Platform) {
		problem.Write(c, problem.BadRequest("INVALID_PLATFORM", "Bad Request", "unsupported device platform"))
		return
	}
	if !isValidPushProvider(req.PushProvider) {
		problem.Write(c, problem.BadRequest("INVALID_PUSH_PROVIDER", "Bad Request", "unsupported push_provider"))
		return
	}

	reg, err := h.deviceStore.RegisterDevice(c.Request.Context(), p.AccountProfileID, req)
	if err != nil {
		problem.Write(c, problem.InternalError("DEVICE_REGISTER_FAILED", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusCreated, reg)
}

func (h *ClientBFFHandler) handleDeleteDevice(c *gin.Context) {
	p, ok := requireClientProfilePrincipal(c)
	if !ok {
		return
	}

	deviceID := strings.TrimSpace(c.Param("device_id"))
	if deviceID == "" {
		problem.Write(c, problem.BadRequest("INVALID_DEVICE_ID", "Bad Request", "device_id is required"))
		return
	}

	err := h.deviceStore.DeleteDevice(c.Request.Context(), p.AccountProfileID, deviceID)
	if err != nil {
		if errors.Is(err, ErrDeviceNotFound) {
			problem.Write(c, problem.NotFound("DEVICE_NOT_FOUND", "Not Found", "device not found"))
			return
		}
		problem.Write(c, problem.InternalError("DEVICE_DELETE_FAILED", "Internal Server Error", err.Error()))
		return
	}
	c.Status(http.StatusNoContent)
}

func requireClientProfilePrincipal(c *gin.Context) (principal.Principal, bool) {
	p, ok := principal.FromContext(c.Request.Context())
	if !ok {
		problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "authentication required"))
		return principal.Principal{}, false
	}
	if p.AccountProfileID <= 0 {
		problem.Write(c, problem.Forbidden("PROFILE_REQUIRED", "Forbidden", "account_profile_id is required"))
		return principal.Principal{}, false
	}
	return p, true
}

func isValidBatchAction(action string) bool {
	switch action {
	case "mark_read", "mark_unread", "flag", "unflag", "move", "delete", "archive":
		return true
	default:
		return false
	}
}

func isValidDevicePlatform(platform string) bool {
	switch platform {
	case "ios", "android", "macos", "windows", "linux":
		return true
	default:
		return false
	}
}

func isValidPushProvider(provider string) bool {
	switch provider {
	case push.ProviderNone, push.ProviderRelay, push.ProviderUnifiedPush, push.ProviderAPNs, push.ProviderFCM:
		return true
	default:
		return false
	}
}

type semver [3]int

func parseSemver(raw string) (semver, error) {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(raw, "-+"); idx != -1 {
		raw = raw[:idx]
	}
	parts := strings.Split(raw, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, errors.New("expected major.minor[.patch]")
	}
	var out semver
	for i, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 {
			return semver{}, errors.New("invalid numeric component")
		}
		out[i] = v
	}
	return out, nil
}

func compareSemver(a, b semver) int {
	for i := range 3 {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func writeSSEEvent(w io.Writer, event string, data any) {
	if event == "" {
		event = "message"
	}
	b, err := json.Marshal(data)
	if err != nil {
		b = []byte("{}")
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(b))
}
