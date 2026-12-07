// Package webhooks implements Standard Webhooks signing, verification, and
// retry backoff policies.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// MaxRetryWindow is the maximum duration over which failed webhook
	// deliveries are retried before the endpoint is disabled.
	MaxRetryWindow = 72 * time.Hour

	baseBackoff = 15 * time.Second
	maxBackoff  = 1 * time.Hour
)

// Sentinel errors returned by webhook signing and verification.
var (
	ErrEmptySecret      = errors.New("webhooks: empty secret")
	ErrEmptyMessageID   = errors.New("webhooks: empty message id")
	ErrMissingSignature = errors.New("webhooks: missing signature")
	ErrInvalidSignature = errors.New("webhooks: invalid signature")
	ErrTimestampSkew    = errors.New("webhooks: timestamp outside tolerance")
)

// Sign produces a Standard Webhooks v1 signature header value over
// "<msgID>.<unix_timestamp>.<payload>".
func Sign(secret []byte, msgID string, timestamp time.Time, payload []byte) (string, error) {
	if len(secret) == 0 {
		return "", ErrEmptySecret
	}
	if msgID == "" {
		return "", ErrEmptyMessageID
	}

	signed := fmt.Sprintf("%s.%d.%s", msgID, timestamp.Unix(), payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signed))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// Verify validates a Standard Webhooks signature header and timestamp against
// the current wall-clock time.
func Verify(secret []byte, msgID string, timestamp time.Time, payload []byte, header string, tolerance time.Duration) error {
	return VerifyAt(secret, msgID, timestamp, payload, header, tolerance, time.Now())
}

// VerifyAt validates a Standard Webhooks signature header and timestamp
// relative to now.
func VerifyAt(secret []byte, msgID string, timestamp time.Time, payload []byte, header string, tolerance time.Duration, now time.Time) error {
	if len(secret) == 0 {
		return ErrEmptySecret
	}
	if msgID == "" {
		return ErrEmptyMessageID
	}
	if strings.TrimSpace(header) == "" {
		return ErrMissingSignature
	}

	if tolerance > 0 {
		diff := now.Sub(timestamp)
		if diff < -tolerance || diff > tolerance {
			return ErrTimestampSkew
		}
	}

	expectedHeader, err := Sign(secret, msgID, timestamp, payload)
	if err != nil {
		return err
	}
	expectedSig, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(expectedHeader, "v1,"))
	if err != nil {
		return err
	}

	for _, part := range strings.Fields(header) {
		if !strings.HasPrefix(part, "v1,") {
			continue
		}
		gotSig, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(part, "v1,"))
		if err != nil {
			continue
		}
		if hmac.Equal(gotSig, expectedSig) {
			return nil
		}
	}

	return ErrInvalidSignature
}

// NextBackoff returns the capped exponential backoff duration for the given
// zero-based delivery attempt.
func NextBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return baseBackoff
	}
	if attempt >= 16 {
		return maxBackoff
	}
	d := baseBackoff << attempt
	if d <= 0 || d > maxBackoff {
		return maxBackoff
	}
	return d
}

// ShouldDisable reports whether webhook delivery has been failing for at least
// the 72-hour maximum retry window.
func ShouldDisable(firstFailedAt, now time.Time) bool {
	if firstFailedAt.IsZero() {
		return false
	}
	return now.Sub(firstFailedAt) >= MaxRetryWindow
}
