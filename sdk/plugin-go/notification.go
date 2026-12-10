//go:build wasip1

package plugingo

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// NotificationInput describes a member notification owned by the calling app.
type NotificationInput struct {
	TypeID    string          `json:"type_id"`
	EventKey  string          `json:"event_key"`
	TitleKey  string          `json:"title_key"`
	BodyKey   string          `json:"body_key,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Link      string          `json:"link,omitempty"`
	ExpiresAt *time.Time      `json:"expires_at,omitempty"`
}

// NotifyCreate creates or retrieves the notification for a stable event key.
func NotifyCreate(mailboxID int64, n NotificationInput) (int64, error) {
	body, err := json.Marshal(n)
	if err != nil {
		return 0, err
	}
	response, err := HostAPICall(HostAPICallRequest{Method: "POST", Path: "/api/plugin/v1/mailboxes/" + strconv.FormatInt(mailboxID, 10) + "/notifications", Headers: map[string]string{"Content-Type": "application/json"}, BodyB64: base64.StdEncoding.EncodeToString(body)})
	if err != nil {
		return 0, err
	}
	if response.Status != 201 {
		return 0, errors.New("notification creation failed")
	}
	result, err := base64.StdEncoding.DecodeString(response.BodyB64)
	if err != nil {
		return 0, err
	}
	var receipt struct {
		ID int64 `json:"id"`
	}
	if err = json.Unmarshal(result, &receipt); err != nil {
		return 0, err
	}
	if receipt.ID <= 0 {
		return 0, errors.New("notification receipt missing ID")
	}
	return receipt.ID, nil
}
