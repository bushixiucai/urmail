package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
)

// ErrConflict indicates an optimistic-locking version mismatch on update.
var ErrConflict = errors.New("workspace: conflict")

// Service implements business logic and strict scope-based authorization
// for workspace tasks, note spaces, notes, revisions, comments, and attachments.
type Service struct {
	store Store
}

// NewService constructs a workspace Service backed by store.
func NewService(store Store) *Service {
	return &Service{store: store}
}

func isValidTaskStatus(s string) bool {
	switch s {
	case TaskStatusTodo, TaskStatusInProgress, TaskStatusDone, TaskStatusArchived:
		return true
	default:
		return false
	}
}

func isValidTaskPriority(p string) bool {
	switch p {
	case TaskPriorityLow, TaskPriorityMedium, TaskPriorityHigh, TaskPriorityUrgent:
		return true
	default:
		return false
	}
}

func normalizeScope(scopeType string, scopeID *int64) (string, *int64, error) {
	s := strings.TrimSpace(strings.ToLower(scopeType))
	if s == "" {
		s = ScopePersonal
	}
	switch s {
	case ScopePersonal, ScopeTeam:
		return s, nil, nil
	case ScopeDepartment, ScopeGroup:
		if scopeID == nil || *scopeID <= 0 {
			return "", nil, ErrInvalidInput
		}
		id := *scopeID
		return s, &id, nil
	default:
		return "", nil, ErrInvalidInput
	}
}

func (s *Service) authorizeScope(ctx context.Context, tenantID, callerMailboxID int64, scopeType string, scopeID *int64, ownerMailboxID int64) error {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return ErrForbidden
	}
	switch scopeType {
	case ScopePersonal:
		if callerMailboxID != ownerMailboxID {
			return ErrForbidden
		}
		return nil
	case ScopeDepartment:
		if scopeID == nil || *scopeID <= 0 {
			return ErrForbidden
		}
		ok, err := s.store.IsDepartmentMember(ctx, tenantID, *scopeID, callerMailboxID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrForbidden
		}
		return nil
	case ScopeGroup:
		if scopeID == nil || *scopeID <= 0 {
			return ErrForbidden
		}
		ok, err := s.store.IsGroupMember(ctx, tenantID, *scopeID, callerMailboxID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrForbidden
		}
		return nil
	case ScopeTeam:
		ok, err := s.store.IsActiveMailbox(ctx, tenantID, callerMailboxID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrForbidden
		}
		return nil
	default:
		return ErrForbidden
	}
}

// CreateTask creates a new task after validating fields and scope authorization.
func (s *Service) CreateTask(ctx context.Context, in CreateTaskInput) (*Task, error) {
	if in.TenantID <= 0 || in.CreatorMailboxID <= 0 {
		return nil, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, ErrInvalidInput
	}
	status := strings.TrimSpace(strings.ToLower(in.Status))
	if status == "" {
		status = TaskStatusTodo
	}
	if !isValidTaskStatus(status) {
		return nil, ErrInvalidInput
	}
	priority := strings.TrimSpace(strings.ToLower(in.Priority))
	if priority == "" {
		priority = TaskPriorityMedium
	}
	if !isValidTaskPriority(priority) {
		return nil, ErrInvalidInput
	}
	scopeType, scopeID, err := normalizeScope(in.ScopeType, in.ScopeID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, in.TenantID, in.CreatorMailboxID, scopeType, scopeID, in.CreatorMailboxID); err != nil {
		return nil, err
	}

	task := Task{
		TenantID:          in.TenantID,
		CreatorMailboxID:  in.CreatorMailboxID,
		AssigneeMailboxID: in.AssigneeMailboxID,
		Title:             title,
		Description:       in.Description,
		Status:            status,
		Priority:          priority,
		DueAt:             in.DueAt,
		Position:          in.Position,
		ScopeType:         scopeType,
		ScopeID:           scopeID,
	}
	return s.store.CreateTask(ctx, task)
}

