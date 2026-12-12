package pluginapi

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

// noteView 是笔记的对外形态。列表不带正文（content_md 省略），详情带正文。
type noteView struct {
	ID                 int64                  `json:"id"`
	SpaceID            int64                  `json:"space_id"`
	Title              string                 `json:"title"`
	ContentMD          *string                `json:"content_md,omitempty"`
	AuthorMailboxID    int64                  `json:"author_mailbox_id"`
	UpdatedByMailboxID *int64                 `json:"updated_by_mailbox_id,omitempty"`
	Version            int                    `json:"version"`
	LinkedTaskIDs      []int64                `json:"linked_task_ids"`
	LinkedMessageRefs  []workspace.MessageRef `json:"linked_message_refs"`
	CreatedAt          time.Time              `json:"created_at"`
	UpdatedAt          time.Time              `json:"updated_at"`
}

func toNoteView(n workspace.Note, withContent bool) noteView {
	v := noteView{
		ID: n.ID, SpaceID: n.SpaceID, Title: n.Title, AuthorMailboxID: n.AuthorMailboxID,
		UpdatedByMailboxID: n.UpdatedByMailboxID, Version: n.Version,
		LinkedTaskIDs: n.LinkedTaskIDs, LinkedMessageRefs: n.LinkedMessageRefs,
		CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
	if v.LinkedTaskIDs == nil {
		v.LinkedTaskIDs = []int64{}
	}
	if v.LinkedMessageRefs == nil {
		v.LinkedMessageRefs = []workspace.MessageRef{}
	}
	if withContent {
		c := n.ContentMD
		v.ContentMD = &c
	}
	return v
}

type noteSpacesIn struct{ target }

type noteListIn struct {
	target
	SpaceID int64 `json:"space_id"`
	Cursor  int64 `json:"cursor"`
	Limit   int   `json:"limit"`
}

type noteIDIn struct {
	target
	ID int64 `json:"id"`
}

type noteCreateIn struct {
	target
	SpaceID       int64   `json:"space_id"`
	Title         string  `json:"title"`
	ContentMD     string  `json:"content_md"`
	LinkedTaskIDs []int64 `json:"linked_task_ids"`
}

type noteUpdateIn struct {
	target
	ID            int64    `json:"id"`
	Title         *string  `json:"title"`
	ContentMD     *string  `json:"content_md"`
	LinkedTaskIDs *[]int64 `json:"linked_task_ids"`
}

func init() {
	register(&OpDef{Name: "notes.spaces.list", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:read", ReadOnly: true, TargetsMailbox: true, exec: execNoteSpacesList})
	register(&OpDef{Name: "notes.list", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:read", ReadOnly: true, TargetsMailbox: true, exec: execNotesList})
	register(&OpDef{Name: "notes.get", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:read", ReadOnly: true, TargetsMailbox: true, exec: execNotesGet})
	register(&OpDef{Name: "notes.create", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:write", exec: execNotesCreate, replay: replayNote})
	register(&OpDef{Name: "notes.update", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:write", exec: execNotesUpdate, replay: replayNote})
	register(&OpDef{Name: "notes.delete", Resource: plugin.WorkspaceResourceNotes, Scope: "workspace.notes:delete", HighRisk: true, exec: execNotesDelete})
}

func execNoteSpacesList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteSpacesIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	spaces, err := a.d.Workspace.ListNoteSpaces(ctx, s.caller.TenantID, s.viewer)
	if err != nil {
		return nil, resourceRef{}, err
	}
	if s.caller.Kind == PrincipalAppService {
		kept := spaces[:0]
		for _, sp := range spaces {
			ok, rerr := a.mailboxInRange(ctx, s, sp.OwnerMailboxID)
			if rerr != nil {
				return nil, resourceRef{}, ErrUnavailable
			}
			if ok {
				kept = append(kept, sp)
			}
		}
		spaces = kept
	}
	if spaces == nil {
		spaces = []workspace.NoteSpace{}
	}
	return map[string]any{"items": spaces}, resourceRef{}, nil
}

func execNotesList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteListIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	limit, err := a.pageSize(in.Limit)
	if err != nil || in.Cursor < 0 || in.SpaceID <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	notes, err := a.d.Workspace.ListNotes(ctx, s.caller.TenantID, s.viewer, in.SpaceID)
	if err != nil {
		return nil, resourceRef{}, err
	}
	if s.caller.Kind == PrincipalAppService {
		kept := notes[:0]
		for _, n := range notes {
			ok, rerr := a.mailboxInRange(ctx, s, n.AuthorMailboxID)
			if rerr != nil {
				return nil, resourceRef{}, ErrUnavailable
			}
			if ok {
				kept = append(kept, n)
			}
		}
		notes = kept
	}
	page, next := pageOf(notes, func(n workspace.Note) int64 { return n.ID }, in.Cursor, limit)
	views := make([]noteView, 0, len(page))
	for _, n := range page {
		views = append(views, toNoteView(n, false))
	}
	return map[string]any{"items": views, "next_cursor": next}, resourceRef{}, nil
}

func execNotesGet(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteIDIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	n, err := a.d.Workspace.GetNote(ctx, s.caller.TenantID, s.viewer, in.ID)
	if err != nil {
		return nil, resourceRef{}, err
	}
	if s.caller.Kind == PrincipalAppService {
		ok, rerr := a.mailboxInRange(ctx, s, n.AuthorMailboxID)
		if rerr != nil {
			return nil, resourceRef{}, ErrUnavailable
		}
		if !ok {
			return nil, resourceRef{}, ErrOutOfRange
		}
	}
	return toNoteView(*n, true), resourceRef{}, nil
}

func execNotesCreate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteCreateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	if len(in.Title) > maxTitleRunes*4 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if err := checkText(in.ContentMD, maxBodyBytes); err != nil {
		return nil, resourceRef{}, err
	}
	n, err := a.d.Workspace.CreateNote(ctx, workspace.CreateNoteInput{
		TenantID: s.caller.TenantID, SpaceID: in.SpaceID, AuthorMailboxID: s.viewer,
		Title: in.Title, ContentMD: in.ContentMD, LinkedTaskIDs: in.LinkedTaskIDs,
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return toNoteView(*n, true), resourceRef{Type: "note", ID: int64ID(n.ID)}, nil
}

func execNotesUpdate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteUpdateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	if in.Title != nil && len(*in.Title) > maxTitleRunes*4 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if in.ContentMD != nil {
		if err := checkText(*in.ContentMD, maxBodyBytes); err != nil {
			return nil, resourceRef{}, err
		}
	}
	upd := workspace.UpdateNoteInput{Title: in.Title, ContentMD: in.ContentMD}
	if in.LinkedTaskIDs != nil {
		upd.SetLinkedTaskIDs = true
		upd.LinkedTaskIDs = *in.LinkedTaskIDs
	}
	n, err := a.d.Workspace.UpdateNote(ctx, s.caller.TenantID, s.viewer, in.ID, upd)
	if err != nil {
		return nil, resourceRef{}, err
	}
	return toNoteView(*n, true), resourceRef{Type: "note", ID: int64ID(n.ID)}, nil
}

func execNotesDelete(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in noteIDIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if a.d.Workspace == nil {
		return nil, resourceRef{}, ErrUnavailable
	}
	if err := a.d.Workspace.DeleteNote(ctx, s.caller.TenantID, s.viewer, in.ID); err != nil {
		return nil, resourceRef{}, err
	}
	return map[string]any{"deleted": true, "id": in.ID}, resourceRef{Type: "note", ID: int64ID(in.ID)}, nil
}

func replayNote(ctx context.Context, a *API, s *subject, ref resourceRef) (any, error) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil || a.d.Workspace == nil {
		return nil, ErrNotFound
	}
	n, err := a.d.Workspace.GetNote(ctx, s.caller.TenantID, s.viewer, id)
	if err != nil {
		return nil, err
	}
	return toNoteView(*n, true), nil
}
