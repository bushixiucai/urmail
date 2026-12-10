package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubBuiltinAccess bool

func (allowed stubBuiltinAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return bool(allowed), nil
}

type stubWorkspaceStore struct {
	mu           sync.Mutex
	nextID       int64
	activeMboxes map[int64]map[int64]bool
	deptMembers  map[int64]map[int64]map[int64]bool
	groupMembers map[int64]map[int64]map[int64]bool
	tasks        map[int64]workspace.Task
	spaces       map[int64]workspace.NoteSpace
	notes        map[int64]workspace.Note
	revisions    map[int64][]workspace.NoteRevision
	comments     map[int64][]workspace.NoteComment
	attachments  map[int64]workspace.NoteAttachment
}

func newStubWorkspaceStore() *stubWorkspaceStore {
	return &stubWorkspaceStore{
		nextID:       1,
		activeMboxes: map[int64]map[int64]bool{1: {10: true, 20: true}},
		deptMembers:  make(map[int64]map[int64]map[int64]bool),
		groupMembers: make(map[int64]map[int64]map[int64]bool),
		tasks:        make(map[int64]workspace.Task),
		spaces:       make(map[int64]workspace.NoteSpace),
		notes:        make(map[int64]workspace.Note),
		revisions:    make(map[int64][]workspace.NoteRevision),
		comments:     make(map[int64][]workspace.NoteComment),
		attachments:  make(map[int64]workspace.NoteAttachment),
	}
}

func (s *stubWorkspaceStore) alloc() int64 {
	id := s.nextID
	s.nextID++
	return id
}

func (s *stubWorkspaceStore) IsActiveMailbox(_ context.Context, tenantID, mailboxID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeMboxes[tenantID][mailboxID], nil
}

func (s *stubWorkspaceStore) IsDepartmentMember(_ context.Context, tenantID, departmentID, mailboxID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deptMembers[tenantID] == nil {
		return false, nil
	}
	return s.deptMembers[tenantID][departmentID][mailboxID], nil
}

func (s *stubWorkspaceStore) IsGroupMember(_ context.Context, tenantID, groupID, mailboxID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.groupMembers[tenantID] == nil {
		return false, nil
	}
	return s.groupMembers[tenantID][groupID][mailboxID], nil
}

func (s *stubWorkspaceStore) CreateTask(_ context.Context, task workspace.Task) (*workspace.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	task.ID = s.alloc()
	task.CreatedAt = now
	task.UpdatedAt = now
	s.tasks[task.ID] = task
	cp := task
	return &cp, nil
}

func (s *stubWorkspaceStore) GetTask(_ context.Context, tenantID, taskID int64) (*workspace.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[taskID]
	if !ok || t.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	cp := t
	return &cp, nil
}

