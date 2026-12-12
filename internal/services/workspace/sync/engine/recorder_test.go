package engine

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"context"
)

// recorder 同时实现 Auditor / Notifier / Metrics，用于断言引擎的可观测输出（并检查隐私红线）。
type recorder struct {
	mu        sync.Mutex
	audits    []AuditEvent
	notes     []Notification
	echo      int
	pingpong  int
	anomalies int
	trips     []string
	runs      []string
	conflicts int
	items     map[string]int
}

func (r *recorder) Record(_ context.Context, e AuditEvent) {
	r.mu.Lock()
	r.audits = append(r.audits, e)
	r.mu.Unlock()
}

func (r *recorder) Notify(_ context.Context, n Notification) {
	r.mu.Lock()
	r.notes = append(r.notes, n)
	r.mu.Unlock()
}

func (r *recorder) Run(kind, adapter, result string, _ time.Duration) {
	r.mu.Lock()
	r.runs = append(r.runs, kind+"/"+adapter+"/"+result)
	r.mu.Unlock()
}

func (r *recorder) Items(op, result string, n int) {
	r.mu.Lock()
	if r.items == nil {
		r.items = map[string]int{}
	}
	r.items[op+"/"+result] += n
	r.mu.Unlock()
}
func (r *recorder) Conflict(string, string) { r.mu.Lock(); r.conflicts++; r.mu.Unlock() }
func (r *recorder) OutboxDepth(string, int) {}
func (r *recorder) OutboxOldestAge(float64) {}
func (r *recorder) Links(string, int)       {}
func (r *recorder) BreakerTrip(kind string) {
	r.mu.Lock()
	r.trips = append(r.trips, kind)
	r.mu.Unlock()
}
func (r *recorder) Backoff(time.Duration) {}
func (r *recorder) EchoSuppressed()       { r.mu.Lock(); r.echo++; r.mu.Unlock() }
func (r *recorder) PingPong()             { r.mu.Lock(); r.pingpong++; r.mu.Unlock() }
func (r *recorder) ClockAnomaly(string)   { r.mu.Lock(); r.anomalies++; r.mu.Unlock() }
func (r *recorder) RemoteRequest(string, string) {
}

func (r *recorder) auditActions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.audits))
	for _, a := range r.audits {
		out = append(out, a.Action)
	}
	return out
}

func (r *recorder) hasAudit(action string) bool {
	for _, a := range r.auditActions() {
		if a == action {
			return true
		}
	}
	return false
}

// dump 把全部审计 / 通知 / 指标标签拍平成字符串（隐私断言用）。
func (r *recorder) dump() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, a := range r.audits {
		fmt.Fprintf(&b, "%+v\n", a)
	}
	for _, n := range r.notes {
		fmt.Fprintf(&b, "%+v\n", n)
	}
	fmt.Fprintf(&b, "%v %v %v", r.runs, r.trips, r.items)
	return b.String()
}
