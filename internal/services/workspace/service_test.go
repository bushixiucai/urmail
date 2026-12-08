package workspace

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

type memStore struct {
	mu           sync.Mutex
	nextID       int64
	activeMboxes map[int64]map[int64]bool
	deptMembers  map[int64]map[int64]map[int64]bool // tenant -> dept -> mailbox
	groupMembers map[int64]map[int64]map[int64]bool // tenant -> group -> mailbox
	tasks        map[int64]Task
	spaces       map[int64]NoteSpace
	notes        map[int64]Note
	revisions    map[int64][]NoteRevision
	comments     map[int64][]NoteComment
	attachments  map[int64]NoteAttachment
}

func newMemStore() *memStore {
	return &memStore{
		nextID:       1,
		activeMboxes: make(map[int64]map[int64]bool),
		deptMembers:  make(map[int64]map[int64]map[int64]bool),
		groupMembers: make(map[int64]map[int64]map[int64]bool),
		tasks:        make(map[int64]Task),
		spaces:       make(map[int64]NoteSpace),
		notes:        make(map[int64]Note),
		revisions:    make(map[int64][]NoteRevision),
		comments:     make(map[int64][]NoteComment),
		attachments:  make(map[int64]NoteAttachment),
	}
}

func (m *memStore) addActiveMailbox(tenantID, mailboxID int64) {
	if m.activeMboxes[tenantID] == nil {
		m.activeMboxes[tenantID] = make(map[int64]bool)
	}
	m.activeMboxes[tenantID][mailboxID] = true
}

func (m *memStore) addDeptMember(tenantID, deptID, mailboxID int64) {
	if m.deptMembers[tenantID] == nil {
		m.deptMembers[tenantID] = make(map[int64]map[int64]bool)
	}
	if m.deptMembers[tenantID][deptID] == nil {
		m.deptMembers[tenantID][deptID] = make(map[int64]bool)
	}
	m.deptMembers[tenantID][deptID][mailboxID] = true
}

func (m *memStore) addGroupMember(tenantID, groupID, mailboxID int64) {
	if m.groupMembers[tenantID] == nil {
		m.groupMembers[tenantID] = make(map[int64]map[int64]bool)
	}
	if m.groupMembers[tenantID][groupID] == nil {
		m.groupMembers[tenantID][groupID] = make(map[int64]bool)
	}
	m.groupMembers[tenantID][groupID][mailboxID] = true
}

func (m *memStore) allocID() int64 {
	id := m.nextID
	m.nextID++
	return id
}

func (m *memStore) IsActiveMailbox(_ context.Context, tenantID, mailboxID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeMboxes[tenantID][mailboxID], nil
}

func (m *memStore) IsDepartmentMember(_ context.Context, tenantID, departmentID, mailboxID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deptMembers[tenantID] == nil {
		return false, nil
	}
	return m.deptMembers[tenantID][departmentID][mailboxID], nil
}

func (m *memStore) IsGroupMember(_ context.Context, tenantID, groupID, mailboxID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.groupMembers[tenantID] == nil {
		return false, nil
	}
	return m.groupMembers[tenantID][groupID][mailboxID], nil
}

func (m *memStore) CreateTask(_ context.Context, task Task) (*Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	task.ID = m.allocID()
	task.CreatedAt = now
	task.UpdatedAt = now
	m.tasks[task.ID] = task
	cp := task
	return &cp, nil
}

func (m *memStore) GetTask(_ context.Context, tenantID, taskID int64) (*Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.TenantID != tenantID {
		return nil, ErrNotFound
	}
	cp := t
	return &cp, nil
}

