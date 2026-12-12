package sched

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// mini 是「迷你引擎」：按真实引擎的顺序驱动出站项——PreparePush → 上游写入（davfixture）→ 读回 →
// 先删出站项（T2 的 finishUpsert 就是这个顺序）→ AfterUpstream。用来验证单一发送方不变量。
type mini struct {
	t     *testing.T
	e     *env
	fx    *davfixture.Server
	sink  *davfixture.IMIPSink
	gate  *Gate
	http  *http.Client
	etags map[int64]string
	holds []string
	last  synctypes.NotifyOutcome

	crashNext   bool // 下一次推送：上游写入后「崩溃」，既不删出站项也不调用 AfterUpstream
	repeatAfter bool // 下一次推送：AfterUpstream 被调用两次（重入）
}

func upstreamFor(m davfixture.SchedMode) string {
	switch m {
	case davfixture.SchedAuto, davfixture.SchedSilent:
		return "server" // 声明了 calendar-auto-schedule
	}
	return "none" // none 与 liar 都不声明
}

func newMini(t *testing.T, mode davfixture.SchedMode) *mini {
	t.Helper()
	e := newEnv(t, upstreamFor(mode))
	sink := davfixture.NewIMIPSink()
	sink.SetSalt(e.svc.Salt)
	e.svc.Sender = SubmitterSender{Submitter: sink}
	fx := davfixture.New(t, davfixture.WithScheduling(mode), davfixture.WithSelf(e.addr), davfixture.WithHashSalt(e.svc.Salt))
	c := *fx.HTTPClient()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &mini{t: t, e: e, fx: fx, sink: sink, gate: NewGate(e.svc), http: &c, etags: map[int64]string{}}
}

func (m *mini) url(localID int64) string {
	return m.fx.CollectionURL("calendar") + fmt.Sprintf("ev-%d.ics", localID)
}

func (m *mini) do(method, url string, hdr map[string]string, body string) (int, string, http.Header) {
	m.t.Helper()
	req, err := http.NewRequestWithContext(m.t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		m.t.Fatal(err)
	}
	u, p := m.fx.Credentials()
	req.SetBasicAuth(u, p)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := m.http.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), resp.Header
}

var (
	reStatus = regexp.MustCompile(`(?i)SCHEDULE-STATUS=([0-9.]+)`)
	reMailto = regexp.MustCompile(`(?i)mailto:([^\s;]+)\s*$`)
)

func parseScheduleStatus(raw string, salt []byte) map[[32]byte]string {
	out := map[[32]byte]string{}
	raw = strings.ReplaceAll(raw, "\r\n ", "")
	for _, line := range strings.Split(raw, "\r\n") {
		if !strings.HasPrefix(strings.ToUpper(line), "ATTENDEE") {
			continue
		}
		st := reStatus.FindStringSubmatch(line)
		to := reMailto.FindStringSubmatch(line)
		if st == nil || to == nil {
			continue
		}
		out[HashAddress(salt, to[1])] = st[1]
	}
	return out
}

func icsOf(row store.MailboxEvents, ev collab.Event, organizer string, cancelled bool) string {
	lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//urMail//sched-test//EN", "BEGIN:VEVENT",
		"UID:" + row.Uid, "DTSTAMP:20261201T100000Z",
		"DTSTART:" + ev.StartsAt.UTC().Format("20060102T150405Z"), "DTEND:" + ev.EndsAt.UTC().Format("20060102T150405Z"),
		"SUMMARY:" + ev.Summary, fmt.Sprintf("SEQUENCE:%d", row.Sequence)}
	if cancelled {
		lines = append(lines, "STATUS:CANCELLED")
	}
	if len(ev.Attendees) > 0 && organizer != "" {
		lines = append(lines, "ORGANIZER:mailto:"+organizer)
		for _, a := range ev.Attendees {
			ps := "NEEDS-ACTION"
			if s := ev.AttendeeStatus[a]; s != "" {
				ps = strings.ToUpper(s)
			}
			lines = append(lines, "ATTENDEE;PARTSTAT="+ps+";RSVP=TRUE:mailto:"+a)
		}
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	return strings.Join(lines, "\r\n") + "\r\n"
}

type outboxRow struct {
	id, localID int64
	confirm     []int64
}

