package trash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/telemetry"
)

// TrashBackfill：存量墓碑清理器（设计 §9.3.1，Q3=A，SY-52）。
//
// 清理是不可逆的，设计重点是「晚一点动手、随时能停」：
//
//	stamp  升级后 t0 起，分批给存量墓碑打标（只改 trashed_by / purge_after）。升级前 30 天内删除的 → 'legacy'（回收站可见，
//	       purge_after = deleted_at + 30d）；更早的 → 'legacy_expired'（不可见，purge_after 按邮箱哈希摊到 armed_at 后 6 天内）。
//	wait   打标完成 → armed_at（= t0 + 24h）：上膛延迟，期间零清理，可 pause / abort。
//	purge  armed_at 起由常规 Purger 清理 purge_after 已到期的行；legacy_expired 额外要求本阶段且未暂停。
//	done   全表不再存在 legacy_expired 行。
//
// 状态持久化在 settings(scope='platform', scope_id=0, key='trash_backfill')，所有变更都在对该行 FOR UPDATE 的事务里完成
// （pause / abort 因此在当前批提交之后才生效，Purger 同理）。

// Stage 是 TrashBackfill 的阶段。
type Stage string

// 阶段取值（与设计状态 JSON 一致）。
const (
	StageStamp   Stage = "stamp"
	StageWait    Stage = "wait"
	StagePurge   Stage = "purge"
	StageDone    Stage = "done"
	StagePaused  Stage = "paused"
	StageAborted Stage = "aborted"
)

// 暂停原因代码（pause_reason）；运维 pause --reason 的自由文本也会被截断后保存。
const (
	PauseRestore  = "RESTORE"
	PauseErrors   = "ERRORS"
	PauseOperator = "OPERATOR"
)

const (
	stateVersion     = 1
	settingsKey      = "trash_backfill"
	armDelay         = 24 * time.Hour
	spreadSeconds    = 518400 // 6 天：按邮箱哈希把清理摊到 armed_at 之后的 6 天内（t0+1d ~ t0+7d）
	maxFailures      = 20
	maxBackoff       = 5 * time.Minute
	maxStampPasses   = 10
	maxReasonLen     = 200
	defaultBatchSize = 1000
	defaultRate      = 4000
	defaultMaxBatch  = 200
	doneCheckEvery   = 5 * time.Minute
)

// 备份恢复导致暂停的原因之外的错误。
var (
	// ErrNotStarted 表示 worker 还没有第一次抢到锁，状态行尚不存在。
	ErrNotStarted = errors.New("trash backfill: not started yet")
	// ErrBadState 表示当前阶段不允许该操作。
	ErrBadState = errors.New("trash backfill: operation not allowed in the current stage")
)

// Cursor 是两张表的键集分页位置。
type Cursor struct {
	Events       int64 `json:"events"`
	Contacts     int64 `json:"contacts"`
	EventsDone   bool  `json:"events_done,omitempty"`
	ContactsDone bool  `json:"contacts_done,omitempty"`
	Pass         int   `json:"pass,omitempty"`
}

// Counts 是聚合计数。
type Counts struct {
	StampedVisible int64 `json:"stamped_visible"`
	StampedExpired int64 `json:"stamped_expired"`
	Purged         int64 `json:"purged"`
}

// State 是持久化的 TrashBackfill 状态（设计 §9.3.1 的 JSON，附加 resume_stage / progress_* 三个内部字段）。
type State struct {
	Version        int       `json:"version"`
	T0             time.Time `json:"t0"`
	Cutoff         time.Time `json:"cutoff"`
	ArmedAt        time.Time `json:"armed_at"`
	Stage          Stage     `json:"stage"`
	PauseReason    string    `json:"pause_reason"`
	ResumeStage    Stage     `json:"resume_stage,omitempty"`
	Cursor         Cursor    `json:"cursor"`
	Counts         Counts    `json:"counts"`
	RestoreEpoch   int64     `json:"restore_epoch"`
	ProgressDay    string    `json:"progress_day,omitempty"`
	ProgressPurged int64     `json:"progress_purged,omitempty"`
}

// allowsPurge 是 Purger 的门控：legacy_expired 只在 purge / done 阶段、且已过 armed_at 才允许清理。
func (s State) allowsPurge(now time.Time) bool {
	return (s.Stage == StagePurge || s.Stage == StageDone) && !now.Before(s.ArmedAt)
}

