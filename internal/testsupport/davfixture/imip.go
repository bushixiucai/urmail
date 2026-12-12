package davfixture

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/webmail"
)

// IMIPSink 实现 webmail.Submitter，把 urMail 自己经邮件管线发出的邀请 / 更新 / 取消 / 答复记录下来
// （不真正投递）。它与 Server 的 iTIP 日志配合，验证「单一发送方」不变量。并发安全。
type IMIPSink struct {
	mu        sync.Mutex
	sent      []IMIPMessage
	salt      []byte
	failLeft  int
	failErr   error
	lateLeft  int // 记录后返回错误（模拟 DATA 已被接收但结果不确定）
	lateErr   error
	attempts  int
	submitted []webmail.Outgoing
}

var _ webmail.Submitter = (*IMIPSink)(nil)

// NewIMIPSink 创建汇点。
func NewIMIPSink() *IMIPSink { return &IMIPSink{} }

// SetSalt 设置地址哈希盐（默认与 Server 相同的默认盐）。
func (s *IMIPSink) SetSalt(salt []byte) {
	s.mu.Lock()
	s.salt = append([]byte(nil), salt...)
	s.mu.Unlock()
}

// FailNext 让接下来的 n 次发送被拒绝（返回 err，不记录——邮件没有发出去）。
func (s *IMIPSink) FailNext(n int, err error) {
	s.mu.Lock()
	s.failLeft, s.failErr = n, err
	s.mu.Unlock()
}

// UncertainNext 让接下来的 n 次发送「记录后返回 err」：邮件其实已发出，但调用方拿到的是不确定错误
// （默认 webmail.ErrSubmitUncertain）。
func (s *IMIPSink) UncertainNext(n int, err error) {
	if err == nil {
		err = webmail.ErrSubmitUncertain
	}
	s.mu.Lock()
	s.lateLeft, s.lateErr = n, err
	s.mu.Unlock()
}

// Attempts 返回 Send 被调用的总次数（含失败）。
func (s *IMIPSink) Attempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

// Sent 返回已记录的消息（副本，每个收件人一条）。
func (s *IMIPSink) Sent() []IMIPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]IMIPMessage(nil), s.sent...)
}

// Outgoing 返回原始 Outgoing 副本（便于断言正文 / 头部）。
func (s *IMIPSink) Outgoing() []webmail.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]webmail.Outgoing(nil), s.submitted...)
}

// Reset 清空记录与注入的失败。
func (s *IMIPSink) Reset() {
	s.mu.Lock()
	s.sent, s.submitted = nil, nil
	s.failLeft, s.lateLeft, s.attempts = 0, 0, 0
	s.mu.Unlock()
}

// Send 实现 webmail.Submitter。
func (s *IMIPSink) Send(_ context.Context, address, _ string, msg webmail.Outgoing) (webmail.Submission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	if s.failLeft > 0 {
		s.failLeft--
		return webmail.Submission{}, s.failErr
	}
	method, uid, seq, rid := extractITIP(msg)
	from := normalizeAddress(msg.From)
	if from == "" {
		from = normalizeAddress(address)
	}
	var rcpt []string
	for _, list := range [][]string{msg.To, msg.Cc, msg.Bcc} {
		for _, a := range list {
			if n := normalizeAddress(a); n != "" {
				rcpt = append(rcpt, n)
			}
		}
	}
	for _, to := range rcpt {
		s.sent = append(s.sent, IMIPMessage{
			Seq: len(s.sent) + 1, Method: method, UID: uid, Sequence: seq, RecurrenceID: rid, From: from, To: to,
			FromHash: AddressHash(s.salt, from), ToHash: AddressHash(s.salt, to), Subject: msg.Subject,
		})
	}
	s.submitted = append(s.submitted, msg)
	raw := msg.Raw
	if len(raw) == 0 {
		raw = []byte("From: " + from + "\r\nSubject: " + msg.Subject + "\r\n\r\n" + msg.Text)
	}
	if s.lateLeft > 0 {
		s.lateLeft--
		return webmail.Submission{}, s.lateErr
	}
	return webmail.Submission{Raw: raw}, nil
}