// CreateTaskFromEmail creates a task linked to a source email message.
func (s *Service) CreateTaskFromEmail(ctx context.Context, in CreateTaskFromEmailInput) (*Task, error) {
	if in.TenantID <= 0 || in.CreatorMailboxID <= 0 {
		return nil, ErrForbidden
	}
	folder := strings.TrimSpace(in.SourceFolder)
	if folder == "" || in.SourceMessageUID <= 0 {
		return nil, ErrInvalidInput
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.SourceSubject)
	}
	if title == "" {
		return nil, ErrInvalidInput
	}
	priority := strings.TrimSpace(strings.ToLower(in.Priority))
	if priority == "" {
		priority = TaskPriorityMedium
	}
	if !isValidTaskPriority(priority) {
		return nil, ErrInvalidInput
	}
	scopeType, scopeID, err := normalizeScope(in.ScopeType, in.ScopeID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, in.TenantID, in.CreatorMailboxID, scopeType, scopeID, in.CreatorMailboxID); err != nil {
		return nil, err
	}

	subject := in.SourceSubject
	uid := in.SourceMessageUID
	task := Task{
		TenantID:          in.TenantID,
		CreatorMailboxID:  in.CreatorMailboxID,
		AssigneeMailboxID: in.AssigneeMailboxID,
		Title:             title,
		Description:       in.Description,
		Status:            TaskStatusTodo,
		Priority:          priority,
		DueAt:             in.DueAt,
		ScopeType:         scopeType,
		ScopeID:           scopeID,
		SourceFolder:      &folder,
		SourceMessageUID:  &uid,
		SourceSubject:     &subject,
	}
	return s.store.CreateTask(ctx, task)
}

// ListTasks returns tasks matching filter that the caller is authorized to read.
func (s *Service) ListTasks(ctx context.Context, tenantID, callerMailboxID int64, filter TaskFilter) ([]Task, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if filter.Status != "" {
		filter.Status = strings.TrimSpace(strings.ToLower(filter.Status))
		if !isValidTaskStatus(filter.Status) {
			return nil, ErrInvalidInput
		}
	}
	if filter.ScopeType != "" {
		filter.ScopeType = strings.TrimSpace(strings.ToLower(filter.ScopeType))
		switch filter.ScopeType {
		case ScopePersonal, ScopeDepartment, ScopeGroup, ScopeTeam:
		default:
			return nil, ErrInvalidInput
		}
	}

	all, err := s.store.ListTasks(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(all))
	for _, t := range all {
		if err := s.authorizeScope(ctx, tenantID, callerMailboxID, t.ScopeType, t.ScopeID, t.CreatorMailboxID); err == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

// GetTask returns one task if the caller is authorized to read it. A task the
// caller may not see is reported as ErrForbidden, matching UpdateTask.
func (s *Service) GetTask(ctx context.Context, tenantID, callerMailboxID, taskID int64) (*Task, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if taskID <= 0 {
		return nil, ErrInvalidInput
	}
	task, err := s.store.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, tenantID, callerMailboxID, task.ScopeType, task.ScopeID, task.CreatorMailboxID); err != nil {
		return nil, err
	}
	return task, nil
}

// UpdateTask updates an existing task if the caller is authorized.
func (s *Service) UpdateTask(ctx context.Context, tenantID, callerMailboxID, taskID int64, in UpdateTaskInput) (*Task, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if taskID <= 0 {
		return nil, ErrInvalidInput
	}
	task, err := s.store.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, tenantID, callerMailboxID, task.ScopeType, task.ScopeID, task.CreatorMailboxID); err != nil {
		return nil, err
	}

	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" {
			return nil, ErrInvalidInput
		}
		task.Title = trimmed
	}
	if in.Description != nil {
		task.Description = *in.Description
	}
	if in.Status != nil {
		st := strings.TrimSpace(strings.ToLower(*in.Status))
		if !isValidTaskStatus(st) {
			return nil, ErrInvalidInput
		}
		task.Status = st
	}
	if in.Priority != nil {
		pr := strings.TrimSpace(strings.ToLower(*in.Priority))
		if !isValidTaskPriority(pr) {
			return nil, ErrInvalidInput
		}
		task.Priority = pr
	}
	if in.ClearDueAt {
		task.DueAt = nil
	} else if in.DueAt != nil {
		task.DueAt = in.DueAt
	}
	if in.Position != nil {
		task.Position = *in.Position
	}
	if in.ClearAssignee {
		task.AssigneeMailboxID = nil
	} else if in.AssigneeMailboxID != nil {
		task.AssigneeMailboxID = in.AssigneeMailboxID
	}

	return s.store.UpdateTask(ctx, *task)
}