const stateSelect = `SELECT value FROM settings WHERE scope = 'platform' AND scope_id = 0 AND key = '` + settingsKey + `'`

// lockState 以 FOR UPDATE 读取状态行（不存在则 found=false）。
func lockState(ctx context.Context, tx pgx.Tx) (State, bool, error) {
	var raw []byte
	err := tx.QueryRow(ctx, stateSelect+` FOR UPDATE`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	var st State
	if err = json.Unmarshal(raw, &st); err != nil {
		return State{}, false, fmt.Errorf("trash backfill: corrupt state: %w", err)
	}
	switch st.Stage {
	case StageStamp, StageWait, StagePurge, StageDone, StagePaused, StageAborted:
	default:
		return State{}, false, fmt.Errorf("trash backfill: unknown stage %q", st.Stage)
	}
	return st, true, nil
}

func saveState(ctx context.Context, tx pgx.Tx, st State) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE settings SET value = $1::jsonb, updated_at = now() WHERE scope = 'platform' AND scope_id = 0 AND key = '`+settingsKey+`'`, string(raw))
	return err
}

func restoreEpoch(ctx context.Context, tx pgx.Tx) (int64, error) {
	var epoch int64
	err := tx.QueryRow(ctx, `SELECT urmail_restore_sync_epoch()::bigint`).Scan(&epoch)
	return epoch, err
}

type actorKey struct{}

// WithActor 把操作者标识（如 "admin:42" / "ctl"）带进控制面审计；标识只含数字 ID 或固定字样，不含个人信息。
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, cleanReason(actor))
}

func actorFrom(ctx context.Context) string {
	if v, ok := ctx.Value(actorKey{}).(string); ok && v != "" {
		return v
	}
	return "system"
}

// Backfill 是存量墓碑清理器。Pool 必须是平台池（urmail_platform，BYPASSRLS）。
type Backfill struct {
	Pool *db.Pool
	// RowsPerSec 限制打标吞吐（URMAIL_TRASH_BACKFILL_ROWS_PER_SEC，默认 4000）。
	RowsPerSec int
	// BatchSize 每批行数（默认 1000，且不超过 RowsPerSec）。
	BatchSize int
	// Interval 覆盖批间隔（测试置 0 表示不等待）；nil 取 BatchSize/RowsPerSec。
	Interval *time.Duration
	// MaxBatchesPerTick 限制一次 Tick 最多处理的步数（默认 200）。
	MaxBatchesPerTick int
	// DoneCheckEvery 是「全表不再存在 legacy_expired」检查的最小间隔（默认 5 分钟；测试置 0）。
	DoneCheckEvery *time.Duration
	// Now 注入时钟；为空取 time.Now。
	Now func() time.Time

	failures      int
	nextAttempt   time.Time
	lastDoneCheck time.Time
}

// NewBackfill 构造清理器。
func NewBackfill(pool *db.Pool, rowsPerSec int) *Backfill {
	return &Backfill{Pool: pool, RowsPerSec: rowsPerSec}
}

func (b *Backfill) now() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *Backfill) rate() int {
	if b.RowsPerSec > 0 {
		return b.RowsPerSec
	}
	return defaultRate
}

func (b *Backfill) batchSize() int {
	n := b.BatchSize
	if n <= 0 {
		n = defaultBatchSize
	}
	if r := b.rate(); n > r {
		n = r
	}
	if n < 1 {
		n = 1
	}
	return n
}

func (b *Backfill) interval() time.Duration {
	if b.Interval != nil {
		return *b.Interval
	}
	return time.Duration(float64(time.Second) * float64(b.batchSize()) / float64(b.rate()))
}

func (b *Backfill) doneEvery() time.Duration {
	if b.DoneCheckEvery != nil {
		return *b.DoneCheckEvery
	}
	return doneCheckEvery
}

// TickInfo 是一次 Tick 的摘要。
type TickInfo struct {
	// Locked 为 false 表示另一实例持有单实例锁，本次空转。
	Locked  bool
	Stage   Stage
	Steps   int
	Stamped int64
}

const advisoryLockSQL = `SELECT pg_try_advisory_lock(hashtext('urmail.trash_backfill'))`
const advisoryUnlockSQL = `SELECT pg_advisory_unlock(hashtext('urmail.trash_backfill'))`

// Tick 抢单实例锁并推进状态机，直到空闲、被暂停、完成或用尽步数预算。多实例并发时只有一个实际执行。
func (b *Backfill) Tick(ctx context.Context) (TickInfo, error) {
	if b == nil || b.Pool == nil {
		return TickInfo{}, ErrInvalid
	}
	conn, err := b.Pool.Acquire(ctx)
	if err != nil {
		return TickInfo{}, err
	}
	defer conn.Release()
	var locked bool
	if err = conn.QueryRow(ctx, advisoryLockSQL).Scan(&locked); err != nil {
		return TickInfo{}, err
	}
	if !locked {
		return TickInfo{}, nil
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), advisoryUnlockSQL) }()
	info := TickInfo{Locked: true}
	return b.run(ctx, info)
}

func (b *Backfill) run(ctx context.Context, info TickInfo) (TickInfo, error) {
	created, err := b.ensureState(ctx)
	if err != nil {
		return info, err
	}
	_ = created
	maxSteps := b.MaxBatchesPerTick
	if maxSteps <= 0 {
		maxSteps = defaultMaxBatch
	}
	for info.Steps < maxSteps {
		if err = ctx.Err(); err != nil {
			return info, err
		}
		if wait := b.nextAttempt.Sub(b.now()); wait > 0 {
			return info, nil // 失败退避中
		}
		res, serr := b.step(ctx)
		if serr != nil {
			return info, b.recordFailure(ctx, serr)
		}
		b.failures = 0
		info.Steps++
		info.Stage = res.stage
		info.Stamped += res.stamped
		if !res.more {
			return info, nil
		}
		if d := b.interval(); d > 0 && res.stamped > 0 {
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				return info, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return info, nil
}

// recordFailure 记录一次批失败：指数退避（上限 5 分钟）；连续 20 次失败 → paused(ERRORS)。
func (b *Backfill) recordFailure(ctx context.Context, cause error) error {
	b.failures++
	if b.failures >= maxFailures {
		b.failures = 0
		b.nextAttempt = time.Time{}
		if perr := b.Pause(context.WithoutCancel(ctx), PauseErrors); perr != nil && !errors.Is(perr, ErrBadState) {
			return errors.Join(cause, perr)
		}
		return fmt.Errorf("trash backfill paused after %d consecutive failures: %w", maxFailures, cause)
	}
	backoff := time.Second << min(b.failures, 10)
	if backoff > maxBackoff {
		backoff = maxBackoff
	}
	b.nextAttempt = b.now().Add(backoff)
	return cause
}

// ensureState 首次抢到锁时落下 t0 / cutoff / armed_at（INSERT … ON CONFLICT DO NOTHING，只写一次，之后一律沿用）。
func (b *Backfill) ensureState(ctx context.Context) (bool, error) {
	tx, err := b.Pool.PlatformTx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, found, err := lockState(ctx, tx)
	if err != nil || found {
		return false, err
	}
	epoch, err := restoreEpoch(ctx, tx)
	if err != nil {
		return false, err
	}
	t0 := b.now().Truncate(time.Microsecond)
	st := State{Version: stateVersion, T0: t0, Cutoff: t0.Add(-RetentionDays * 24 * time.Hour), ArmedAt: t0.Add(armDelay),
		Stage: StageStamp, RestoreEpoch: epoch}
	raw, err := json.Marshal(st)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO settings(scope, scope_id, key, value) VALUES('platform', 0, '`+settingsKey+`', $1::jsonb) ON CONFLICT DO NOTHING`, string(raw))
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err = writeAudit(ctx, tx, 0, "trash.backfill.started", "trash", "backfill", map[string]any{
		"stage": string(st.Stage), "t0": st.T0, "cutoff": st.Cutoff, "armed_at": st.ArmedAt,
	}); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	telemetry.SetTrashBackfillStage(string(st.Stage))
	return true, nil
}

