package telegrambridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"
)

func buildSignedInitData(botToken, userJSON string, authDate int64) string {
	vals := url.Values{}
	vals.Set("auth_date", fmt.Sprintf("%d", authDate))
	vals.Set("query_id", "AAHdF6IQAAAAAN0XohDhrOrc")
	vals.Set("user", userJSON)

	dataCheck := fmt.Sprintf("auth_date=%d\nquery_id=AAHdF6IQAAAAAN0XohDhrOrc\nuser=%s", authDate, userJSON)
	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secretMAC.Write([]byte(botToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	_, _ = checkMAC.Write([]byte(dataCheck))
	vals.Set("hash", hex.EncodeToString(checkMAC.Sum(nil)))
	return vals.Encode()
}

func TestVerifyInitData(t *testing.T) {
	now := time.Unix(1796459000, 0).UTC()
	botToken := "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11"
	userJSON := `{"id":5131924767,"first_name":"Tiger","username":"tiger_tg","language_code":"zh-hans"}`

	valid := buildSignedInitData(botToken, userJSON, now.Unix()-30)
	user, err := VerifyInitData(valid, botToken, now)
	if err != nil {
		t.Fatalf("VerifyInitData valid: %v", err)
	}
	if user.ID != 5131924767 || user.Username != "tiger_tg" {
		t.Fatalf("unexpected user: %+v", user)
	}

	// Tampered bot token / hash
	if _, err := VerifyInitData(valid, "wrong-token", now); !errors.Is(err, ErrInvalidInitData) {
		t.Fatalf("expected ErrInvalidInitData for wrong token, got %v", err)
	}

	// Expired auth_date (> 5 min)
	expired := buildSignedInitData(botToken, userJSON, now.Unix()-600)
	if _, err := VerifyInitData(expired, botToken, now); !errors.Is(err, ErrExpiredInitData) {
		t.Fatalf("expected ErrExpiredInitData, got %v", err)
	}
}

func TestMiniAppAndBindConfirmTokens(t *testing.T) {
	now := time.Unix(1796459000, 0).UTC()
	secret := DeriveMiniAppSecret("pepper-secret-123")
	if secret == "" {
		t.Fatal("expected non-empty derived secret")
	}

	tok, err := SignMiniAppToken(secret, MiniAppClaims{
		TelegramUserID:   5131924767,
		TelegramUsername: "tiger",
		Locale:           "zh-CN",
		ExpiresAt:        now.Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignMiniAppToken: %v", err)
	}
	claims, err := VerifyMiniAppToken(secret, tok, now)
	if err != nil || claims.TelegramUserID != 5131924767 {
		t.Fatalf("VerifyMiniAppToken = (%+v, %v)", claims, err)
	}
	if _, err := VerifyMiniAppToken(secret, tok, now.Add(20*time.Minute)); !errors.Is(err, ErrInvalidMiniAppAuth) {
		t.Fatalf("expected expired token error, got %v", err)
	}

	ctok, err := SignBindConfirmToken(secret, BindConfirmPayload{
		TelegramUserID: 5131924767,
		TenantID:       1,
		MailboxID:      42,
		MailboxAddress: "tiger@urmail.cn",
		ExpiresAt:      now.Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignBindConfirmToken: %v", err)
	}
	cp, err := VerifyBindConfirmToken(secret, ctok, now)
	if err != nil || cp.MailboxAddress != "tiger@urmail.cn" {
		t.Fatalf("VerifyBindConfirmToken = (%+v, %v)", cp, err)
	}

	dlTok, err := SignAttachmentDownloadToken(secret, AttachmentDownloadPayload{
		TelegramUserID: 5131924767,
		TenantID:       1,
		MailboxID:      42,
		Folder:         "INBOX",
		UID:            101,
		PartID:         "1.2",
		ExpiresAt:      now.Add(2 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignAttachmentDownloadToken: %v", err)
	}
	dl, err := VerifyAttachmentDownloadToken(secret, dlTok, now)
	if err != nil || dl.UID != 101 || dl.PartID != "1.2" {
		t.Fatalf("VerifyAttachmentDownloadToken = (%+v, %v)", dl, err)
	}
	if _, err := VerifyAttachmentDownloadToken(secret, dlTok, now.Add(5*time.Minute)); !errors.Is(err, ErrInvalidMiniAppAuth) {
		t.Fatalf("expected expired download token error, got %v", err)
	}
	// Cross-domain replay must fail (bind confirm token cannot pass as download token).
	if _, err := VerifyAttachmentDownloadToken(secret, ctok, now); !errors.Is(err, ErrInvalidMiniAppAuth) {
		t.Fatalf("expected cross-domain rejection, got %v", err)
	}
}
