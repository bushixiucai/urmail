package pluginapi

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

// target 是所有操作载荷共有的可选目标邮箱：应用服务主体必填，其余主体只能省略或等于自己。
type target struct {
	MailboxID int64 `json:"mailbox_id,omitempty"`
}

func parseOptionalTime(raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil //nolint:nilnil // absent value
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(*raw))
	if err != nil {
		return nil, ErrInvalidParams
	}
	t = t.UTC()
	return &t, nil
}

func int64ID(id int64) string { return strconv.FormatInt(id, 10) }

const (
	maxTitleRunes = 500
	maxBodyBytes  = 256 << 10
)

func checkText(s string, maxBytes int) error {
	if len(s) > maxBytes {
		return ErrInvalidParams
	}
	return nil
}

type taskListIn struct {
	target
	Status            string `json:"status"`
	AssigneeMailboxID *int64 `json:"assignee_mailbox_id"`
	ScopeType         string `json:"scope_type"`
	ScopeID           *int64 `json:"scope_id"`
	Cursor            int64  `json:"cursor"`
	Limit             int    `json:"limit"`
}

type taskGetIn struct {
	target
	ID int64 `json:"id"`
}

type taskWriteFields struct {
	Title             *string `json:"title"`
	Description       *string `json:"description"`
	Status            *string `json:"status"`
	Priority          *string `json:"priority"`
	DueAt             *string `json:"due_at"`
	AssigneeMailboxID *int64  `json:"assignee_mailbox_id"`
}

type taskCreateIn struct {
	target
	taskWriteFields
	ScopeType string `json:"scope_type"`
	ScopeID   *int64 `json:"scope_id"`
}

type taskUpdateIn struct {
	target
	taskWriteFields
	ID            int64 `json:"id"`
	ClearDueAt    bool  `json:"clear_due_at"`
	ClearAssignee bool  `json:"clear_assignee"`
}

type taskBatchIn struct {
	target
	Items []taskBatchItem `json:"items"`
}

type taskBatchItem struct {
	taskWriteFields
	ScopeType string `json:"scope_type"`
	ScopeID   *int64 `json:"scope_id"`
}