type stepResult struct {
	stage   Stage
	more    bool
	stamped int64
}

// step 在一个事务里推进一小步。状态行 FOR UPDATE，使 pause / abort / Purger 与批次互斥。
func (b *Backfill) step(ctx context.Context) (stepResult, error) {
	tx, err := b.Pool.PlatformTx(ctx)
	if err != nil {
		return stepResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	st, found, err := lockState(ctx, tx)
	if err != nil {
		return stepResult{}, err
	}
	if !found {
		return stepResult{}, ErrNotStarted
	}
	res := stepResult{stage: st.Stage}
	now := b.now()

	switch st.Stage {
	case StageStamp, StageWait, StagePurge:
		// 备份恢复纪元变化 → 自动暂停，必须人工 resume（恢复后的墓碑集合可能与预期不同）。
		epoch, eerr := restoreEpoch(ctx, tx)
		if eerr != nil {
			return res, eerr
		}
		if epoch != st.RestoreEpoch {
			if err = applyPause(ctx, tx, &st, PauseRestore); err != nil {
				return res, err
			}
			if err = saveState(ctx, tx, st); err != nil {
				return res, err
			}
			if err = tx.Commit(ctx); err != nil {
				return res, err
			}
			telemetry.SetTrashBackfillStage(string(st.Stage))
			res.stage = st.Stage
			return res, nil
		}
	}

	switch st.Stage {
	case StageStamp:
		spec := stampSpecEvents
		done := st.Cursor.EventsDone
		cursor := st.Cursor.Events
		if done {
			spec, cursor = stampSpecContacts, st.Cursor.Contacts
		}
		if st.Cursor.EventsDone && st.Cursor.ContactsDone {
			if err = b.finishStamp(ctx, tx, &st); err != nil {
				return res, err
			}
			res.more = true
			break
		}
		last, visible, expired, serr := stampBatch(ctx, tx, spec, cursor, b.batchSize(), st)
		if serr != nil {
			return res, serr
		}
		if last == 0 && visible+expired == 0 {
			if spec.resource == "event" {
				st.Cursor.EventsDone = true
			} else {
				st.Cursor.ContactsDone = true
			}
			res.more = true
		} else {
			if spec.resource == "event" {
				st.Cursor.Events = last
			} else {
				st.Cursor.Contacts = last
			}
			st.Counts.StampedVisible += visible
			st.Counts.StampedExpired += expired
			res.stamped = visible + expired
			res.more = true
			telemetry.TrashBackfillRows("stamped", spec.resource, visible+expired)
		}
	case StageWait:
		if !now.Before(st.ArmedAt) {
			st.Stage = StagePurge
			if err = writeAudit(ctx, tx, 0, "trash.backfill.armed", "trash", "backfill", map[string]any{
				"stage": string(st.Stage), "armed_at": st.ArmedAt, "counts": st.Counts,
			}); err != nil {
				return res, err
			}
			res.more = true
		}
	case StagePurge:
		if err = b.progressAudit(ctx, tx, &st, now); err != nil {
			return res, err
		}
		if b.lastDoneCheck.IsZero() || now.Sub(b.lastDoneCheck) >= b.doneEvery() {
			b.lastDoneCheck = now
			remaining, rerr := legacyExpiredRemaining(ctx, tx)
			if rerr != nil {
				return res, rerr
			}
			if !remaining {
				st.Stage = StageDone
				if err = b.progressAuditFinal(ctx, tx, &st, now); err != nil {
					return res, err
				}
				if err = writeAudit(ctx, tx, 0, "trash.backfill.completed", "trash", "backfill", map[string]any{
					"stage": string(st.Stage), "counts": st.Counts,
				}); err != nil {
					return res, err
				}
			}
		}
	case StageAborted:
		n, rerr := revertExpiredBatch(ctx, tx, b.batchSize())
		if rerr != nil {
			return res, rerr
		}
		res.more = n > 0
	case StagePaused, StageDone:
	}
	if err = saveState(ctx, tx, st); err != nil {
		return res, err
	}
	if err = tx.Commit(ctx); err != nil {
		return res, err
	}
	telemetry.SetTrashBackfillStage(string(st.Stage))
	res.stage = st.Stage
	return res, nil
}

// finishStamp 在两张表都扫完后做一次复核：被其他事务锁住而跳过的行（SKIP LOCKED）会让游标越过它们，
// 所以仍有未打标墓碑时回到 0 重扫（最多 maxStampPasses 遍），否则进入 wait（已过 armed_at 则直接进入 purge）。
func (b *Backfill) finishStamp(ctx context.Context, tx pgx.Tx, st *State) error {
	var leftover bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailbox_events WHERE deleted_at IS NOT NULL AND purge_after IS NULL)
		OR EXISTS (SELECT 1 FROM mailbox_contacts WHERE deleted_at IS NOT NULL AND purge_after IS NULL)`).Scan(&leftover); err != nil {
		return err
	}
	if leftover && st.Cursor.Pass < maxStampPasses {
		st.Cursor = Cursor{Pass: st.Cursor.Pass + 1}
		return nil
	}
	st.Stage = StageWait
	return nil
}

func (b *Backfill) progressAudit(ctx context.Context, tx pgx.Tx, st *State, now time.Time) error {
	today := now.Format("2006-01-02")
	if st.ProgressDay == today {
		return nil
	}
	if st.ProgressDay != "" && st.Counts.Purged > st.ProgressPurged {
		if err := writeAudit(ctx, tx, 0, "trash.backfill.progress", "trash", "backfill", map[string]any{
			"day": st.ProgressDay, "purged": st.Counts.Purged - st.ProgressPurged, "total_purged": st.Counts.Purged,
		}); err != nil {
			return err
		}
	}
	st.ProgressDay, st.ProgressPurged = today, st.Counts.Purged
	return nil
}

func (b *Backfill) progressAuditFinal(ctx context.Context, tx pgx.Tx, st *State, now time.Time) error {
	if st.ProgressDay != "" && st.Counts.Purged > st.ProgressPurged {
		if err := writeAudit(ctx, tx, 0, "trash.backfill.progress", "trash", "backfill", map[string]any{
			"day": st.ProgressDay, "purged": st.Counts.Purged - st.ProgressPurged, "total_purged": st.Counts.Purged,
		}); err != nil {
			return err
		}
	}
	st.ProgressDay, st.ProgressPurged = now.Format("2006-01-02"), st.Counts.Purged
	return nil
}

// stampSpec 描述打标的两张表。
type stampSpec struct{ table, resource string }

var (
	stampSpecEvents   = stampSpec{"mailbox_events", "event"}
	stampSpecContacts = stampSpec{"mailbox_contacts", "contact"}
)

// stampBatch 打标一批墓碑，返回批内最大 id 与两类行数。
//
// 该 UPDATE 只改 trashed_by / purge_after 两列：不递增 version、不写 mailbox_changes、不触发捕获触发器（捕获的 WHEN 只看
// version / deleted_at）；为通过只读镜像集合上的 require_dav_source_writer，会话设置 urmail.trash_maintenance='on'（事务级）。
func stampBatch(ctx context.Context, tx pgx.Tx, spec stampSpec, after int64, size int, st State) (last, visible, expired int64, err error) {
	if err = setLocal(ctx, tx, synctypes.GUCTrashMaint, "on"); err != nil {
		return 0, 0, 0, err
	}
	err = tx.QueryRow(ctx, fmt.Sprintf(`WITH batch AS (
			SELECT id FROM %[1]s WHERE id > $1 AND deleted_at IS NOT NULL AND purge_after IS NULL
			ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED
		), upd AS (
			UPDATE %[1]s t SET
				trashed_by = CASE WHEN t.deleted_at >= $3 THEN 'legacy' ELSE 'legacy_expired' END,
				purge_after = CASE WHEN t.deleted_at >= $3 THEN t.deleted_at + interval '30 days'
					ELSE $4::timestamptz + make_interval(secs => (abs(hashtext(t.tenant_id::text || ':' || t.mailbox_id::text)::bigint) %% %[2]d)) END
			FROM batch WHERE t.id = batch.id
			RETURNING t.id, t.trashed_by
		)
		SELECT coalesce(max(id), 0), count(*) FILTER (WHERE trashed_by = 'legacy'), count(*) FILTER (WHERE trashed_by = 'legacy_expired') FROM upd`,
		spec.table, spreadSeconds), after, size, st.Cutoff, st.ArmedAt).Scan(&last, &visible, &expired)
	return last, visible, expired, err
}

func legacyExpiredRemaining(ctx context.Context, tx pgx.Tx) (bool, error) {
	var remaining bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailbox_events WHERE deleted_at IS NOT NULL AND trashed_by = 'legacy_expired')
		OR EXISTS (SELECT 1 FROM mailbox_contacts WHERE deleted_at IS NOT NULL AND trashed_by = 'legacy_expired')`).Scan(&remaining)
	return remaining, err
}

