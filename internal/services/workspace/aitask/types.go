// Package aitask governs workspace AI tasks. Models and credentials remain with providers.
package aitask

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

// Task identifiers, payer types and destination types form the public contract.
const (
	Summary   = "summary@1"
	Translate = "translate@1"
	Improve   = "improve@1"
	Draft     = "draft@1"
	Classify  = "classify@1"
	Risk      = "risk@1"

	Company  = "company"
	Personal = "personal"
	Local    = "local"
	Cloud    = "cloud"
)

// Task errors distinguish permission, accounting, and execution outcomes.
var (
	ErrInvalid      = errors.New("ai: invalid request")
	ErrDenied       = errors.New("ai: access denied")
	ErrDisabled     = errors.New("ai: no enabled provider")
	ErrConsent      = errors.New("ai: cloud consent required")
	ErrBudget       = errors.New("ai: company budget exhausted")
	ErrBudgetImport = errors.New("ai: prior company budget limits must be imported")
	ErrConflict     = errors.New("ai: changed request for the same idempotency key")
	ErrDeleted      = errors.New("ai: content deleted")
	ErrReadOnly     = errors.New("ai: saved results require explicit regeneration")
	ErrProvider     = errors.New("ai: invalid provider response")
)

const maxAmount = int64(1<<53 - 1)

// Owner identifies an authenticated mailbox within its tenant.
type Owner struct {
	TenantID  int64
	MailboxID int64
}

// Message identifies the same source item in every entry point. For IMAP,
// Version must be UIDVALIDITY. Message-ID headers alone are not unique.
type Message struct {
	Source   string `json:"source"`
	Account  string `json:"account"`
	Folder   string `json:"folder"`
	NativeID string `json:"native_id"`
	Version  string `json:"version"`
}

func (m Message) key() (string, error) {
	if !validText(m.Source, 64) || !validText(m.Account, 256) || !validText(m.NativeID, 1024) || len(m.Folder) > 1024 || len(m.Version) > 256 ||
		(m.Source == "imap" && (m.Folder == "" || m.Version == "")) {
		return "", ErrInvalid
	}
	b, _ := json.Marshal(m)
	return digest(b), nil
}

func digest(b []byte) string {
	v := sha256.Sum256(b)
	return hex.EncodeToString(v[:])
}

func validText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= limit && !strings.ContainsRune(s, 0)
}

// IsTask reports whether the core supports the versioned task.
func IsTask(t string) bool {
	switch t {
	case Summary, Translate, Improve, Draft, Classify, Risk:
		return true
	}
	return false
}

// Input holds authorized user content for one task.
type Input struct {
	Subject        string `json:"subject,omitempty"`
	From           string `json:"from,omitempty"`
	Body           string `json:"body,omitempty"`
	Draft          string `json:"draft,omitempty"`
	Instruction    string `json:"instruction,omitempty"`
	TargetLanguage string `json:"target_language,omitempty"`
}

// RunRequest contains authorized input. The handler supplies a source-backed
// message body after checking the mailbox; it must never trust a caller-supplied
// mailbox ID or accept a Telegram chat ID as a mailbox principal.
type RunRequest struct {
	Owner      Owner
	Task       string
	Message    *Message
	Input      Input
	RequestID  string
	Regenerate bool
}

func (r RunRequest) identity() (key, op, hash string, err error) {
	if r.Owner.TenantID <= 0 || r.Owner.MailboxID <= 0 || !IsTask(r.Task) || len(r.Input.Subject) > 1000 || len(r.Input.From) > 1000 || len(r.Input.Body) > 65536 || len(r.Input.Draft) > 65536 || len(r.Input.Instruction) > 4000 || len(r.Input.TargetLanguage) > 64 {
		return "", "", "", ErrInvalid
	}
	if r.Message != nil {
		if key, err = r.Message.key(); err != nil {
			return "", "", "", err
		}
	}
	if r.Task == Summary && key == "" {
		return "", "", "", ErrInvalid
	}
	if r.Task != Summary && r.Regenerate {
		return "", "", "", ErrInvalid
	}
	if r.Task == Summary && !r.Regenerate {
		if r.Input.Instruction != "" {
			return "", "", "", ErrInvalid
		}
		return key, "summary-" + key, key, nil
	}
	if !validText(r.RequestID, 128) {
		return "", "", "", ErrInvalid
	}
	// The client key applies across tasks and arguments within this mailbox.
	b, _ := json.Marshal([]any{r.Task, key, r.Input, r.Regenerate})
	return key, "request-" + digest([]byte(r.RequestID)), digest(b), nil
}

