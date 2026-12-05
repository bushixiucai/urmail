// Package telegrambridge implements the urmaild-side bridge for the single
// platform-wide Telegram Bot plugin: internal auth, PostgreSQL persistence,
// real IMAP/SMTP/AI operations, background IMAP watcher, and Push MFA.
package telegrambridge

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// HeaderPluginSecret is the shared internal secret header sent by the
	// telegram-bot plugin container or local gateway to urmaild internal routes.
	HeaderPluginSecret = "X-UrMail-Plugin-Secret"

	internalSecretDomain = "urmail-plugin-internal-v1"
)

// DeriveInternalSecret returns explicit when non-empty; otherwise it derives a
// deterministic hex secret via HMAC-SHA256(principalSecret, "urmail-plugin-internal-v1").
// Returns "" when both inputs are empty.
func DeriveInternalSecret(explicit, principalSecret string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	p := strings.TrimSpace(principalSecret)
	if p == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(p))
	_, _ = mac.Write([]byte(internalSecretDomain))
	return hex.EncodeToString(mac.Sum(nil))
}

// DecryptPlatformConfig decrypts integration.plugins.platform_config_encrypted
// using AES-256-GCM with sha256(pepper), matching gateway/bootstrap.go.
func DecryptPlatformConfig(encrypted, pepper string) (map[string]any, error) {
	enc := strings.TrimSpace(encrypted)
	if enc == "" {
		return map[string]any{}, nil
	}
	if strings.TrimSpace(pepper) == "" {
		return nil, errors.New("telegrambridge: pepper is required to decrypt platform config")
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, fmt.Errorf("telegrambridge: invalid base64 config: %w", err)
	}
	key := sha256.Sum256([]byte(pepper))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("telegrambridge: ciphertext too short")
	}
	nonce, data := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return nil, fmt.Errorf("telegrambridge: decrypt platform config: %w", err)
	}
	if len(plain) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("telegrambridge: unmarshal platform config: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// RequireInternalAuth verifies that the caller originates from loopback (127.0.0.1/::1)
// unless devMode is true, AND presents a matching X-UrMail-Plugin-Secret header
// compared in constant time. Fails closed when secret is empty.
func RequireInternalAuth(secret string, devMode bool) gin.HandlerFunc {
	expected := []byte(strings.TrimSpace(secret))
	return func(c *gin.Context) {
		if len(expected) == 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "INTERNAL_AUTH_UNCONFIGURED"},
			})
			return
		}
		if !devMode && !isLoopbackRequest(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{"code": "LOOPBACK_REQUIRED"},
			})
			return
		}
		provided := []byte(strings.TrimSpace(c.GetHeader(HeaderPluginSecret)))
		if len(provided) != len(expected) || subtle.ConstantTimeCompare(provided, expected) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "INVALID_INTERNAL_SECRET"},
			})
			return
		}
		c.Next()
	}
}

func isLoopbackRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	host := c.Request.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	clientIP := net.ParseIP(strings.TrimSpace(c.ClientIP()))
	return clientIP != nil && clientIP.IsLoopback()
}