// 工作台任务操作。
func init() {
	register(&OpDef{Name: "tasks.list", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:read", ReadOnly: true, TargetsMailbox: true, exec: execTasksList})
	register(&OpDef{Name: "tasks.get", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:read", ReadOnly: true, TargetsMailbox: true, exec: execTasksGet})
	register(&OpDef{Name: "tasks.create", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:write", exec: execTasksCreate, replay: replayTask})
	register(&OpDef{Name: "tasks.update", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:write", exec: execTasksUpdate, replay: replayTask})
	register(&OpDef{Name: "tasks.delete", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:delete", HighRisk: true, exec: execTasksDelete})
	register(&OpDef{Name: "tasks.create_batch", Resource: plugin.WorkspaceResourceTasks, Scope: "workspace.tasks:bulk_write", HighRisk: true, exec: execTasksCreateBatch})
}

func execTasksList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskListIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	limit, err := a.pageSize(in.Limit)
	if err != nil || in.Cursor < 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	tasks, err := a.d.Workspace.ListTasks(ctx, s.caller.TenantID, s.viewer, workspace.TaskFilter{
		Status: in.Status, AssigneeMailboxID: in.AssigneeMailboxID, ScopeType: in.ScopeType, ScopeID: in.ScopeID,
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	if s.caller.Kind == PrincipalAppService {
		// 服务主体读到的任务必须同时由范围内的邮箱创建，避免经「目标邮箱可见」旁路读到范围外创建的团队任务。
		kept := tasks[:0]
		for _, t := range tasks {
			ok, rerr := a.mailboxInRange(ctx, s, t.CreatorMailboxID)
			if rerr != nil {
				return nil, resourceRef{}, ErrUnavailable
			}
			if ok {
				kept = append(kept, t)
			}
		}
		tasks = kept
	}
	page, next := pageOf(tasks, func(t workspace.Task) int64 { return t.ID }, in.Cursor, limit)
	if page == nil {
		page = []workspace.Task{}
	}
	return map[string]any{"items": page, "next_cursor": next}, resourceRef{}, nil
}

func execTasksGet(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskGetIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	t, err := a.d.Workspace.GetTask(ctx, s.caller.TenantID, s.viewer, in.ID)
	if err != nil {
		return nil, resourceRef{}, err
	}
	if s.caller.Kind == PrincipalAppService {
		ok, rerr := a.mailboxInRange(ctx, s, t.CreatorMailboxID)
		if rerr != nil {
			return nil, resourceRef{}, ErrUnavailable
		}
		if !ok {
			return nil, resourceRef{}, ErrOutOfRange
		}
	}
	return t, resourceRef{}, nil
}

// selfAssignee 校验指派人：首期不允许把任务指派给他人（避免经应用向他人写入 / 触发通知）。
func selfAssignee(s *subject, assignee *int64) error {
	if assignee != nil && *assignee != s.viewer {
		return ErrAssigneeNotSelf
	}
	return nil
}

func checkTaskTexts(f taskWriteFields) error {
	if f.Title != nil && (len(*f.Title) > maxTitleRunes*4) {
		return ErrInvalidParams
	}
	if f.Description != nil {
		return checkText(*f.Description, maxBodyBytes)
	}
	return nil
}

func createTaskFrom(ctx context.Context, a *API, s *subject, f taskWriteFields, scopeType string, scopeID *int64) (*workspace.Task, error) {
	if a.d.Workspace == nil {
		return nil, ErrUnavailable
	}
	if err := checkTaskTexts(f); err != nil {
		return nil, err
	}
	if err := selfAssignee(s, f.AssigneeMailboxID); err != nil {
		return nil, err
	}
	due, err := parseOptionalTime(f.DueAt)
	if err != nil {
		return nil, err
	}
	in := workspace.CreateTaskInput{
		TenantID: s.caller.TenantID, CreatorMailboxID: s.viewer, AssigneeMailboxID: f.AssigneeMailboxID,
		DueAt: due, ScopeType: scopeType, ScopeID: scopeID,
	}
	if f.Title != nil {
		in.Title = *f.Title
	}
	if f.Description != nil {
		in.Description = *f.Description
	}
	if f.Status != nil {
		in.Status = *f.Status
	}
	if f.Priority != nil {
		in.Priority = *f.Priority
	}
	return a.d.Workspace.CreateTask(ctx, in)
}

func execTasksCreate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskCreateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	t, err := createTaskFrom(ctx, a, s, in.taskWriteFields, in.ScopeType, in.ScopeID)
	if err != nil {
		return nil, resourceRef{}, err
	}
	return t, resourceRef{Type: "task", ID: int64ID(t.ID)}, nil
}

func execTasksUpdate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskUpdateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	if err := checkTaskTexts(in.taskWriteFields); err != nil {
		return nil, resourceRef{}, err
	}
	if err := selfAssignee(s, in.AssigneeMailboxID); err != nil {
		return nil, resourceRef{}, err
	}
	due, err := parseOptionalTime(in.DueAt)
	if err != nil {
		return nil, resourceRef{}, err
	}
	t, err := a.d.Workspace.UpdateTask(ctx, s.caller.TenantID, s.viewer, in.ID, workspace.UpdateTaskInput{
		Title: in.Title, Description: in.Description, Status: in.Status, Priority: in.Priority,
		DueAt: due, ClearDueAt: in.ClearDueAt, AssigneeMailboxID: in.AssigneeMailboxID, ClearAssignee: in.ClearAssignee,
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return t, resourceRef{Type: "task", ID: int64ID(t.ID)}, nil
}

func execTasksDelete(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskGetIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	if err := a.d.Workspace.DeleteTask(ctx, s.caller.TenantID, s.viewer, in.ID); err != nil {
		return nil, resourceRef{}, err
	}
	return map[string]any{"deleted": true, "id": in.ID}, resourceRef{Type: "task", ID: int64ID(in.ID)}, nil
}

func execTasksCreateBatch(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in taskBatchIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if len(in.Items) == 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if len(in.Items) > a.limits.MaxBatch {
		return nil, resourceRef{}, ErrBatchTooLarge
	}
	type itemResult struct {
		Index int    `json:"index"`
		OK    bool   `json:"ok"`
		ID    int64  `json:"id,omitempty"`
		Code  string `json:"code,omitempty"`
	}
	results := make([]itemResult, 0, len(in.Items))
	created := 0
	for i, item := range in.Items {
		t, err := createTaskFrom(ctx, a, s, item.taskWriteFields, item.ScopeType, item.ScopeID)
		if err != nil {
			results = append(results, itemResult{Index: i, Code: asError(err).Code})
			continue
		}
		created++
		results = append(results, itemResult{Index: i, OK: true, ID: t.ID})
	}
	return map[string]any{"results": results, "created": created}, resourceRef{Type: "task_batch", ID: strconv.Itoa(created)}, nil
}

func replayTask(ctx context.Context, a *API, s *subject, ref resourceRef) (any, error) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil || a.d.Workspace == nil {
		return nil, ErrNotFound
	}
	return a.d.Workspace.GetTask(ctx, s.caller.TenantID, s.viewer, id)
}
