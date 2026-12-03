package mailboxschedule

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/bushixiucai/urmail/internal/mailboxsend"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// A NUL cannot appear in the legacy IMAP LOGIN credential. The encrypted
// envelope freezes the selected identity at scheduling, including Bcc which
// can never be reconstructed from the SMTP bytes. No plaintext metadata is
// added to the scheduling table or exposed through its API.
const identityMarker = "\x00urmail-scheduled-identity-v1\x00"

type scheduledCredential struct {
	Password string
	Identity webmail.DeliveryIdentity
}

// SealCredential freezes the sender defaults with the scheduled SMTP credential.
func SealCredential(box interface{ EncryptString(string) (string, error) }, password string, identity webmail.DeliveryIdentity) (string, error) {
	if identity.AutoBcc == "" && identity.ReplyTo == "" {
		return mailboxsend.Seal(box, password)
	}
	b, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	return mailboxsend.Seal(box, identityMarker+password+"\x00"+string(b))
}

func openCredential(box SecretBox, sealed string) (scheduledCredential, error) {
	plain, err := box.DecryptString(sealed)
	if err != nil {
		return scheduledCredential{}, err
	}
	body, ok := strings.CutPrefix(plain, identityMarker)
	if !ok {
		return scheduledCredential{Password: plain}, nil
	}
	// JSON strings escape NUL, so the last separator always marks the identity.
	idx := strings.LastIndexByte(body, 0)
	var identity webmail.DeliveryIdentity
	if idx < 1 || json.Unmarshal([]byte(body[idx+1:]), &identity) != nil || identity.Address == "" || identity.Header == "" {
		return scheduledCredential{}, errors.New("invalid sealed schedule identity")
	}
	return scheduledCredential{Password: body[:idx], Identity: identity}, nil
}