func (s *stubWorkspaceStore) ListTasks(_ context.Context, tenantID int64, filter workspace.TaskFilter) ([]workspace.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []workspace.Task
	for _, t := range s.tasks {
		if t.TenantID != tenantID {
			continue
		}
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.ScopeType != "" && t.ScopeType != filter.ScopeType {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *stubWorkspaceStore) UpdateTask(_ context.Context, task workspace.Task) (*workspace.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[task.ID]; !ok {
		return nil, workspace.ErrNotFound
	}
	task.UpdatedAt = time.Now().UTC()
	s.tasks[task.ID] = task
	cp := task
	return &cp, nil
}

func (s *stubWorkspaceStore) DeleteTask(_ context.Context, tenantID, taskID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[taskID]
	if !ok || t.TenantID != tenantID {
		return workspace.ErrNotFound
	}
	delete(s.tasks, taskID)
	return nil
}

func (s *stubWorkspaceStore) CreateNoteSpace(_ context.Context, space workspace.NoteSpace) (*workspace.NoteSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	space.ID = s.alloc()
	space.CreatedAt = now
	space.UpdatedAt = now
	s.spaces[space.ID] = space
	cp := space
	return &cp, nil
}

func (s *stubWorkspaceStore) GetNoteSpace(_ context.Context, tenantID, spaceID int64) (*workspace.NoteSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp, ok := s.spaces[spaceID]
	if !ok || sp.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	cp := sp
	return &cp, nil
}

func (s *stubWorkspaceStore) ListNoteSpaces(_ context.Context, tenantID int64) ([]workspace.NoteSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []workspace.NoteSpace
	for _, sp := range s.spaces {
		if sp.TenantID == tenantID {
			out = append(out, sp)
		}
	}
	return out, nil
}

func (s *stubWorkspaceStore) UpdateNoteSpace(_ context.Context, space workspace.NoteSpace) (*workspace.NoteSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.spaces[space.ID]
	if !ok || cur.TenantID != space.TenantID {
		return nil, workspace.ErrNotFound
	}
	space.UpdatedAt = time.Now().UTC()
	s.spaces[space.ID] = space
	cp := space
	return &cp, nil
}

func (s *stubWorkspaceStore) DeleteNoteSpace(_ context.Context, tenantID, spaceID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.spaces[spaceID]
	if !ok || cur.TenantID != tenantID {
		return workspace.ErrNotFound
	}
	delete(s.spaces, spaceID)
	for id, n := range s.notes {
		if n.TenantID == tenantID && n.SpaceID == spaceID {
			delete(s.notes, id)
		}
	}
	return nil
}

func (s *stubWorkspaceStore) CreateNote(_ context.Context, note workspace.Note) (*workspace.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	note.ID = s.alloc()
	note.CreatedAt = now
	note.UpdatedAt = now
	ed := note.AuthorMailboxID
	note.UpdatedByMailboxID = &ed
	s.notes[note.ID] = note
	s.revisions[note.ID] = append(s.revisions[note.ID], workspace.NoteRevision{
		ID:              s.alloc(),
		NoteID:          note.ID,
		Version:         note.Version,
		Title:           note.Title,
		ContentMD:       note.ContentMD,
		EditorMailboxID: &ed,
		CreatedAt:       now,
	})
	cp := note
	return &cp, nil
}

func (s *stubWorkspaceStore) GetNote(_ context.Context, tenantID, noteID int64) (*workspace.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	cp := n
	return &cp, nil
}

func (s *stubWorkspaceStore) ListNotes(_ context.Context, tenantID, spaceID int64) ([]workspace.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []workspace.Note
	for _, n := range s.notes {
		if n.TenantID == tenantID && n.SpaceID == spaceID {
			out = append(out, n)
		}
	}
	return out, nil
}

func (s *stubWorkspaceStore) UpdateNote(_ context.Context, note workspace.Note, recordRevision bool) (*workspace.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.notes[note.ID]; !ok {
		return nil, workspace.ErrNotFound
	}
	now := time.Now().UTC()
	note.UpdatedAt = now
	s.notes[note.ID] = note
	if recordRevision {
		s.revisions[note.ID] = append(s.revisions[note.ID], workspace.NoteRevision{
			ID:              s.alloc(),
			NoteID:          note.ID,
			Version:         note.Version,
			Title:           note.Title,
			ContentMD:       note.ContentMD,
			EditorMailboxID: note.UpdatedByMailboxID,
			CreatedAt:       now,
		})
	}
	cp := note
	return &cp, nil
}

func (s *stubWorkspaceStore) DeleteNote(_ context.Context, tenantID, noteID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return workspace.ErrNotFound
	}
	delete(s.notes, noteID)
	return nil
}

func (s *stubWorkspaceStore) ListRevisions(_ context.Context, tenantID, noteID int64) ([]workspace.NoteRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.notes[noteID]; !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	revs := slices.Clone(s.revisions[noteID])
	slices.Reverse(revs)
	return revs, nil
}

func (s *stubWorkspaceStore) GetRevision(_ context.Context, tenantID, noteID, revisionID int64) (*workspace.NoteRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.notes[noteID]; !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	for _, r := range s.revisions[noteID] {
		if r.ID == revisionID {
			cp := r
			return &cp, nil
		}
	}
	return nil, workspace.ErrNotFound
}

func (s *stubWorkspaceStore) ListComments(_ context.Context, tenantID, noteID int64) ([]workspace.NoteComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.notes[noteID]; !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	return slices.Clone(s.comments[noteID]), nil
}

func (s *stubWorkspaceStore) GetComment(_ context.Context, tenantID, noteID, commentID int64) (*workspace.NoteComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.notes[noteID]; !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	for _, c := range s.comments[noteID] {
		if c.ID == commentID {
			cp := c
			return &cp, nil
		}
	}
	return nil, workspace.ErrNotFound
}

func (s *stubWorkspaceStore) AddComment(_ context.Context, comment workspace.NoteComment) (*workspace.NoteComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	comment.ID = s.alloc()
	comment.CreatedAt = now
	comment.UpdatedAt = now
	s.comments[comment.NoteID] = append(s.comments[comment.NoteID], comment)
	cp := comment
	return &cp, nil
}

func (s *stubWorkspaceStore) DeleteComment(_ context.Context, tenantID, noteID, commentID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.notes[noteID]; !ok || n.TenantID != tenantID {
		return workspace.ErrNotFound
	}
	list := s.comments[noteID]
	for i, c := range list {
		if c.ID == commentID {
			s.comments[noteID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return workspace.ErrNotFound
}

func (s *stubWorkspaceStore) CreateAttachment(_ context.Context, att workspace.NoteAttachment) (*workspace.NoteAttachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	att.ID = s.alloc()
	att.CreatedAt = time.Now().UTC()
	att.Data = slices.Clone(att.Data)
	s.attachments[att.ID] = att
	cp := att
	return &cp, nil
}

func (s *stubWorkspaceStore) GetAttachment(_ context.Context, tenantID, attachmentID int64) (*workspace.NoteAttachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	att, ok := s.attachments[attachmentID]
	if !ok {
		return nil, workspace.ErrNotFound
	}
	if n, ok := s.notes[att.NoteID]; !ok || n.TenantID != tenantID {
		return nil, workspace.ErrNotFound
	}
	cp := att
	return &cp, nil
}

func newWorkspaceTestRouter(h *WorkspaceAppsHandler, mailboxID int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	grp := r.Group("/api/v1/mailbox")
	grp.Use(func(c *gin.Context) {
		if mailboxID > 0 {
			c.Set(middleware.ContextMailboxSession, webmail.Session{
				TenantID:  1,
				MailboxID: mailboxID,
				Address:   fmt.Sprintf("user%d@example.com", mailboxID),
			})
		}
		c.Next()
	})
	h.RegisterMailboxRoutes(grp)
	return r
}

func TestWorkspaceAppsHandlerTasksFlow(t *testing.T) {
	st := newStubWorkspaceStore()
	h := &WorkspaceAppsHandler{AppAccess: stubBuiltinAccess(true), Service: workspace.NewService(st)}
	r := newWorkspaceTestRouter(h, 10)

	// Unauthenticated check
	unauthR := newWorkspaceTestRouter(h, 0)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/workspace/tasks", nil)
	w := httptest.NewRecorder()
	unauthR.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", w.Code)
	}

	// Create task
	body := `{"title":"Ship W4","priority":"high","scope_type":"personal"}`
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/tasks", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateTask status=%d body=%s", w.Code, w.Body.String())
	}
	var createResp struct {
		Task workspace.Task `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal task: %v", err)
	}

	// Update task status
	patchBody := `{"status":"in_progress","position":2}`
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/tasks/%d", createResp.Task.ID), bytes.NewBufferString(patchBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateTask status=%d body=%s", w.Code, w.Body.String())
	}

	// Create task from email
	emailBody := `{"source_folder":"INBOX","source_message_uid":77,"source_subject":"Follow up","scope_type":"team"}`
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/tasks/from-email", bytes.NewBufferString(emailBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateTaskFromEmail status=%d body=%s", w.Code, w.Body.String())
	}

	// List tasks
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/workspace/tasks?scope_type=team", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ListTasks status=%d body=%s", w.Code, w.Body.String())
	}

	// Cross-user isolation on personal task
	otherR := newWorkspaceTestRouter(h, 20)
	req = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, fmt.Sprintf("/api/v1/mailbox/workspace/tasks/%d", createResp.Task.ID), nil)
	w = httptest.NewRecorder()
	otherR.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-user delete, got %d", w.Code)
	}
}

func TestWorkspaceAppsHandlerNotesAndAttachmentsFlow(t *testing.T) {
	st := newStubWorkspaceStore()
	h := &WorkspaceAppsHandler{AppAccess: stubBuiltinAccess(true), Service: workspace.NewService(st)}
	r := newWorkspaceTestRouter(h, 10)

	// Create note space
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/note-spaces", bytes.NewBufferString(`{"name":"Team Space","visibility":"team"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateNoteSpace status=%d body=%s", w.Code, w.Body.String())
	}
	var spResp struct {
		Space workspace.NoteSpace `json:"space"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &spResp)

	// Create note
	noteReq := fmt.Sprintf(`{"space_id":%d,"title":"Runbook","content_md":"# V1"}`, spResp.Space.ID)
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/notes", bytes.NewBufferString(noteReq))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateNote status=%d body=%s", w.Code, w.Body.String())
	}
	var noteResp struct {
		Note workspace.Note `json:"note"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &noteResp)

	// Update note -> version 2
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d", noteResp.Note.ID), bytes.NewBufferString(`{"content_md":"# V2"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateNote status=%d body=%s", w.Code, w.Body.String())
	}

	// List revisions
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d/revisions", noteResp.Note.ID), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ListRevisions status=%d body=%s", w.Code, w.Body.String())
	}
	var revResp struct {
		Revisions []workspace.NoteRevision `json:"revisions"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &revResp)
	if len(revResp.Revisions) != 2 {
		t.Fatalf("expected 2 revisions, got %d", len(revResp.Revisions))
	}

	// Restore v1
	var v1ID int64
	for _, rev := range revResp.Revisions {
		if rev.Version == 1 {
			v1ID = rev.ID
		}
	}
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d/revisions/%d/restore", noteResp.Note.ID, v1ID), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("RestoreRevision status=%d body=%s", w.Code, w.Body.String())
	}

	// Add comment
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d/comments", noteResp.Note.ID), bytes.NewBufferString(`{"body":"Nice!"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("AddComment status=%d body=%s", w.Code, w.Body.String())
	}

	// Upload PNG attachment
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="shot.png"`)
	hdr.Set("Content-Type", "image/png")
	part, _ := mw.CreatePart(hdr)
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	_, _ = part.Write(pngBytes)
	_ = mw.Close()

	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d/attachments", noteResp.Note.ID), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("UploadAttachment status=%d body=%s", w.Code, w.Body.String())
	}
	var attResp struct {
		Attachment workspace.NoteAttachment `json:"attachment"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &attResp)

	// Download attachment
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/api/v1/mailbox/workspace/notes/attachments/%d", attResp.Attachment.ID), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("GetAttachment status=%d len=%d", w.Code, w.Body.Len())
	}
}