func (m *memStore) ListTasks(_ context.Context, tenantID int64, filter TaskFilter) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Task
	for _, t := range m.tasks {
		if t.TenantID != tenantID {
			continue
		}
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.AssigneeMailboxID != nil {
			if t.AssigneeMailboxID == nil || *t.AssigneeMailboxID != *filter.AssigneeMailboxID {
				continue
			}
		}
		if filter.ScopeType != "" && t.ScopeType != filter.ScopeType {
			continue
		}
		if filter.ScopeID != nil {
			if t.ScopeID == nil || *t.ScopeID != *filter.ScopeID {
				continue
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func (m *memStore) UpdateTask(_ context.Context, task Task) (*Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.tasks[task.ID]
	if !ok || existing.TenantID != task.TenantID {
		return nil, ErrNotFound
	}
	task.UpdatedAt = time.Now().UTC()
	m.tasks[task.ID] = task
	cp := task
	return &cp, nil
}

func (m *memStore) DeleteTask(_ context.Context, tenantID, taskID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.tasks, taskID)
	return nil
}

func (m *memStore) CreateNoteSpace(_ context.Context, space NoteSpace) (*NoteSpace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	space.ID = m.allocID()
	space.CreatedAt = now
	space.UpdatedAt = now
	m.spaces[space.ID] = space
	cp := space
	return &cp, nil
}

func (m *memStore) GetNoteSpace(_ context.Context, tenantID, spaceID int64) (*NoteSpace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.spaces[spaceID]
	if !ok || sp.TenantID != tenantID {
		return nil, ErrNotFound
	}
	cp := sp
	return &cp, nil
}

func (m *memStore) ListNoteSpaces(_ context.Context, tenantID int64) ([]NoteSpace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NoteSpace
	for _, sp := range m.spaces {
		if sp.TenantID == tenantID {
			out = append(out, sp)
		}
	}
	return out, nil
}

func (m *memStore) UpdateNoteSpace(_ context.Context, space NoteSpace) (*NoteSpace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.spaces[space.ID]
	if !ok || cur.TenantID != space.TenantID {
		return nil, ErrNotFound
	}
	space.UpdatedAt = time.Now().UTC()
	m.spaces[space.ID] = space
	cp := space
	return &cp, nil
}

func (m *memStore) DeleteNoteSpace(_ context.Context, tenantID, spaceID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.spaces[spaceID]
	if !ok || cur.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.spaces, spaceID)
	for id, n := range m.notes {
		if n.TenantID == tenantID && n.SpaceID == spaceID {
			delete(m.notes, id)
		}
	}
	return nil
}

func (m *memStore) CreateNote(_ context.Context, note Note) (*Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	note.ID = m.allocID()
	note.CreatedAt = now
	note.UpdatedAt = now
	editor := note.AuthorMailboxID
	note.UpdatedByMailboxID = &editor
	m.notes[note.ID] = note
	m.revisions[note.ID] = append(m.revisions[note.ID], NoteRevision{
		ID:              m.allocID(),
		NoteID:          note.ID,
		Version:         note.Version,
		Title:           note.Title,
		ContentMD:       note.ContentMD,
		EditorMailboxID: &editor,
		CreatedAt:       now,
	})
	cp := note
	return &cp, nil
}

func (m *memStore) GetNote(_ context.Context, tenantID, noteID int64) (*Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	cp := n
	return &cp, nil
}

func (m *memStore) ListNotes(_ context.Context, tenantID, spaceID int64) ([]Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Note
	for _, n := range m.notes {
		if n.TenantID == tenantID && n.SpaceID == spaceID {
			out = append(out, n)
		}
	}
	return out, nil
}

func (m *memStore) UpdateNote(_ context.Context, note Note, recordRevision bool) (*Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.notes[note.ID]
	if !ok || existing.TenantID != note.TenantID {
		return nil, ErrNotFound
	}
	expectedVersion := note.Version
	if recordRevision {
		expectedVersion = note.Version - 1
	}
	if existing.Version != expectedVersion {
		return nil, ErrConflict
	}
	now := time.Now().UTC()
	note.UpdatedAt = now
	m.notes[note.ID] = note
	if recordRevision {
		m.revisions[note.ID] = append(m.revisions[note.ID], NoteRevision{
			ID:              m.allocID(),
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

func (m *memStore) DeleteNote(_ context.Context, tenantID, noteID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.notes, noteID)
	delete(m.revisions, noteID)
	delete(m.comments, noteID)
	return nil
}

func (m *memStore) ListRevisions(_ context.Context, tenantID, noteID int64) ([]NoteRevision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	revs := slices.Clone(m.revisions[noteID])
	slices.Reverse(revs)
	return revs, nil
}

func (m *memStore) GetRevision(_ context.Context, tenantID, noteID, revisionID int64) (*NoteRevision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	for _, r := range m.revisions[noteID] {
		if r.ID == revisionID {
			cp := r
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *memStore) ListComments(_ context.Context, tenantID, noteID int64) ([]NoteComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	return slices.Clone(m.comments[noteID]), nil
}

func (m *memStore) GetComment(_ context.Context, tenantID, noteID, commentID int64) (*NoteComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	for _, c := range m.comments[noteID] {
		if c.ID == commentID {
			cp := c
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *memStore) AddComment(_ context.Context, comment NoteComment) (*NoteComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	comment.ID = m.allocID()
	comment.CreatedAt = now
	comment.UpdatedAt = now
	m.comments[comment.NoteID] = append(m.comments[comment.NoteID], comment)
	cp := comment
	return &cp, nil
}

func (m *memStore) DeleteComment(_ context.Context, tenantID, noteID, commentID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.TenantID != tenantID {
		return ErrNotFound
	}
	list := m.comments[noteID]
	for i, c := range list {
		if c.ID == commentID {
			m.comments[noteID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) CreateAttachment(_ context.Context, att NoteAttachment) (*NoteAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	att.ID = m.allocID()
	att.CreatedAt = time.Now().UTC()
	att.Data = slices.Clone(att.Data)
	m.attachments[att.ID] = att
	cp := att
	return &cp, nil
}

func (m *memStore) GetAttachment(_ context.Context, tenantID, attachmentID int64) (*NoteAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	att, ok := m.attachments[attachmentID]
	if !ok {
		return nil, ErrNotFound
	}
	n, ok := m.notes[att.NoteID]
	if !ok || n.TenantID != tenantID {
		return nil, ErrNotFound
	}
	cp := att
	return &cp, nil
}

func TestTasksBoardAndEmailToTask(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	st.addActiveMailbox(1, 10)
	st.addActiveMailbox(1, 20)
	svc := NewService(st)

	// Create personal task
	assignee := int64(20)
	t1, err := svc.CreateTask(ctx, CreateTaskInput{
		TenantID:          1,
		CreatorMailboxID:  10,
		AssigneeMailboxID: &assignee,
		Title:             "Prepare release notes",
		Priority:          TaskPriorityHigh,
		ScopeType:         ScopePersonal,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if t1.Status != TaskStatusTodo {
		t.Fatalf("expected default status todo, got %s", t1.Status)
	}

	// Transition board status todo -> in_progress -> done -> archived
	for _, next := range []string{TaskStatusInProgress, TaskStatusDone, TaskStatusArchived} {
		stVal := next
		pos := 3
		updated, err := svc.UpdateTask(ctx, 1, 10, t1.ID, UpdateTaskInput{
			Status:   &stVal,
			Position: &pos,
		})
		if err != nil {
			t.Fatalf("UpdateTask(%s): %v", next, err)
		}
		if updated.Status != next || updated.Position != 3 {
			t.Fatalf("unexpected updated task: %+v", updated)
		}
	}

	// Create task from email
	t2, err := svc.CreateTaskFromEmail(ctx, CreateTaskFromEmailInput{
		TenantID:         1,
		CreatorMailboxID: 10,
		ScopeType:        ScopeTeam,
		SourceFolder:     "INBOX",
		SourceMessageUID: 4242,
		SourceSubject:    "Urgent invoice review",
		Priority:         TaskPriorityUrgent,
	})
	if err != nil {
		t.Fatalf("CreateTaskFromEmail: %v", err)
	}
	if t2.SourceFolder == nil || *t2.SourceFolder != "INBOX" ||
		t2.SourceMessageUID == nil || *t2.SourceMessageUID != 4242 ||
		t2.SourceSubject == nil || *t2.SourceSubject != "Urgent invoice review" {
		t.Fatalf("email source fields not persisted: %+v", t2)
	}

	// Filter by status & scope_type
	listed, err := svc.ListTasks(ctx, 1, 10, TaskFilter{Status: TaskStatusTodo, ScopeType: ScopeTeam})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != t2.ID {
		t.Fatalf("expected only t2, got %+v", listed)
	}

	// Delete task
	if err := svc.DeleteTask(ctx, 1, 10, t1.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if err := svc.DeleteTask(ctx, 1, 10, t1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestNoteRevisionsAndRestore(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	st.addActiveMailbox(1, 10)
	svc := NewService(st)

	space, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "Personal Notes",
		Visibility:     ScopePersonal,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace: %v", err)
	}

	note, err := svc.CreateNote(ctx, CreateNoteInput{
		TenantID:        1,
		SpaceID:         space.ID,
		AuthorMailboxID: 10,
		Title:           "V1 Title",
		ContentMD:       "Initial content",
		LinkedTaskIDs:   []int64{1},
		LinkedMessageRefs: []MessageRef{
			{Folder: "INBOX", MessageUID: 99, Subject: "Spec"},
		},
	})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if note.Version != 1 {
		t.Fatalf("expected version 1, got %d", note.Version)
	}

	// Updating only linked tasks should NOT bump version or record revision
	note, err = svc.UpdateNote(ctx, 1, 10, note.ID, UpdateNoteInput{
		LinkedTaskIDs:    []int64{1, 2},
		SetLinkedTaskIDs: true,
	})
	if err != nil {
		t.Fatalf("UpdateNote links: %v", err)
	}
	if note.Version != 1 {
		t.Fatalf("expected version to stay 1, got %d", note.Version)
	}

	// Updating content increments version and records revision 2
	v2Content := "Updated v2 content"
	note, err = svc.UpdateNote(ctx, 1, 10, note.ID, UpdateNoteInput{
		ContentMD: &v2Content,
	})
	if err != nil {
		t.Fatalf("UpdateNote content: %v", err)
	}
	if note.Version != 2 {
		t.Fatalf("expected version 2, got %d", note.Version)
	}

	revs, err := svc.ListRevisions(ctx, 1, 10, note.ID)
	if err != nil {
		t.Fatalf("ListRevisions: %v", err)
	}
	if len(revs) != 2 {
		t.Fatalf("expected 2 revisions, got %d", len(revs))
	}

	// Find revision 1 and restore it -> creates version 3
	var rev1ID int64
	for _, r := range revs {
		if r.Version == 1 {
			rev1ID = r.ID
		}
	}
	restored, err := svc.RestoreRevision(ctx, 1, 10, note.ID, rev1ID)
	if err != nil {
		t.Fatalf("RestoreRevision: %v", err)
	}
	if restored.Version != 3 || restored.ContentMD != "Initial content" || restored.Title != "V1 Title" {
		t.Fatalf("unexpected restored note: %+v", restored)
	}
}

func TestNoteCommentsAndAttachments(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	st.addActiveMailbox(1, 10)
	st.addActiveMailbox(1, 20)
	svc := NewService(st)

	space, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "Team Wiki",
		Visibility:     ScopeTeam,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace: %v", err)
	}
	note, err := svc.CreateNote(ctx, CreateNoteInput{
		TenantID:        1,
		SpaceID:         space.ID,
		AuthorMailboxID: 10,
		Title:           "Architecture",
		ContentMD:       "Details",
	})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}

	// Comments CRUD
	c1, err := svc.AddComment(ctx, 1, 20, note.ID, "Looks good!")
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	comments, err := svc.ListComments(ctx, 1, 10, note.ID)
	if err != nil || len(comments) != 1 || comments[0].ID != c1.ID {
		t.Fatalf("ListComments unexpected: %+v, err=%v", comments, err)
	}
	// Third user (not comment author, not note author, not space owner) cannot delete comment
	st.addActiveMailbox(1, 30)
	if err := svc.DeleteComment(ctx, 1, 30, note.ID, c1.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for third user deleting comment, got %v", err)
	}
	if err := svc.DeleteComment(ctx, 1, 20, note.ID, c1.ID); err != nil {
		t.Fatalf("DeleteComment by author: %v", err)
	}

	// Valid PNG attachment
	pngHeader := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	att, err := svc.UploadAttachment(ctx, 1, 20, note.ID, "diagram.png", "image/png", pngHeader)
	if err != nil {
		t.Fatalf("UploadAttachment PNG: %v", err)
	}
	gotAtt, err := svc.GetAttachment(ctx, 1, 10, att.ID)
	if err != nil || !bytes.Equal(gotAtt.Data, pngHeader) {
		t.Fatalf("GetAttachment failed: %v", err)
	}

	// Reject SVG (declared or spoofed)
	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := svc.UploadAttachment(ctx, 1, 20, note.ID, "bad.svg", "image/svg+xml", svgPayload); !errors.Is(err, ErrUnsupportedAttachment) {
		t.Fatalf("expected ErrUnsupportedAttachment for SVG, got %v", err)
	}
	if _, err := svc.UploadAttachment(ctx, 1, 20, note.ID, "spoof.png", "image/png", svgPayload); !errors.Is(err, ErrUnsupportedAttachment) {
		t.Fatalf("expected ErrUnsupportedAttachment for spoofed SVG, got %v", err)
	}

	// Reject oversized file (> 5 MiB)
	oversized := make([]byte, MaxAttachmentBytes+1)
	copy(oversized, pngHeader)
	if _, err := svc.UploadAttachment(ctx, 1, 20, note.ID, "huge.png", "image/png", oversized); !errors.Is(err, ErrAttachmentTooLarge) {
		t.Fatalf("expected ErrAttachmentTooLarge, got %v", err)
	}
}

func TestAuthorizationIsolation(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	st.addActiveMailbox(1, 10)
	st.addActiveMailbox(1, 20)
	st.addActiveMailbox(1, 30)
	st.addDeptMember(1, 100, 10)
	st.addDeptMember(1, 100, 20)
	st.addGroupMember(1, 200, 10)
	svc := NewService(st)

	// Personal task isolated to creator (10)
	pTask, err := svc.CreateTask(ctx, CreateTaskInput{
		TenantID:         1,
		CreatorMailboxID: 10,
		Title:            "Secret personal task",
		ScopeType:        ScopePersonal,
	})
	if err != nil {
		t.Fatalf("CreateTask personal: %v", err)
	}
	newTitle := "Hacked"
	if _, err := svc.UpdateTask(ctx, 1, 20, pTask.ID, UpdateTaskInput{Title: &newTitle}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for user 20 updating user 10 personal task, got %v", err)
	}
	if err := svc.DeleteTask(ctx, 1, 20, pTask.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for user 20 deleting user 10 personal task, got %v", err)
	}

	// Department task accessible to 10 and 20, forbidden to 30
	deptID := int64(100)
	dTask, err := svc.CreateTask(ctx, CreateTaskInput{
		TenantID:         1,
		CreatorMailboxID: 10,
		Title:            "Dept task",
		ScopeType:        ScopeDepartment,
		ScopeID:          &deptID,
	})
	if err != nil {
		t.Fatalf("CreateTask dept: %v", err)
	}
	if _, err := svc.UpdateTask(ctx, 1, 20, dTask.ID, UpdateTaskInput{Title: &newTitle}); err != nil {
		t.Fatalf("expected dept member 20 to update dept task, got %v", err)
	}
	if _, err := svc.UpdateTask(ctx, 1, 30, dTask.ID, UpdateTaskInput{Title: &newTitle}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected non-member 30 to be forbidden, got %v", err)
	}

	// Group note space accessible to 10, forbidden to 20
	groupID := int64(200)
	gSpace, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "Group Space",
		Visibility:     ScopeGroup,
		ScopeID:        &groupID,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace group: %v", err)
	}
	gNote, err := svc.CreateNote(ctx, CreateNoteInput{
		TenantID:        1,
		SpaceID:         gSpace.ID,
		AuthorMailboxID: 10,
		Title:           "Group Secret",
	})
	if err != nil {
		t.Fatalf("CreateNote group: %v", err)
	}
	if _, err := svc.GetNote(ctx, 1, 20, gNote.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-group member 20, got %v", err)
	}

	// Personal note space hidden from 20 in ListNoteSpaces
	_, err = svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "My Private Space",
		Visibility:     ScopePersonal,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace personal: %v", err)
	}
	spacesFor20, err := svc.ListNoteSpaces(ctx, 1, 20)
	if err != nil {
		t.Fatalf("ListNoteSpaces: %v", err)
	}
	if len(spacesFor20) != 0 {
		t.Fatalf("expected 0 spaces visible to user 20, got %+v", spacesFor20)
	}

	// ListTasks for 20 should only include dept task, not personal task
	tasksFor20, err := svc.ListTasks(ctx, 1, 20, TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasksFor20) != 1 || tasksFor20[0].ID != dTask.ID {
		t.Fatalf("expected only dept task for user 20, got %+v", tasksFor20)
	}
}

func TestUpdateAndDeleteNoteSpace(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	store.addActiveMailbox(1, 10)
	store.addActiveMailbox(1, 20)
	svc := NewService(store)

	space, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "Initial Space",
		Visibility:     ScopePersonal,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace: %v", err)
	}

	// Non-owner cannot rename or delete personal space
	newName := "Hijacked"
	if _, err := svc.UpdateNoteSpace(ctx, 1, 20, space.ID, false, UpdateNoteSpaceInput{Name: &newName}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on non-owner rename, got %v", err)
	}
	if err := svc.DeleteNoteSpace(ctx, 1, 20, space.ID, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on non-owner delete, got %v", err)
	}

	// Empty name rejected
	blank := "   "
	if _, err := svc.UpdateNoteSpace(ctx, 1, 10, space.ID, false, UpdateNoteSpaceInput{Name: &blank}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on blank name, got %v", err)
	}

	// Owner can rename
	renamed := "Renamed Space"
	updated, err := svc.UpdateNoteSpace(ctx, 1, 10, space.ID, false, UpdateNoteSpaceInput{Name: &renamed})
	if err != nil {
		t.Fatalf("UpdateNoteSpace: %v", err)
	}
	if updated.Name != "Renamed Space" {
		t.Fatalf("expected Renamed Space, got %q", updated.Name)
	}

	// Owner can delete
	if err := svc.DeleteNoteSpace(ctx, 1, 10, space.ID, false); err != nil {
		t.Fatalf("DeleteNoteSpace: %v", err)
	}
	if err := svc.DeleteNoteSpace(ctx, 1, 10, space.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// Team space: non-owner member cannot rename/delete, but console admin can.
	teamSpace, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID:       1,
		OwnerMailboxID: 10,
		Name:           "Team Space",
		Visibility:     ScopeTeam,
	})
	if err != nil {
		t.Fatalf("CreateNoteSpace team: %v", err)
	}
	if _, err := svc.UpdateNoteSpace(ctx, 1, 20, teamSpace.ID, false, UpdateNoteSpaceInput{Name: &newName}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on non-owner team space rename, got %v", err)
	}
	if err := svc.DeleteNoteSpace(ctx, 1, 20, teamSpace.ID, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on non-owner team space delete, got %v", err)
	}
	adminRenamed := "Admin Renamed"
	updatedByAdmin, err := svc.UpdateNoteSpace(ctx, 1, 20, teamSpace.ID, true, UpdateNoteSpaceInput{Name: &adminRenamed})
	if err != nil || updatedByAdmin.Name != adminRenamed {
		t.Fatalf("admin UpdateNoteSpace: %v %+v", err, updatedByAdmin)
	}
	if err := svc.DeleteNoteSpace(ctx, 1, 20, teamSpace.ID, true); err != nil {
		t.Fatalf("admin DeleteNoteSpace: %v", err)
	}
}

func TestUpdateNoteOptimisticLockConflict(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	st.addActiveMailbox(1, 10)
	svc := NewService(st)

	space, err := svc.CreateNoteSpace(ctx, CreateNoteSpaceInput{
		TenantID: 1, OwnerMailboxID: 10, Name: "Space", Visibility: ScopePersonal,
	})
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.CreateNote(ctx, CreateNoteInput{
		TenantID: 1, SpaceID: space.ID, AuthorMailboxID: 10, Title: "V1", ContentMD: "body",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate concurrent modification bumping version in store.
	st.mu.Lock()
	cur := st.notes[note.ID]
	cur.Version = 2
	st.notes[note.ID] = cur
	st.mu.Unlock()

	note.Title = "Stale Update"
	note.Version = 2 // caller read v1 and incremented to v2, so expectedVersion=1 != 2
	if _, err := st.UpdateNote(ctx, *note, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on stale version, got %v", err)
	}
}