// revertExpiredBatch 把已打标 legacy_expired 行的 purge_after 置回 NULL（abort：保持隐藏、不再被清理）。
func revertExpiredBatch(ctx context.Context, tx pgx.Tx, size int) (int64, error) {
	if err := setLocal(ctx, tx, synctypes.GUCTrashMaint, "on"); err != nil {
		return 0, err
	}
	var total int64
	for _, table := range []string{"mailbox_events", "mailbox_contacts"} {
		tag, err := tx.Exec(ctx, fmt.Sprintf(`WITH batch AS (SELECT id FROM %[1]s WHERE trashed_by = 'legacy_expired' AND purge_after IS NOT NULL AND deleted_at IS NOT NULL
				ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED)
			UPDATE %[1]s t SET purge_after = NULL FROM batch WHERE t.id = batch.id`, table), size)
		if err != nil {
			return 0, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// applyPause 把状态置为 paused（调用方已持有状态行锁），记录审计。
func applyPause(ctx context.Context, tx pgx.Tx, st *State, reason string) error {
	st.ResumeStage = st.Stage
	st.Stage = StagePaused
	st.PauseReason = cleanReason(reason)
	return writeAudit(ctx, tx, 0, "trash.backfill.paused", "trash", "backfill", map[string]any{
		"stage": string(st.ResumeStage), "reason": st.PauseReason, "counts": st.Counts, "by": actorFrom(ctx),
	})
}

func cleanReason(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(reason))
	if reason == "" {
		return PauseOperator
	}
	runes := []rune(reason)
	if len(runes) > maxReasonLen {
		runes = runes[:maxReasonLen]
	}
	return string(runes)
}

// Pause 立即停止打标与清理（当前批提交后生效）。已暂停时幂等。
func (b *Backfill) Pause(ctx context.Context, reason string) error {
	return b.control(ctx, func(tx pgx.Tx, st *State) error {
		switch st.Stage {
		case StagePaused:
			return nil
		case StageStamp, StageWait, StagePurge:
			return applyPause(ctx, tx, st, reason)
		default:
			return ErrBadState
		}
	})
}

// Resume 回到暂停前的阶段。因备份恢复暂停的，回到 stamp 重新打标，并把 armed_at 至少顺延到 now+24h，
// 恢复后的墓碑集合需要重新核对（上膛延迟重新计算）。
func (b *Backfill) Resume(ctx context.Context) error {
	return b.control(ctx, func(tx pgx.Tx, st *State) error {
		if st.Stage != StagePaused {
			return ErrBadState
		}
		epoch, err := restoreEpoch(ctx, tx)
		if err != nil {
			return err
		}
		reason := st.PauseReason
		resume := st.ResumeStage
		if resume == "" || resume == StagePaused {
			resume = StageStamp
		}
		if reason == PauseRestore || epoch != st.RestoreEpoch {
			resume = StageStamp
			st.Cursor = Cursor{}
			if later := b.now().Add(armDelay); later.After(st.ArmedAt) {
				st.ArmedAt = later.Truncate(time.Microsecond)
			}
		}
		st.RestoreEpoch = epoch
		st.Stage, st.ResumeStage, st.PauseReason = resume, "", ""
		return writeAudit(ctx, tx, 0, "trash.backfill.resumed", "trash", "backfill", map[string]any{
			"stage": string(st.Stage), "armed_at": st.ArmedAt, "counts": st.Counts, "by": actorFrom(ctx),
		})
	})
}

// Abort 终止清理：已打标的 legacy_expired 行把 purge_after 置回 NULL（保持隐藏、不再被清理，回到升级前「墓碑永久保留」的状态），
// legacy 行保持可见与 30 天到期。需要再次明确启动才会重来。幂等：已 aborted 时继续回滚剩余行。
func (b *Backfill) Abort(ctx context.Context) error {
	err := b.control(ctx, func(tx pgx.Tx, st *State) error {
		switch st.Stage {
		case StageAborted:
			return nil
		case StageStamp, StageWait, StagePurge, StagePaused:
			st.Stage, st.ResumeStage = StageAborted, ""
			return writeAudit(ctx, tx, 0, "trash.backfill.aborted", "trash", "backfill", map[string]any{
				"counts": st.Counts, "by": actorFrom(ctx),
			})
		default:
			return ErrBadState
		}
	})
	if err != nil {
		return err
	}
	// 状态已提交为 aborted（Purger 立即停止）；其余的回滚分批进行，可随时中断再续。
	for {
		tx, terr := b.Pool.PlatformTx(ctx)
		if terr != nil {
			return terr
		}
		n, rerr := revertExpiredBatch(ctx, tx, b.batchSize()*5)
		if rerr != nil {
			_ = tx.Rollback(ctx)
			return rerr
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return cerr
		}
		if n == 0 {
			return nil
		}
	}
}

func (b *Backfill) control(ctx context.Context, fn func(tx pgx.Tx, st *State) error) error {
	if b == nil || b.Pool == nil {
		return ErrInvalid
	}
	tx, err := b.Pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	st, found, err := lockState(ctx, tx)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotStarted
	}
	before := st
	if err = fn(tx, &st); err != nil {
		return err
	}
	if st != before {
		if err = saveState(ctx, tx, st); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	telemetry.SetTrashBackfillStage(string(st.Stage))
	return nil
}

// TenantStatus 是按租户聚合的存量墓碑视图（不含任何条目内容）。
type TenantStatus struct {
	TenantID      int64      `json:"tenant_id"`
	Visible       int64      `json:"visible"`
	ToPurge       int64      `json:"to_purge"`
	Mailboxes     int64      `json:"mailboxes"`
	EarliestPurge *time.Time `json:"earliest_purge,omitempty"`
	LatestPurge   *time.Time `json:"latest_purge,omitempty"`
}

// Status 是 urmailctl / 控制台展示的聚合状态。
type Status struct {
	Started     bool           `json:"started"`
	Stage       Stage          `json:"stage"`
	PauseReason string         `json:"pause_reason,omitempty"`
	ResumeStage Stage          `json:"resume_stage,omitempty"`
	T0          *time.Time     `json:"t0,omitempty"`
	Cutoff      *time.Time     `json:"cutoff,omitempty"`
	ArmedAt     *time.Time     `json:"armed_at,omitempty"`
	Counts      Counts         `json:"counts"`
	Tenants     []TenantStatus `json:"tenants"`
}

// Status 读取状态与按租户的聚合（可见 N / 将清理 N / 涉及邮箱 M / 最早与最晚清理时刻）。
func (b *Backfill) Status(ctx context.Context) (Status, error) {
	if b == nil || b.Pool == nil {
		return Status{}, ErrInvalid
	}
	var out Status
	out.Tenants = []TenantStatus{}
	var raw []byte
	err := b.Pool.QueryRow(ctx, stateSelect).Scan(&raw)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return out, nil
	case err != nil:
		return out, err
	}
	var st State
	if err = json.Unmarshal(raw, &st); err != nil {
		return out, fmt.Errorf("trash backfill: corrupt state: %w", err)
	}
	out.Started, out.Stage, out.PauseReason, out.ResumeStage, out.Counts = true, st.Stage, st.PauseReason, st.ResumeStage, st.Counts
	out.T0, out.Cutoff, out.ArmedAt = &st.T0, &st.Cutoff, &st.ArmedAt
	rows, err := b.Pool.Query(ctx, `SELECT tenant_id,
			count(*) FILTER (WHERE trashed_by = 'legacy'),
			count(*) FILTER (WHERE trashed_by = 'legacy_expired'),
			count(DISTINCT mailbox_id) FILTER (WHERE trashed_by = 'legacy_expired'),
			min(purge_after) FILTER (WHERE trashed_by = 'legacy_expired'),
			max(purge_after) FILTER (WHERE trashed_by = 'legacy_expired')
		FROM (SELECT tenant_id, mailbox_id, trashed_by, purge_after FROM mailbox_events WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL
		      UNION ALL
		      SELECT tenant_id, mailbox_id, trashed_by, purge_after FROM mailbox_contacts WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL) t
		WHERE trashed_by IN ('legacy', 'legacy_expired') GROUP BY tenant_id ORDER BY tenant_id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var ts TenantStatus
		if err = rows.Scan(&ts.TenantID, &ts.Visible, &ts.ToPurge, &ts.Mailboxes, &ts.EarliestPurge, &ts.LatestPurge); err != nil {
			return out, err
		}
		out.Tenants = append(out.Tenants, ts)
	}
	return out, rows.Err()
}

// Run 以固定间隔反复 Tick，直到 ctx 结束（冻结接口 trash.Backfill.Run；urmaild 用 startPeriodicWorker 直接调用 Tick）。
func (b *Backfill) Run(ctx context.Context, every time.Duration, onError func(error)) error {
	if every <= 0 {
		every = 10 * time.Second
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if _, err := b.Tick(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if onError != nil {
				onError(err)
			}
		}
		timer.Reset(every)
	}
}
