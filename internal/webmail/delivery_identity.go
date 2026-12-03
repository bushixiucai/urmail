package webmail

import "strings"

// DeliveryIdentity is the authorized sender and its delivery-time defaults.
type DeliveryIdentity struct {
	Address string `json:"address"`
	Header  string `json:"header"`
	ReplyTo string `json:"reply_to,omitempty"`
	AutoBcc string `json:"auto_bcc,omitempty"`
}

// Apply keeps automatic copies in the SMTP envelope only. The MIME builder
// emits Reply-To in both the delivered message and the saved Sent copy.
func (identity DeliveryIdentity) Apply(msg *Outgoing) {
	msg.From = identity.Header
	msg.ReplyTo = identity.ReplyTo
	if identity.AutoBcc == "" {
		return
	}
	for _, group := range [][]string{msg.To, msg.Cc, msg.Bcc} {
		for _, address := range group {
			if strings.EqualFold(address, identity.AutoBcc) {
				return
			}
		}
	}
	msg.Bcc = append(msg.Bcc, identity.AutoBcc)
}
