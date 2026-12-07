package workspace

import (
	"context"
	"errors"
	"time"
)

// Task statuses, priorities, visibility scopes, and attachment limits.
const (
	TaskStatusTodo       = "todo"
	TaskStatusInProgress = "in_progress"
	TaskStatusDone       = "done"
	TaskStatusArchived   = "archived"

	TaskPriorityLow    = "low"
	TaskPriorityMedium = "medium"
	TaskPriorityHigh   = "high"
	TaskPriorityUrgent = "urgent"

	ScopePersonal   = "personal"
	ScopeDepartment = "department"
	ScopeGroup      = "group"
	ScopeTeam       = "team"

	// MaxAttachmentBytes is the hard 5 MiB ceiling for note image attachments.
	MaxAttachmentBytes = 5 << 20
)

// Sentinel errors returned by the workspace service.
var (
	ErrNotFound              = errors.New("workspace: not found")
	ErrForbidden             = errors.New("workspace: forbidden")
	ErrInvalidInput          = errors.New("workspace: invalid input")
	ErrAttachmentTooLarge    = errors.New("workspace: attachment exceeds 5 MiB limit")
	ErrUnsupportedAttachment = errors.New("workspace: unsupported attachment media type")
)

var allowedAttachmentMIMEs = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

// Task represents a workspace task item.
type Task struct {
	ID                int64      `json:"id"`
	TenantID          int64      `json:"tenant_id"`
	CreatorMailboxID  int64      `json:"creator_mailbox_id"`
	AssigneeMailboxID *int64     `json:"assignee_mailbox_id,omitempty"`
	Title             string     `json:"title"`
	Description       string     `json:"description"`
	Status            string     `json:"status"`
	Priority          string     `json:"priority"`
	DueAt             *time.Time `json:"due_at,omitempty"`
	Position          int        `json:"position"`
	ScopeType         string     `json:"scope_type"`
	ScopeID           *int64     `json:"scope_id,omitempty"`
	SourceFolder      *string    `json:"source_folder,omitempty"`
	SourceMessageUID  *int64     `json:"source_message_uid,omitempty"`
	SourceSubject     *string    `json:"source_subject,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// CreateTaskInput holds fields for creating a new task.
type CreateTaskInput struct {
	TenantID          int64
	CreatorMailboxID  int64
	AssigneeMailboxID *int64
	Title             string
	Description       string
	Status            string
	Priority          string
	DueAt             *time.Time
	Position          int
	ScopeType         string
	ScopeID           *int64
}

// CreateTaskFromEmailInput holds fields for creating a task linked to an email message.
type CreateTaskFromEmailInput struct {
	TenantID          int64
	CreatorMailboxID  int64
	AssigneeMailboxID *int64
	Title             string
	Description       string
	Priority          string
	DueAt             *time.Time
	ScopeType         string
	ScopeID           *int64
	SourceFolder      string
	SourceMessageUID  int64
	SourceSubject     string
}

// TaskFilter filters listed tasks.
type TaskFilter struct {
	Status            string
	AssigneeMailboxID *int64
	ScopeType         string
	ScopeID           *int64
}

// UpdateTaskInput holds partial updates for an existing task.
type UpdateTaskInput struct {
	Title             *string
	Description       *string
	Status            *string
	Priority          *string
	DueAt             *time.Time
	ClearDueAt        bool
	Position          *int
	AssigneeMailboxID *int64
	ClearAssignee     bool
}

// NoteSpace represents a container for notes with visibility scoping.
type NoteSpace struct {
	ID             int64     `json:"id"`
	TenantID       int64     `json:"tenant_id"`
	Name           string    `json:"name"`
	Visibility     string    `json:"visibility"`
	ScopeID        *int64    `json:"scope_id,omitempty"`
	OwnerMailboxID int64     `json:"owner_mailbox_id"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// CreateNoteSpaceInput holds fields for creating a note space.
type CreateNoteSpaceInput struct {
	TenantID       int64
	OwnerMailboxID int64
	Name           string
	Visibility     string
	ScopeID        *int64
}

// UpdateNoteSpaceInput holds partial updates for an existing note space.
type UpdateNoteSpaceInput struct {
	Name *string
}

// MessageRef links a note to a mailbox message.
type MessageRef struct {
	Folder     string `json:"folder"`
	MessageUID int64  `json:"message_uid"`
	Subject    string `json:"subject,omitempty"`
}

// Note represents a markdown note inside a NoteSpace.
type Note struct {
	ID                 int64        `json:"id"`
	TenantID           int64        `json:"tenant_id"`
	SpaceID            int64        `json:"space_id"`
	Title              string       `json:"title"`
	ContentMD          string       `json:"content_md"`
	AuthorMailboxID    int64        `json:"author_mailbox_id"`
	UpdatedByMailboxID *int64       `json:"updated_by_mailbox_id,omitempty"`
	Version            int          `json:"version"`
	LinkedTaskIDs      []int64      `json:"linked_task_ids"`
	LinkedMessageRefs  []MessageRef `json:"linked_message_refs"`
	CreatedAt          time.Time    `json:"created_at"`
	UpdatedAt          time.Time    `json:"updated_at"`
}

// CreateNoteInput holds fields for creating a note.
type CreateNoteInput struct {
	TenantID          int64
	SpaceID           int64
	AuthorMailboxID   int64
	Title             string
	ContentMD         string
	LinkedTaskIDs     []int64
	LinkedMessageRefs []MessageRef
}

// UpdateNoteInput holds partial updates for an existing note.
type UpdateNoteInput struct {
	Title             *string
	ContentMD         *string
	LinkedTaskIDs     []int64
	SetLinkedTaskIDs  bool
	LinkedMessageRefs []MessageRef
	SetMessageRefs    bool
}

// NoteRevision records a historical snapshot of a note's title and content.
type NoteRevision struct {
	ID              int64     `json:"id"`
	NoteID          int64     `json:"note_id"`
	Version         int       `json:"version"`
	Title           string    `json:"title"`
	ContentMD       string    `json:"content_md"`
	EditorMailboxID *int64    `json:"editor_mailbox_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// NoteComment represents a comment on a note.
type NoteComment struct {
	ID              int64     `json:"id"`
	NoteID          int64     `json:"note_id"`
	AuthorMailboxID int64     `json:"author_mailbox_id"`
	Body            string    `json:"body"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// NoteAttachment represents a validated image attachment on a note.
type NoteAttachment struct {
	ID                  int64     `json:"id"`
	NoteID              int64     `json:"note_id"`
	Filename            string    `json:"filename"`
	MimeType            string    `json:"mime_type"`
	SizeBytes           int       `json:"size_bytes"`
	SHA256              string    `json:"sha256"`
	Data                []byte    `json:"-"`
	UploadedByMailboxID *int64    `json:"uploaded_by_mailbox_id,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}

// Store defines the persistence contract for workspace tasks and notes.
type Store interface {
	IsActiveMailbox(ctx context.Context, tenantID, mailboxID int64) (bool, error)
	IsDepartmentMember(ctx context.Context, tenantID, departmentID, mailboxID int64) (bool, error)
	IsGroupMember(ctx context.Context, tenantID, groupID, mailboxID int64) (bool, error)

	CreateTask(ctx context.Context, task Task) (*Task, error)
	GetTask(ctx context.Context, tenantID, taskID int64) (*Task, error)
	ListTasks(ctx context.Context, tenantID int64, filter TaskFilter) ([]Task, error)
	UpdateTask(ctx context.Context, task Task) (*Task, error)
	DeleteTask(ctx context.Context, tenantID, taskID int64) error

	CreateNoteSpace(ctx context.Context, space NoteSpace) (*NoteSpace, error)
	GetNoteSpace(ctx context.Context, tenantID, spaceID int64) (*NoteSpace, error)
	ListNoteSpaces(ctx context.Context, tenantID int64) ([]NoteSpace, error)
	UpdateNoteSpace(ctx context.Context, space NoteSpace) (*NoteSpace, error)
	DeleteNoteSpace(ctx context.Context, tenantID, spaceID int64) error

	CreateNote(ctx context.Context, note Note) (*Note, error)
	GetNote(ctx context.Context, tenantID, noteID int64) (*Note, error)
	ListNotes(ctx context.Context, tenantID, spaceID int64) ([]Note, error)
	UpdateNote(ctx context.Context, note Note, recordRevision bool) (*Note, error)
	DeleteNote(ctx context.Context, tenantID, noteID int64) error

	ListRevisions(ctx context.Context, tenantID, noteID int64) ([]NoteRevision, error)
	GetRevision(ctx context.Context, tenantID, noteID, revisionID int64) (*NoteRevision, error)

	ListComments(ctx context.Context, tenantID, noteID int64) ([]NoteComment, error)
	GetComment(ctx context.Context, tenantID, noteID, commentID int64) (*NoteComment, error)
	AddComment(ctx context.Context, comment NoteComment) (*NoteComment, error)
	DeleteComment(ctx context.Context, tenantID, noteID, commentID int64) error

	CreateAttachment(ctx context.Context, att NoteAttachment) (*NoteAttachment, error)
	GetAttachment(ctx context.Context, tenantID, attachmentID int64) (*NoteAttachment, error)
}
