package plugingo

import "encoding/json"

const (
	ProviderNavigation          = "app.nav@1"
	ProviderWidget              = "dashboard.widget@1"
	ProviderSettings            = "settings.section@1"
	ProviderSearch              = "search.provider@1"
	ProviderNotificationSource  = "notification.source@1"
	ProviderNotificationChannel = "notification.channel@1"
	ProviderEvent               = "event.subscribe@1"
	ProviderMailSource          = "source.mail@1"
	ProviderCalendarSource      = "source.calendar@1"
	ProviderContactsSource      = "source.contacts@1"
	ProviderUIAction            = "ui.action@1"
	ProviderCapability          = "capability@1"
	ProviderAITask              = "ai.task@1"
)

// ProviderRequest is the envelope delivered to a declared provider export.
// The core sets the mailbox identity and checks access before invoking the host.
type ProviderRequest struct {
	Contract  string          `json:"contract"`
	ID        string          `json:"id"`
	Operation string          `json:"operation,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	MailboxID int64           `json:"mailbox_id"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// ProviderResponse carries contract-specific data or a machine-readable error code.
type ProviderResponse struct {
	OK         bool            `json:"ok"`
	Data       json.RawMessage `json:"data,omitempty"`
	Error      string          `json:"error,omitempty"`
	MessageKey string          `json:"message_key,omitempty"`
}