func TestWorkspaceAppsHandlerRecentNotes(t *testing.T) {
	st := newStubWorkspaceStore()
	h := &WorkspaceAppsHandler{AppAccess: stubBuiltinAccess(true), Service: workspace.NewService(st)}
	r10 := newWorkspaceTestRouter(h, 10)
	r20 := newWorkspaceTestRouter(h, 20)

	createSpace := func(r http.Handler, body string) int64 {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/note-spaces", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("CreateNoteSpace status=%d body=%s", w.Code, w.Body.String())
		}
		var resp struct {
			Space workspace.NoteSpace `json:"space"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp.Space.ID
	}

	createNote := func(r http.Handler, spaceID int64, title string) int64 {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/notes", bytes.NewBufferString(fmt.Sprintf(`{"space_id":%d,"title":%q,"content_md":"body"}`, spaceID, title)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("CreateNote status=%d body=%s", w.Code, w.Body.String())
		}
		var resp struct {
			Note workspace.Note `json:"note"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp.Note.ID
	}

	personal10 := createSpace(r10, `{"name":"My Private","visibility":"personal"}`)
	teamSpace := createSpace(r10, `{"name":"Engineering","visibility":"team"}`)
	personal20 := createSpace(r20, `{"name":"Other Private","visibility":"personal"}`)

	_ = createNote(r20, personal20, "Secret Note")
	n1 := createNote(r10, personal10, "Personal Note 1")
	n2 := createNote(r10, teamSpace, "Team Note 1")
	n3 := createNote(r10, personal10, "Personal Note 2")

	// Set deterministic UpdatedAt ordering: n2 newest, then n3, then n1
	now := time.Now().UTC()
	st.mu.Lock()
	for id, note := range st.notes {
		switch id {
		case n1:
			note.UpdatedAt = now.Add(-3 * time.Minute)
		case n3:
			note.UpdatedAt = now.Add(-2 * time.Minute)
		case n2:
			note.UpdatedAt = now.Add(-1 * time.Minute)
		}
		st.notes[id] = note
	}
	st.mu.Unlock()

	// Invalid recent parameter
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/workspace/notes?recent=0", nil)
	w := httptest.NewRecorder()
	r10.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for recent=0, got %d", w.Code)
	}

	// Recent=5 across visible spaces (excludes mailbox 20's personal space)
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/workspace/notes?recent=5", nil)
	w = httptest.NewRecorder()
	r10.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ListNotes recent=5 status=%d body=%s", w.Code, w.Body.String())
	}
	var recentResp struct {
		Notes []struct {
			workspace.Note
			SpaceName string `json:"space_name"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &recentResp); err != nil {
		t.Fatalf("unmarshal recent notes: %v", err)
	}
	if len(recentResp.Notes) != 3 {
		t.Fatalf("expected 3 visible notes, got %d", len(recentResp.Notes))
	}
	if recentResp.Notes[0].ID != n2 || recentResp.Notes[0].SpaceName != "Engineering" {
		t.Fatalf("expected newest note %d in Engineering, got id=%d space=%q", n2, recentResp.Notes[0].ID, recentResp.Notes[0].SpaceName)
	}
	if recentResp.Notes[1].ID != n3 || recentResp.Notes[1].SpaceName != "My Private" {
		t.Fatalf("expected second note %d in My Private, got id=%d space=%q", n3, recentResp.Notes[1].ID, recentResp.Notes[1].SpaceName)
	}
	if recentResp.Notes[2].ID != n1 || recentResp.Notes[2].SpaceName != "My Private" {
		t.Fatalf("expected third note %d in My Private, got id=%d space=%q", n1, recentResp.Notes[2].ID, recentResp.Notes[2].SpaceName)
	}
	for _, note := range recentResp.Notes {
		if note.Title == "Secret Note" {
			t.Fatalf("visibility isolation violated: saw other user's personal note")
		}
	}

	// Limit clamping / truncation: recent=2 returns only top 2
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/workspace/notes?recent=2", nil)
	w = httptest.NewRecorder()
	r10.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ListNotes recent=2 status=%d", w.Code)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &recentResp)
	if len(recentResp.Notes) != 2 {
		t.Fatalf("expected 2 notes for recent=2, got %d", len(recentResp.Notes))
	}
}

func TestWorkspaceAppsNoteSpaceOwnershipAndNoteConflictHTTP(t *testing.T) {
	st := newStubWorkspaceStore()
	h := &WorkspaceAppsHandler{AppAccess: stubBuiltinAccess(true), Service: workspace.NewService(st)}

	newRouter := func(mailboxID int64, admin bool) *gin.Engine {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: mailboxID})
			if admin {
				c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 99, IsSuperAdmin: true})
			}
			c.Next()
		})
		h.RegisterMailboxRoutes(r.Group("/api/v1/mailbox"))
		return r
	}

	rOwner := newRouter(10, false)
	rOther := newRouter(20, false)
	rAdmin := newRouter(20, true)

	// Owner creates a team note space.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/workspace/note-spaces", bytes.NewBufferString(`{"name":"Team","visibility":"team"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	rOwner.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create space status=%d body=%s", w.Code, w.Body.String())
	}
	var spResp struct {
		Space workspace.NoteSpace `json:"space"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &spResp)

	// Non-owner non-admin cannot PATCH or DELETE the team space.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/note-spaces/%d", spResp.Space.ID), bytes.NewBufferString(`{"name":"Hijack"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	rOther.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-owner PATCH status=%d; want 403", w.Code)
	}

	req = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, fmt.Sprintf("/api/v1/mailbox/workspace/note-spaces/%d", spResp.Space.ID), nil)
	w = httptest.NewRecorder()
	rOther.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-owner DELETE status=%d; want 403", w.Code)
	}

	// Console admin can PATCH and DELETE the team space.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/note-spaces/%d", spResp.Space.ID), bytes.NewBufferString(`{"name":"AdminRenamed"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	rAdmin.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin PATCH status=%d body=%s; want 200", w.Code, w.Body.String())
	}

	req = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, fmt.Sprintf("/api/v1/mailbox/workspace/note-spaces/%d", spResp.Space.ID), nil)
	w = httptest.NewRecorder()
	rAdmin.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("admin DELETE status=%d; want 204", w.Code)
	}

	// writeWorkspaceError maps ErrConflict to 409 Conflict.
	w = httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeWorkspaceError(c, workspace.ErrConflict)
	if w.Code != http.StatusConflict {
		t.Fatalf("writeWorkspaceError(ErrConflict) status=%d; want 409", w.Code)
	}
}

func TestWorkspaceAppsDisabledRoutes(t *testing.T) {
	r := newWorkspaceTestRouter(&WorkspaceAppsHandler{AppAccess: stubBuiltinAccess(false)}, 10)
	for _, route := range r.Routes() {
		path := route.Path
		for _, param := range []string{":id", ":revId", ":commentId", ":attId"} {
			path = strings.ReplaceAll(path, param, "1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), route.Method, path, nil))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "APP_DISABLED") {
			t.Errorf("%s %s: %d %s", route.Method, path, w.Code, w.Body.String())
		}
	}
}