// DeleteTask deletes a task if the caller is authorized.
func (s *Service) DeleteTask(ctx context.Context, tenantID, callerMailboxID, taskID int64) error {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return ErrForbidden
	}
	if taskID <= 0 {
		return ErrInvalidInput
	}
	task, err := s.store.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return err
	}
	if err := s.authorizeScope(ctx, tenantID, callerMailboxID, task.ScopeType, task.ScopeID, task.CreatorMailboxID); err != nil {
		return err
	}
	return s.store.DeleteTask(ctx, tenantID, taskID)
}

// CreateNoteSpace creates a new note space after checking visibility authorization.
func (s *Service) CreateNoteSpace(ctx context.Context, in CreateNoteSpaceInput) (*NoteSpace, error) {
	if in.TenantID <= 0 || in.OwnerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrInvalidInput
	}
	vis, scopeID, err := normalizeScope(in.Visibility, in.ScopeID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, in.TenantID, in.OwnerMailboxID, vis, scopeID, in.OwnerMailboxID); err != nil {
		return nil, err
	}
	return s.store.CreateNoteSpace(ctx, NoteSpace{
		TenantID:       in.TenantID,
		Name:           name,
		Visibility:     vis,
		ScopeID:        scopeID,
		OwnerMailboxID: in.OwnerMailboxID,
	})
}

// ListNoteSpaces returns all note spaces accessible to callerMailboxID.
func (s *Service) ListNoteSpaces(ctx context.Context, tenantID, callerMailboxID int64) ([]NoteSpace, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	all, err := s.store.ListNoteSpaces(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]NoteSpace, 0, len(all))
	for _, sp := range all {
		if err := s.authorizeScope(ctx, tenantID, callerMailboxID, sp.Visibility, sp.ScopeID, sp.OwnerMailboxID); err == nil {
			out = append(out, sp)
		}
	}
	return out, nil
}

// UpdateNoteSpace renames an authorized note space.
// Only the space owner or a console admin may rename a note space.
func (s *Service) UpdateNoteSpace(ctx context.Context, tenantID, callerMailboxID, spaceID int64, isAdmin bool, in UpdateNoteSpaceInput) (*NoteSpace, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if spaceID <= 0 {
		return nil, ErrInvalidInput
	}
	space, err := s.store.GetNoteSpace(ctx, tenantID, spaceID)
	if err != nil {
		return nil, err
	}
	if !isAdmin && space.OwnerMailboxID != callerMailboxID {
		return nil, ErrForbidden
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return nil, ErrInvalidInput
		}
		space.Name = trimmed
	}
	return s.store.UpdateNoteSpace(ctx, *space)
}

// DeleteNoteSpace deletes an authorized note space (and its notes via cascade).
// Only the space owner or a console admin may delete a note space.
func (s *Service) DeleteNoteSpace(ctx context.Context, tenantID, callerMailboxID, spaceID int64, isAdmin bool) error {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return ErrForbidden
	}
	if spaceID <= 0 {
		return ErrInvalidInput
	}
	space, err := s.store.GetNoteSpace(ctx, tenantID, spaceID)
	if err != nil {
		return err
	}
	if !isAdmin && space.OwnerMailboxID != callerMailboxID {
		return ErrForbidden
	}
	return s.store.DeleteNoteSpace(ctx, tenantID, spaceID)
}

func (s *Service) loadAuthorizedNote(ctx context.Context, tenantID, callerMailboxID, noteID int64) (*Note, *NoteSpace, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, nil, ErrForbidden
	}
	if noteID <= 0 {
		return nil, nil, ErrInvalidInput
	}
	note, err := s.store.GetNote(ctx, tenantID, noteID)
	if err != nil {
		return nil, nil, err
	}
	space, err := s.store.GetNoteSpace(ctx, tenantID, note.SpaceID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.authorizeScope(ctx, tenantID, callerMailboxID, space.Visibility, space.ScopeID, space.OwnerMailboxID); err != nil {
		return nil, nil, err
	}
	return note, space, nil
}