func validateInput(task string, in Input) error {
	if task == Draft || task == Improve {
		if strings.TrimSpace(in.Draft) == "" && strings.TrimSpace(in.Body) == "" && (task != Draft || strings.TrimSpace(in.Instruction) == "") {
			return ErrInvalid
		}
	} else if strings.TrimSpace(in.Body) == "" {
		return ErrInvalid
	}
	if task == Translate && !validText(in.TargetLanguage, 64) {
		return ErrInvalid
	}
	return nil
}

// Resolution binds the destination, payer, revision and maximum usage for a call.
type Resolution struct {
	Locality       string `json:"locality"`
	Payer          string `json:"payer"`
	ConfigRevision string `json:"config_revision"`
	MaxTokens      int64  `json:"max_tokens"`
	MaxCostMicros  int64  `json:"max_cost_micros"`
	// A cost cap can only be enforced when a provider supplies a known bound.
	CostKnown bool `json:"cost_known"`
}

func (r Resolution) valid() bool {
	return (r.Locality == Local || r.Locality == Cloud) && (r.Payer == Company || r.Payer == Personal) && validText(r.ConfigRevision, 256) && r.MaxTokens > 0 && r.MaxTokens <= maxAmount && r.MaxCostMicros >= 0 && r.MaxCostMicros <= maxAmount
}

// Receipt reports the outcome the provider can prove for a dispatched operation.
type Receipt struct {
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result,omitempty"`
	Tokens     int64           `json:"tokens"`
	CostMicros int64           `json:"cost_micros"`
}

// Provider performs a content-free preflight. The provider host binds the returned
// configuration revision and locality to the eventual Execute call.
// Reconcile must inspect the existing receipt, never execute the operation.
type Provider interface {
	Resolve(context.Context, Owner, string, string, int) (Resolution, error)
	Execute(context.Context, Owner, string, string, string, Resolution, Input) (Receipt, error)
	Reconcile(context.Context, Owner, string, string, string) (Receipt, error)
}

// Access checks scope, membership and permission to read the referenced item.
// The check must run again on a retry; nil access always fails closed.
type Access func(context.Context, Owner, string, string, *Message) (bool, error)

// Outcome returns the persisted status and any available task result.
type Outcome struct {
	OperationID string          `json:"operation_id"`
	Status      string          `json:"status"`
	Result      json.RawMessage `json:"result,omitempty"`
}

// Budget limits company calls, tokens and cost in micros per UTC day.
type Budget struct {
	Calls      int64 `json:"calls"`
	Tokens     int64 `json:"tokens"`
	CostMicros int64 `json:"cost_micros"`
}

func validateResult(task string, raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 128*1024 {
		return false
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return false
	}
	str := func(k string) bool {
		var s string
		return json.Unmarshal(v[k], &s) == nil && strings.TrimSpace(s) != ""
	}
	items := func(k string) bool { var a []string; return json.Unmarshal(v[k], &a) == nil && len(a) > 0 }
	score := func(k string) bool {
		var n *float64
		return json.Unmarshal(v[k], &n) == nil && n != nil && !math.IsNaN(*n) && *n >= 0 && *n <= 1
	}
	switch task {
	case Summary:
		return items("bullets")
	case Translate:
		return str("translated_text")
	case Improve:
		return str("revised_text")
	case Draft:
		return str("body")
	case Classify:
		return str("category") && score("confidence")
	case Risk:
		var level string
		if json.Unmarshal(v["risk_level"], &level) != nil {
			return false
		}
		return score("score") && (level == "low" || level == "medium" || level == "high" || level == "critical")
	}
	return false
}
