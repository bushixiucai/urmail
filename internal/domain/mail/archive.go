package mail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ArchiveRecipient binds delayed copies to immutable mailbox ownership.
type ArchiveRecipient struct {
	TenantID  int64
	MailboxID int64
	Address   string
}

// ArchiveHMACKeyLabel is the domain-separation label used with secrets.Box.DeriveKey
// to authenticate generated archive envelope recipients.
const ArchiveHMACKeyLabel = "archive-recipient-v3"

// EncodeArchiveRecipientSigned produces an HMAC-SHA256-authenticated BCC
// envelope destination for Postfix archive routing.
func EncodeArchiveRecipientSigned(tenantID, mailboxID int64, address string, key []byte) (string, error) {
	if len(key) < 32 {
		return "", errors.New("archive HMAC key must be at least 32 bytes")
	}
	if tenantID <= 0 || mailboxID <= 0 {
		return "", errors.New("invalid archive identity")
	}
	addr := strings.ToLower(strings.TrimSpace(address))
	if !validArchiveAddress(addr) {
		return "", errors.New("invalid archive address")
	}
	payload := fmt.Sprintf("v3:%d:%d:%s", tenantID, mailboxID, addr)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	signed := payload + ":" + hex.EncodeToString(mac.Sum(nil))
	return "archive+" + hex.EncodeToString([]byte(signed)) + "@archive.invalid", nil
}

// DecodeArchiveRecipientSigned verifies the HMAC-SHA256 tag on a v3 archive
// recipient before any spooling or indexing occurs.
func DecodeArchiveRecipientSigned(recipient string, key []byte) (ArchiveRecipient, error) {
	var result ArchiveRecipient
	if len(key) < 32 {
		return result, errors.New("archive HMAC key must be at least 32 bytes")
	}
	if !strings.HasPrefix(recipient, "archive+") || !strings.HasSuffix(recipient, "@archive.invalid") {
		return result, errors.New("invalid archive recipient")
	}
	rawHex := strings.TrimSuffix(strings.TrimPrefix(recipient, "archive+"), "@archive.invalid")
	raw, err := hex.DecodeString(rawHex)
	if err != nil {
		return result, err
	}
	signed := string(raw)
	if !strings.HasPrefix(signed, "v3:") {
		return result, errors.New("unauthenticated archive recipient")
	}
	lastColon := strings.LastIndexByte(signed, ':')
	if lastColon <= 3 {
		return result, errors.New("invalid archive signature")
	}
	payload, tagHex := signed[:lastColon], signed[lastColon+1:]
	suppliedTag, err := hex.DecodeString(tagHex)
	if err != nil || len(suppliedTag) != sha256.Size {
		return result, errors.New("invalid archive signature")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	if !hmac.Equal(suppliedTag, mac.Sum(nil)) {
		return result, errors.New("archive signature mismatch")
	}
	parts := strings.SplitN(payload, ":", 4)
	if len(parts) != 4 || parts[0] != "v3" {
		return result, errors.New("invalid archive identity")
	}
	result.TenantID, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil || result.TenantID <= 0 {
		return result, errors.New("invalid archive tenant")
	}
	result.MailboxID, err = strconv.ParseInt(parts[2], 10, 64)
	if err != nil || result.MailboxID <= 0 {
		return result, errors.New("invalid archive mailbox")
	}
	addr := strings.ToLower(parts[3])
	if !validArchiveAddress(addr) {
		return result, errors.New("invalid archive address")
	}
	result.Address = addr
	return result, nil
}

func validArchiveAddress(address string) bool {
	return address != "" && len(address) <= 320 && !strings.ContainsAny(address, "\r\n\x00 :") && strings.Count(address, "@") == 1
}