// CreateNote creates a note inside an authorized note space and records revision 1.
func (s *Service) CreateNote(ctx context.Context, in CreateNoteInput) (*Note, error) {
	if in.TenantID <= 0 || in.AuthorMailboxID <= 0 {
		return nil, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || in.SpaceID <= 0 {
		return nil, ErrInvalidInput
	}
	space, err := s.store.GetNoteSpace(ctx, in.TenantID, in.SpaceID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, in.TenantID, in.AuthorMailboxID, space.Visibility, space.ScopeID, space.OwnerMailboxID); err != nil {
		return nil, err
	}
	taskIDs := in.LinkedTaskIDs
	if taskIDs == nil {
		taskIDs = []int64{}
	}
	msgRefs := in.LinkedMessageRefs
	if msgRefs == nil {
		msgRefs = []MessageRef{}
	}
	return s.store.CreateNote(ctx, Note{
		TenantID:          in.TenantID,
		SpaceID:           in.SpaceID,
		Title:             title,
		ContentMD:         in.ContentMD,
		AuthorMailboxID:   in.AuthorMailboxID,
		Version:           1,
		LinkedTaskIDs:     taskIDs,
		LinkedMessageRefs: msgRefs,
	})
}

// GetNote retrieves a note if the caller has access to its space.
func (s *Service) GetNote(ctx context.Context, tenantID, callerMailboxID, noteID int64) (*Note, error) {
	note, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID)
	return note, err
}

// ListNotes lists notes in spaceID if the caller has access to the space.
func (s *Service) ListNotes(ctx context.Context, tenantID, callerMailboxID, spaceID int64) ([]Note, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if spaceID <= 0 {
		return nil, ErrInvalidInput
	}
	space, err := s.store.GetNoteSpace(ctx, tenantID, spaceID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeScope(ctx, tenantID, callerMailboxID, space.Visibility, space.ScopeID, space.OwnerMailboxID); err != nil {
		return nil, err
	}
	notes, err := s.store.ListNotes(ctx, tenantID, spaceID)
	if err != nil {
		return nil, err
	}
	if notes == nil {
		notes = []Note{}
	}
	return notes, nil
}

// UpdateNote updates a note; changing title or content increments version and records a revision.
func (s *Service) UpdateNote(ctx context.Context, tenantID, callerMailboxID, noteID int64, in UpdateNoteInput) (*Note, error) {
	note, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID)
	if err != nil {
		return nil, err
	}
	contentOrTitleChanged := false
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" {
			return nil, ErrInvalidInput
		}
		if trimmed != note.Title {
			note.Title = trimmed
			contentOrTitleChanged = true
		}
	}
	if in.ContentMD != nil {
		if *in.ContentMD != note.ContentMD {
			note.ContentMD = *in.ContentMD
			contentOrTitleChanged = true
		}
	}
	if in.SetLinkedTaskIDs {
		if in.LinkedTaskIDs == nil {
			note.LinkedTaskIDs = []int64{}
		} else {
			note.LinkedTaskIDs = in.LinkedTaskIDs
		}
	}
	if in.SetMessageRefs {
		if in.LinkedMessageRefs == nil {
			note.LinkedMessageRefs = []MessageRef{}
		} else {
			note.LinkedMessageRefs = in.LinkedMessageRefs
		}
	}
	if contentOrTitleChanged {
		note.Version++
	}
	editor := callerMailboxID
	note.UpdatedByMailboxID = &editor
	return s.store.UpdateNote(ctx, *note, contentOrTitleChanged)
}

// DeleteNote deletes a note if the caller has access to its space.
func (s *Service) DeleteNote(ctx context.Context, tenantID, callerMailboxID, noteID int64) error {
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID); err != nil {
		return err
	}
	return s.store.DeleteNote(ctx, tenantID, noteID)
}

// ListRevisions returns revision history for an authorized note.
func (s *Service) ListRevisions(ctx context.Context, tenantID, callerMailboxID, noteID int64) ([]NoteRevision, error) {
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID); err != nil {
		return nil, err
	}
	revs, err := s.store.ListRevisions(ctx, tenantID, noteID)
	if err != nil {
		return nil, err
	}
	if revs == nil {
		revs = []NoteRevision{}
	}
	return revs, nil
}

// RestoreRevision creates a new note version with the title and content of revisionID.
func (s *Service) RestoreRevision(ctx context.Context, tenantID, callerMailboxID, noteID, revisionID int64) (*Note, error) {
	if revisionID <= 0 {
		return nil, ErrInvalidInput
	}
	note, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID)
	if err != nil {
		return nil, err
	}
	rev, err := s.store.GetRevision(ctx, tenantID, noteID, revisionID)
	if err != nil {
		return nil, err
	}
	note.Title = rev.Title
	note.ContentMD = rev.ContentMD
	note.Version++
	editor := callerMailboxID
	note.UpdatedByMailboxID = &editor
	return s.store.UpdateNote(ctx, *note, true)
}

