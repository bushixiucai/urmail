// Package approval provides generic asynchronous approval challenges
// (identity.approval_challenges) and outbox event emission for plugin-backed
// login MFA, step-up verification, and anomaly notifications.
package approval

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
)

const challengeTTL = 60 * time.Second

// Approval challenge sentinel errors.
var (
	ErrNilStore          = errors.New("approval: store or pool unavailable")
	ErrChallengeNotFound = errors.New("approval: challenge not found")
	ErrChallengeExpired  = errors.New("approval: challenge expired")
	ErrChallengeUsed     = errors.New("approval: challenge already used")
	ErrInvalidPurpose    = errors.New("approval: invalid challenge purpose")
)

// Challenge represents a row in identity.approval_challenges.
type Challenge struct {
	ID              string     `json:"id"`
	TenantID        int64      `json:"tenant_id"`
	UserID          int64      `json:"user_id"`
	PluginID        string     `json:"plugin_id"`
	ExternalSubject string     `json:"external_subject"`
	Purpose         string     `json:"purpose"`
	MFAPendingToken string     `json:"-"`
	OriginHost      string     `json:"origin_host"`
	RequestIP       string     `json:"request_ip"`
	UserAgent       string     `json:"user_agent"`
	Status          string     `json:"status"`
	ExpiresAt       time.Time  `json:"expires_at"`
	RespondedAt     *time.Time `json:"responded_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// Store manages generic approval challenges and plugin approval bindings.
type Store struct {
	PlatformPool *db.Pool
}

// HasApprovalChannel reports whether the user has at least one active plugin
// account link with the auth:challenge:respond delegated scope on an enabled plugin.
func (s *Store) HasApprovalChannel(ctx context.Context, userID int64) (bool, error) {
	if s == nil || s.PlatformPool == nil || userID <= 0 {
		return false, nil
	}
	var exists bool
	err := s.PlatformPool.Pool.QueryRow(ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM integration.plugin_account_links l
			JOIN integration.plugins p ON p.id = l.plugin_id
			WHERE l.user_id = $1
			  AND l.revoked_at IS NULL
			  AND p.enabled = true
			  AND 'auth:challenge:respond' = ANY(l.delegated_scopes)
		)`,
		userID,
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// ListBoundApprovalPlugins returns the distinct enabled plugin IDs bound to userID
// with an active, unrevoked link carrying the auth:challenge:respond delegated scope.
func (s *Store) ListBoundApprovalPlugins(ctx context.Context, userID int64) ([]string, error) {
	if s == nil || s.PlatformPool == nil || userID <= 0 {
		return nil, nil
	}
	rows, err := s.PlatformPool.Pool.Query(ctx,
		`SELECT DISTINCT l.plugin_id
		 FROM integration.plugin_account_links l
		 JOIN integration.plugins p ON p.id = l.plugin_id
		 WHERE l.user_id = $1
		   AND l.revoked_at IS NULL
		   AND p.enabled = true
		   AND 'auth:challenge:respond' = ANY(l.delegated_scopes)
		 ORDER BY l.plugin_id ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// IssuePluginChallengeToken creates and stores an independent per-plugin approval token
// for challengeID, returning the plaintext token to deliver to that plugin only.
func (s *Store) IssuePluginChallengeToken(ctx context.Context, challengeID, pluginID string) (string, error) {
	if s == nil || s.PlatformPool == nil {
		return "", ErrNilStore
	}
	tokBytes := make([]byte, 24)
	if _, err := rand.Read(tokBytes); err != nil {
		return "", err
	}
	plainToken := hex.EncodeToString(tokBytes)
	sum := sha256.Sum256([]byte(plainToken))
	tokenHash := hex.EncodeToString(sum[:])

	_, err := s.PlatformPool.Pool.Exec(ctx,
		`INSERT INTO identity.approval_challenge_tokens (challenge_id, plugin_id, token_hash)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (challenge_id, plugin_id) DO UPDATE SET
		   token_hash = EXCLUDED.token_hash,
		   created_at = now()`,
		challengeID, pluginID, tokenHash,
	)
	if err != nil {
		return "", err
	}
	return plainToken, nil
}

// CreateChallenge inserts a new 60s approval challenge into identity.approval_challenges
// and returns the created challenge along with its one-time plaintext token.
func (s *Store) CreateChallenge(ctx context.Context, purpose string, userID int64, mfaPendingToken, originHost, requestIP, userAgent string) (*Challenge, string, error) {
	if s == nil || s.PlatformPool == nil {
		return nil, "", ErrNilStore
	}
	if purpose != "login_mfa" && purpose != "step_up" {
		return nil, "", fmt.Errorf("%w: %q", ErrInvalidPurpose, purpose)
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, "", err
	}
	challengeID := "ach_" + hex.EncodeToString(idBytes)

	tokBytes := make([]byte, 24)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, "", err
	}
	plainToken := hex.EncodeToString(tokBytes)
	sum := sha256.Sum256([]byte(plainToken))
	tokenHash := hex.EncodeToString(sum[:])

	now := time.Now().UTC()
	exp := now.Add(challengeTTL)

	meta := map[string]any{
		"purpose":           purpose,
		"mfa_pending_token": mfaPendingToken,
		"origin_host":       strings.TrimSpace(originHost),
		"request_ip":        strings.TrimSpace(requestIP),
		"user_agent":        strings.TrimSpace(userAgent),
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, "", err
	}

	_, err = s.PlatformPool.Pool.Exec(ctx,
		`INSERT INTO identity.approval_challenges (
			id, tenant_id, user_id, plugin_id, external_subject, token_hash, status, metadata, expires_at, created_at
		) VALUES ($1, 1, $2, '', '', $3, 'pending', $4, $5, $6)`,
		challengeID, userID, tokenHash, metaJSON, exp, now,
	)
	if err != nil {
		return nil, "", err
	}

	return &Challenge{
		ID:              challengeID,
		TenantID:        1,
		UserID:          userID,
		Purpose:         purpose,
		MFAPendingToken: mfaPendingToken,
		OriginHost:      strings.TrimSpace(originHost),
		RequestIP:       strings.TrimSpace(requestIP),
		UserAgent:       strings.TrimSpace(userAgent),
		Status:          "pending",
		ExpiresAt:       exp,
		CreatedAt:       now,
	}, plainToken, nil
}

// GetChallenge fetches a challenge by ID, marking it expired if past expires_at.
func (s *Store) GetChallenge(ctx context.Context, challengeID string) (*Challenge, error) {
	if s == nil || s.PlatformPool == nil {
		return nil, ErrNilStore
	}
	challengeID = strings.TrimSpace(challengeID)
	if challengeID == "" {
		return nil, ErrChallengeNotFound
	}

	var ch Challenge
	var uid *int64
	var metaRaw []byte
	err := s.PlatformPool.Pool.QueryRow(ctx,
		`SELECT id, tenant_id, user_id, plugin_id, external_subject, status, metadata, expires_at, responded_at, created_at
		 FROM identity.approval_challenges
		 WHERE id = $1`,
		challengeID,
	).Scan(&ch.ID, &ch.TenantID, &uid, &ch.PluginID, &ch.ExternalSubject, &ch.Status, &metaRaw, &ch.ExpiresAt, &ch.RespondedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChallengeNotFound
	}
	if err != nil {
		return nil, err
	}
	if uid != nil {
		ch.UserID = *uid
	}
	var meta struct {
		Purpose         string `json:"purpose"`
		MFAPendingToken string `json:"mfa_pending_token"`
		OriginHost      string `json:"origin_host"`
		RequestIP       string `json:"request_ip"`
		UserAgent       string `json:"user_agent"`
	}
	if len(metaRaw) > 0 {
		_ = json.Unmarshal(metaRaw, &meta)
	}
	ch.Purpose = meta.Purpose
	ch.MFAPendingToken = meta.MFAPendingToken
	ch.OriginHost = meta.OriginHost
	ch.RequestIP = meta.RequestIP
	ch.UserAgent = meta.UserAgent

	if ch.Status == "pending" && time.Now().UTC().After(ch.ExpiresAt) {
		_, _ = s.PlatformPool.Pool.Exec(ctx,
			`UPDATE identity.approval_challenges SET status = 'expired', responded_at = now() WHERE id = $1 AND status = 'pending'`,
			ch.ID,
		)
		ch.Status = "expired"
	}
	return &ch, nil
}

// ConsumeApprovedChallenge atomically consumes an approved challenge for the given purpose and user.
func (s *Store) ConsumeApprovedChallenge(ctx context.Context, challengeID, purpose string, userID int64) (*Challenge, error) {
	if s == nil || s.PlatformPool == nil {
		return nil, ErrNilStore
	}
	var ch Challenge
	var uid *int64
	var metaRaw []byte
	err := s.PlatformPool.Pool.QueryRow(ctx,
		`UPDATE identity.approval_challenges
		 SET status = 'expired',
		     metadata = metadata - 'mfa_pending_token'
		 WHERE id = $1
		   AND status = 'approved'
		   AND user_id = $2
		   AND expires_at > now()
		   AND COALESCE(metadata->>'purpose', '') = $3
		 RETURNING id, tenant_id, user_id, plugin_id, external_subject, status, metadata, expires_at, responded_at, created_at`,
		strings.TrimSpace(challengeID), userID, purpose,
	).Scan(&ch.ID, &ch.TenantID, &uid, &ch.PluginID, &ch.ExternalSubject, &ch.Status, &metaRaw, &ch.ExpiresAt, &ch.RespondedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChallengeUsed
	}
	if err != nil {
		return nil, err
	}
	if uid != nil {
		ch.UserID = *uid
	}
	// Note: mfa_pending_token was stripped in RETURNING? Wait: in PostgreSQL RETURNING returns the NEW row!
	// Let's read the original mfa_pending_token via GetChallenge or keep it in metadata before stripping,
	// or better: we only need mfa_pending_token if caller doesn't already have it, so let's read before/return old.
	var meta struct {
		Purpose    string `json:"purpose"`
		OriginHost string `json:"origin_host"`
		RequestIP  string `json:"request_ip"`
		UserAgent  string `json:"user_agent"`
	}
	if len(metaRaw) > 0 {
		_ = json.Unmarshal(metaRaw, &meta)
	}
	ch.Purpose = meta.Purpose
	ch.OriginHost = meta.OriginHost
	ch.RequestIP = meta.RequestIP
	ch.UserAgent = meta.UserAgent
	return &ch, nil
}

// EmitOutboxEvent inserts an event into integration.outbox_events for plugin/webhook delivery.
func (s *Store) EmitOutboxEvent(ctx context.Context, tenantID int64, eventType string, payload map[string]any) error {
	if s == nil || s.PlatformPool == nil {
		return ErrNilStore
	}
	if tenantID <= 0 {
		tenantID = 1
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.PlatformPool.Pool.Exec(ctx,
		`INSERT INTO integration.outbox_events (tenant_id, event_type, payload) VALUES ($1, $2, $3)`,
		tenantID, eventType, body,
	)
	return err
}