func (m *mini) outbox() []outboxRow {
	rows, err := m.e.platform.Query(m.e.ctx, `SELECT id, local_id, confirm_ids FROM workspace.sync_outbox WHERE source_id = $1 AND kind = 'calendar' ORDER BY id`, m.e.link)
	if err != nil {
		m.t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.id, &r.localID, &r.confirm); err != nil {
			m.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// drain 推送所有待推出站项（忽略 not_before——撤销窗口另有测试）。
func (m *mini) drain() {
	m.t.Helper()
	for _, r := range m.outbox() {
		m.push(r)
	}
}

func (m *mini) push(r outboxRow) {
	m.t.Helper()
	ctx := m.e.ctx
	o := synctypes.Owner{TenantID: m.e.tenant, MailboxID: m.e.box}
	tx, err := m.e.platform.Begin(ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	row, err := db.Queries(tx).PlatformGetEventAny(platformScope(ctx), store.PlatformGetEventAnyParams{TenantID: o.TenantID, MailboxID: o.MailboxID, ID: r.localID})
	_ = tx.Rollback(ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	ev, err := rowEvent(&row)
	if err != nil {
		m.t.Fatal(err)
	}
	link := &Link{}
	m.e.scan(&link.Upstream, `SELECT capabilities->'scheduling'->>'upstream' FROM workspace.dav_sources WHERE id = $1`, m.e.link)
	self := selfSet(m.e.addr, nil, link)
	cls := ClassifyRow(m.e.svc.rowFacts(&row, ev), self)
	deleted := row.DeletedAt != 0
	op := "upsert"
	if deleted {
		op = "delete"
	}
	req := synctypes.PushRequest{
		Link:    synctypes.LinkRef{SourceID: m.e.link, Owner: o, Kind: synctypes.KindCalendar},
		LocalID: row.ID, LocalVersion: row.Version, Op: op, Class: cls.Class, ConfirmIDs: r.confirm, UpstreamScheduling: link.Upstream,
	}
	plan, err := m.gate.PreparePush(ctx, req)
	if err != nil {
		m.t.Fatal(err)
	}
	if plan.HoldReason != "" {
		m.holds = append(m.holds, plan.HoldReason)
		return
	}
	url := m.url(row.ID)
	hdr := map[string]string{"Content-Type": "text/calendar; charset=utf-8"}
	if et := m.etags[row.ID]; et != "" {
		hdr["If-Match"] = et
	}
	var ok bool
	var readback []byte
	var status map[[32]byte]string
	if deleted {
		code, _, _ := m.do("DELETE", url, hdr, "")
		ok = code/100 == 2 || code == 404
	} else {
		organizer := normAddr(row.Organizer)
		if organizer == "" && cls.Class == ClassOrganizer {
			organizer = m.e.addr
		}
		code, _, h := m.do("PUT", url, hdr, icsOf(row, ev, organizer, ev.Status == "cancelled"))
		ok = code/100 == 2
		if ok {
			m.etags[row.ID] = h.Get("ETag")
			_, body, h2 := m.do("GET", url, nil, "")
			readback = []byte(body)
			if et := h2.Get("ETag"); et != "" {
				m.etags[row.ID] = et
			}
			status = parseScheduleStatus(body, m.e.svc.Salt)
		}
	}
	if m.crashNext {
		m.crashNext = false
		return
	}
	// 与 T2 一致：先删出站项，再调用 AfterUpstream。
	m.e.exec(`DELETE FROM workspace.sync_outbox WHERE id = $1`, r.id)
	out, err := m.gate.AfterUpstream(ctx, synctypes.AfterRequest{Push: req, Plan: plan, ReadBackRaw: readback, ScheduleStatus: status, UpstreamOK: ok})
	if err != nil {
		m.t.Fatal(err)
	}
	m.last = out
	if m.repeatAfter {
		m.repeatAfter = false
		if _, err = m.gate.AfterUpstream(ctx, synctypes.AfterRequest{Push: req, Plan: plan, ReadBackRaw: readback, ScheduleStatus: status, UpstreamOK: ok}); err != nil {
			m.t.Fatal(err)
		}
	}
	if out.LockLink != "" {
		m.e.exec(`UPDATE workspace.dav_sources SET sched_lock = $2 WHERE id = $1 AND sched_lock = ''`, m.e.link, out.LockLink)
	}
	if out.MarkUnverified {
		m.e.exec(`UPDATE workspace.dav_sources SET sched_unverified = true WHERE id = $1`, m.e.link)
	}
}

func (m *mini) ledgerStatuses() map[string]int {
	rows, err := m.e.platform.Query(m.e.ctx, `SELECT status, count(*) FROM workspace.sync_notify_ledger GROUP BY status`)
	if err != nil {
		m.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			m.t.Fatal(err)
		}
		out[s] = n
	}
	return out
}

func (m *mini) check(changes []davfixture.ExpectedChange) {
	m.t.Helper()
	if err := davfixture.CheckConsistency(m.fx, m.sink, changes); err != nil {
		m.t.Fatal(err)
	}
}

// passTime 模拟时间流逝：把令牌与账本的时间戳整体前移，让预览频率 / 限额窗口不会在长序列里互相卡住。
func (e *env) passTime() {
	e.exec(`UPDATE workspace.sync_confirmations SET issued_at = issued_at - interval '3 hours',
		consumed_at = consumed_at - interval '3 hours', earliest_consume_at = earliest_consume_at - interval '3 hours'`)
	e.exec(`UPDATE workspace.sync_notify_ledger SET planned_at = planned_at - interval '25 hours' WHERE planned_at > now() - interval '24 hours'`)
}