// ListComments returns comments for an authorized note.
func (s *Service) ListComments(ctx context.Context, tenantID, callerMailboxID, noteID int64) ([]NoteComment, error) {
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID); err != nil {
		return nil, err
	}
	comments, err := s.store.ListComments(ctx, tenantID, noteID)
	if err != nil {
		return nil, err
	}
	if comments == nil {
		comments = []NoteComment{}
	}
	return comments, nil
}

// AddComment appends a comment to an authorized note.
func (s *Service) AddComment(ctx context.Context, tenantID, callerMailboxID, noteID int64, body string) (*NoteComment, error) {
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, ErrInvalidInput
	}
	return s.store.AddComment(ctx, NoteComment{
		NoteID:          noteID,
		AuthorMailboxID: callerMailboxID,
		Body:            trimmed,
	})
}

// DeleteComment removes a comment if the caller is the comment author, note author, or space owner.
func (s *Service) DeleteComment(ctx context.Context, tenantID, callerMailboxID, noteID, commentID int64) error {
	if commentID <= 0 {
		return ErrInvalidInput
	}
	note, space, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID)
	if err != nil {
		return err
	}
	comment, err := s.store.GetComment(ctx, tenantID, noteID, commentID)
	if err != nil {
		return err
	}
	if comment.AuthorMailboxID != callerMailboxID &&
		note.AuthorMailboxID != callerMailboxID &&
		space.OwnerMailboxID != callerMailboxID {
		return ErrForbidden
	}
	return s.store.DeleteComment(ctx, tenantID, noteID, commentID)
}

// UploadAttachment validates and stores an image attachment (PNG, JPEG, WebP, GIF; max 5 MiB).
func (s *Service) UploadAttachment(ctx context.Context, tenantID, callerMailboxID, noteID int64, filename, declaredMIME string, data []byte) (*NoteAttachment, error) {
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, noteID); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, ErrInvalidInput
	}
	if len(data) > MaxAttachmentBytes {
		return nil, ErrAttachmentTooLarge
	}

	normDeclared := strings.ToLower(strings.TrimSpace(strings.Split(declaredMIME, ";")[0]))
	if strings.Contains(normDeclared, "svg") {
		return nil, ErrUnsupportedAttachment
	}
	prefix := data
	if len(prefix) > 512 {
		prefix = prefix[:512]
	}
	if bytes.Contains(bytes.ToLower(prefix), []byte("<svg")) {
		return nil, ErrUnsupportedAttachment
	}

	detected := http.DetectContentType(data)
	if !allowedAttachmentMIMEs[detected] {
		return nil, ErrUnsupportedAttachment
	}
	if normDeclared != "" && normDeclared != "application/octet-stream" && !allowedAttachmentMIMEs[normDeclared] {
		return nil, ErrUnsupportedAttachment
	}

	cleanName := filepath.Base(strings.TrimSpace(filename))
	if cleanName == "" || cleanName == "." || cleanName == "/" {
		cleanName = "attachment"
	}
	sum := sha256.Sum256(data)
	uploader := callerMailboxID

	return s.store.CreateAttachment(ctx, NoteAttachment{
		NoteID:              noteID,
		Filename:            cleanName,
		MimeType:            detected,
		SizeBytes:           len(data),
		SHA256:              hex.EncodeToString(sum[:]),
		Data:                data,
		UploadedByMailboxID: &uploader,
	})
}

// GetAttachment retrieves an attachment after verifying caller access to its parent note.
func (s *Service) GetAttachment(ctx context.Context, tenantID, callerMailboxID, attachmentID int64) (*NoteAttachment, error) {
	if tenantID <= 0 || callerMailboxID <= 0 {
		return nil, ErrForbidden
	}
	if attachmentID <= 0 {
		return nil, ErrInvalidInput
	}
	att, err := s.store.GetAttachment(ctx, tenantID, attachmentID)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.loadAuthorizedNote(ctx, tenantID, callerMailboxID, att.NoteID); err != nil {
		return nil, err
	}
	return att, nil
}
