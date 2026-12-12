package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// ErrUncertain 表示一次发送的结果不确定（DATA 可能已被接受）；不自动重发，提示成员核对已发送。
var ErrUncertain = errors.New("sched: iMIP submission outcome uncertain")

// Message 是 client 模式下要经既有 iMIP 管道发出的一条 iTIP 消息（每位收件人一条）。
type Message struct {
	Method       string // REQUEST | CANCEL | REPLY
	UID          string
	Sequence     int
	From         string // REQUEST / CANCEL：组织者；REPLY：回复者（本人）
	To           string
	Event        collab.Event
	Organizer    string // REPLY：组织者地址（= To）
	PartStat     string // REPLY
	RecurrenceID string // REPLY 的实例
	Cred         string // 已加密的后台凭据（不透明）
}

// Sender 是 client 模式的发送实现。Send 必须只提交一封邮件；幂等由调用方的回执保证。
type Sender interface {
	Send(ctx context.Context, owner synctypes.Owner, m Message) error
}

// SubmitterSender 用既有 webmail.Submitter 发送 iMIP（与 SendInvitationsAs 同一发信管道）。
type SubmitterSender struct {
	Submitter webmail.Submitter
	// Open 把 Message.Cred（已加密凭据）解开成提交口令；nil = 空口令（测试 / 夹具提交器）。
	Open func(ctx context.Context, owner synctypes.Owner, sealed string) (string, error)
}

// Send 构造并提交一封 iMIP 邮件。
func (s SubmitterSender) Send(ctx context.Context, owner synctypes.Owner, m Message) error {
	if s.Submitter == nil {
		return errors.New("sched: no submitter")
	}
	out, err := BuildOutgoing(m)
	if err != nil {
		return err
	}
	password := ""
	if s.Open != nil {
		if password, err = s.Open(ctx, owner, m.Cred); err != nil {
			return fmt.Errorf("resolve iMIP credential: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err = s.Submitter.Send(ctx, m.From, password, out); err != nil {
		if errors.Is(err, webmail.ErrSubmitUncertain) {
			return fmt.Errorf("%w: %w", ErrUncertain, err)
		}
		return err
	}
	return nil
}

// BuildOutgoing 把 iTIP 消息渲染成与既有邀请 / 回复同形的邮件（文本正文 + text/calendar 附件）。
func BuildOutgoing(m Message) (webmail.Outgoing, error) {
	switch m.Method {
	case collab.MethodRequest, collab.MethodCancel:
		inv := collab.Invitation{UID: m.UID, Sequence: m.Sequence, Method: m.Method, Organizer: m.From, Event: m.Event, Stamp: time.Now().UTC()}
		body, err := collab.InvitationICS(inv)
		if err != nil {
			return webmail.Outgoing{}, err
		}
		subject := "Invitation: " + m.Event.Summary
		lead := "You are invited to this event. Please accept or decline from your calendar."
		if m.Method == collab.MethodCancel {
			subject = "Cancelled: " + m.Event.Summary //nolint:misspell // RFC 5545-style wording kept in user-visible subject
			lead = "This event has been cancelled by the organizer."
		}
		text := fmt.Sprintf("%s\n\nWhat: %s\nWhen: %s - %s UTC\nWhere: %s\nOrganizer: %s\n\nThe full update is attached as invite.ics.\n",
			lead, m.Event.Summary, m.Event.StartsAt.UTC().Format(time.RFC3339), m.Event.EndsAt.UTC().Format(time.RFC3339), m.Event.Location, m.From)
		return webmail.Outgoing{From: m.From, To: []string{m.To}, Subject: subject, Text: text,
			Attachments: []webmail.OutgoingAttachment{{Filename: "invite.ics", ContentType: "text/calendar; charset=utf-8; method=" + m.Method, Content: []byte(body)}}}, nil
	case collab.MethodReply:
		ev := m.Event
		ev.RecurrenceID = m.RecurrenceID
		ics, err := collab.ResponseICS(ev, m.Organizer, m.From, m.PartStat, m.Sequence, time.Now().UTC())
		if err != nil {
			return webmail.Outgoing{}, err
		}
		return webmail.Outgoing{From: m.From, To: []string{m.To}, Subject: "Re: " + m.Event.Summary, Text: fmt.Sprintf("%s: %s", m.PartStat, m.Event.Summary),
			Attachments: []webmail.OutgoingAttachment{{Filename: "response.ics", ContentType: "text/calendar; charset=utf-8; method=REPLY", Content: []byte(ics)}}}, nil
	}
	return webmail.Outgoing{}, collab.ErrInvalidEvent
}