// extractITIP 从 Outgoing 里取出 METHOD / UID / SEQUENCE / RECURRENCE-ID：先看 text/calendar 附件，
// 再看 Raw / Text 里内嵌的 VCALENDAR，最后回退到 Content-Type 的 method= 参数。
func extractITIP(msg webmail.Outgoing) (method, uid string, seq int, rid string) {
	var candidates []string
	for _, a := range msg.Attachments {
		ct := strings.ToLower(a.ContentType)
		if strings.Contains(ct, "text/calendar") || strings.HasSuffix(strings.ToLower(a.Filename), ".ics") {
			candidates = append(candidates, string(a.Content))
			if m := paramFromContentType(a.ContentType, "method"); m != "" && method == "" {
				method = strings.ToUpper(m)
			}
		}
	}
	for _, blob := range []string{string(msg.Raw), msg.Text} {
		if i := strings.Index(blob, "BEGIN:VCALENDAR"); i >= 0 {
			candidates = append(candidates, blob[i:])
		}
	}
	for _, c := range candidates {
		for _, l := range unfoldLines(c) {
			name, _, value := splitProp(l)
			switch name {
			case "METHOD":
				if method == "" {
					method = strings.ToUpper(strings.TrimSpace(value))
				}
			case "UID":
				if uid == "" {
					uid = value
				}
			case "SEQUENCE":
				if seq == 0 {
					seq, _ = strconv.Atoi(strings.TrimSpace(value))
				}
			case "RECURRENCE-ID":
				if rid == "" {
					rid = value
				}
			}
		}
		if uid != "" {
			break
		}
	}
	return method, uid, seq, rid
}

func paramFromContentType(ct, key string) string {
	for _, part := range strings.Split(ct, ";")[1:] {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(k, key) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// ---- 一致性断言 ----

// Expect 是对某类消息总数的期望。
type Expect int

// 期望档位。
const (
	// ExpectAtMostOnce：每位收件人该版本该方法 iTIP + iMIP 总数 ≤ 1（默认）。
	ExpectAtMostOnce Expect = iota
	// ExpectNone：总数恰为 0（例如 none 模式、撤销窗口内撤销）。
	ExpectNone
	// ExpectOnce：总数恰为 1（须列出 Recipients）。
	ExpectOnce
)

// AnySequence 让 ExpectedChange 匹配任意 SEQUENCE。
const AnySequence = -1

// ExpectedChange 描述一次受影响变更的预期。Sequence 为 0 表示 SEQUENCE:0；要匹配任意版本用 AnySequence。
type ExpectedChange struct {
	UID          string
	RecurrenceID string
	Sequence     int
	Method       string   // REQUEST | CANCEL | REPLY
	Recipients   []string // 地址（小写，可带 mailto:）；ExpectNone 时为空表示「任何收件人」
	Want         Expect
}

type msgKey struct {
	uid, rid, method, to string
	seq                  int
}

// MessageCount 是某（UID, 实例, 版本, 方法, 收件人）上 iTIP 与 iMIP 各自的条数。
type MessageCount struct {
	UID, RecurrenceID, Method, To string
	Sequence                      int
	ITIP, IMIP                    int
}

// Counts 汇总夹具 iTIP 日志与 iMIP 汇点（任一可为 nil），按稳定顺序返回。
func Counts(fx *Server, sink *IMIPSink) []MessageCount {
	acc := map[msgKey]*MessageCount{}
	get := func(k msgKey) *MessageCount {
		if c, ok := acc[k]; ok {
			return c
		}
		c := &MessageCount{UID: k.uid, RecurrenceID: k.rid, Method: k.method, To: k.to, Sequence: k.seq}
		acc[k] = c
		return c
	}
	if fx != nil {
		for _, m := range fx.ITIPLog() {
			get(msgKey{m.UID, m.RecurrenceID, strings.ToUpper(m.Method), m.To, m.Sequence}).ITIP++
		}
	}
	if sink != nil {
		for _, m := range sink.Sent() {
			get(msgKey{m.UID, m.RecurrenceID, strings.ToUpper(m.Method), m.To, m.Sequence}).IMIP++
		}
	}
	out := make([]MessageCount, 0, len(acc))
	for _, c := range acc {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return fmt.Sprint(a.UID, a.RecurrenceID, a.Sequence, a.Method, a.To) < fmt.Sprint(b.UID, b.RecurrenceID, b.Sequence, b.Method, b.To)
	})
	return out
}

// ConsistencyCheck 断言单一发送方不变量：对每个（UID、实例、SEQUENCE、方法、收件人），
// 服务器 iTIP 与 urMail iMIP 的总数 ∈ {0,1}；并逐条核对 changes 里的期望。fx / sink 可为 nil。
func ConsistencyCheck(t testing.TB, fx *Server, sink *IMIPSink, changes []ExpectedChange) {
	t.Helper()
	if err := CheckConsistency(fx, sink, changes); err != nil {
		t.Error(err)
	}
}

// CheckConsistency 是 ConsistencyCheck 的纯函数版本（返回聚合后的错误，便于属性测试里复用）。
func CheckConsistency(fx *Server, sink *IMIPSink, changes []ExpectedChange) error {
	counts := Counts(fx, sink)
	var problems []string
	for _, c := range counts {
		if c.ITIP+c.IMIP > 1 {
			problems = append(problems, fmt.Sprintf("duplicate delivery uid=%s rid=%q seq=%d method=%s to=%s: itip=%d imip=%d",
				c.UID, c.RecurrenceID, c.Sequence, c.Method, c.To, c.ITIP, c.IMIP))
		}
	}
	for i, ch := range changes {
		method := strings.ToUpper(ch.Method)
		matches := func(c MessageCount) bool {
			return c.UID == ch.UID && c.RecurrenceID == ch.RecurrenceID && c.Method == method &&
				(ch.Sequence == AnySequence || c.Sequence == ch.Sequence)
		}
		total := func(to string) int {
			n := 0
			for _, c := range counts {
				if matches(c) && (to == "" || c.To == to) {
					n += c.ITIP + c.IMIP
				}
			}
			return n
		}
		var rcpts []string
		for _, r := range ch.Recipients {
			rcpts = append(rcpts, normalizeAddress(r))
		}
		switch ch.Want {
		case ExpectNone:
			if len(rcpts) == 0 {
				if n := total(""); n != 0 {
					problems = append(problems, fmt.Sprintf("change %d (%s %s): expected no messages, got %d", i, method, ch.UID, n))
				}
			}
			for _, r := range rcpts {
				if n := total(r); n != 0 {
					problems = append(problems, fmt.Sprintf("change %d (%s %s): expected no message to %s, got %d", i, method, ch.UID, r, n))
				}
			}
		case ExpectOnce:
			if len(rcpts) == 0 {
				problems = append(problems, fmt.Sprintf("change %d (%s %s): ExpectOnce needs Recipients", i, method, ch.UID))
			}
			for _, r := range rcpts {
				if n := total(r); n != 1 {
					problems = append(problems, fmt.Sprintf("change %d (%s %s): expected exactly 1 message to %s, got %d", i, method, ch.UID, r, n))
				}
			}
		default:
			for _, r := range rcpts {
				if n := total(r); n > 1 {
					problems = append(problems, fmt.Sprintf("change %d (%s %s): %d messages to %s, want at most 1", i, method, ch.UID, n, r))
				}
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("davfixture: consistency violations:\n  %s", strings.Join(problems, "\n  "))
}
