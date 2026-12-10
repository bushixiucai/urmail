package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// WorkspaceAppsHandler serves W4 workspace tasks, note spaces, notes,
// revisions, comments, and image attachments for authenticated mailboxes.
type WorkspaceAppsHandler struct {
	PlatformPool   *db.Pool
	Service        *workspace.Service
	EventPublisher WorkspaceEventPublisher
	AppAccess      interface {
		IsEnabled(context.Context, string, string, int64, int64) (bool, error)
	}
}

func (h *WorkspaceAppsHandler) service() *workspace.Service {
	if h == nil {
		return nil
	}
	if h.Service != nil {
		return h.Service
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return workspace.NewService(workspace.NewPGStore(h.PlatformPool.Pool))
	}
	return nil
}

// RegisterMailboxRoutes mounts /workspace/tasks* and /workspace/notes* onto r.
func (h *WorkspaceAppsHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}

	// Check the same audience for every mutation, read and attachment route.
	tasks := r.Group("", h.requireBuiltinApp("tasks"))
	notes := r.Group("", h.requireBuiltinApp("notes"))
	tasks.GET("/workspace/tasks", h.ListTasks)
	tasks.POST("/workspace/tasks", h.CreateTask)
	tasks.PATCH("/workspace/tasks/:id", h.UpdateTask)
	tasks.DELETE("/workspace/tasks/:id", h.DeleteTask)
	tasks.POST("/workspace/tasks/from-email", h.CreateTaskFromEmail)

	// Note Spaces
	notes.GET("/workspace/note-spaces", h.ListNoteSpaces)
	notes.POST("/workspace/note-spaces", h.CreateNoteSpace)
	notes.PATCH("/workspace/note-spaces/:id", h.UpdateNoteSpace)
	notes.DELETE("/workspace/note-spaces/:id", h.DeleteNoteSpace)

	// Notes
	notes.GET("/workspace/notes", h.ListNotes)
	notes.POST("/workspace/notes", h.CreateNote)
	notes.GET("/workspace/notes/:id", h.GetNote)
	notes.PATCH("/workspace/notes/:id", h.UpdateNote)
	notes.DELETE("/workspace/notes/:id", h.DeleteNote)

	// Revisions, Comments & Attachments
	notes.GET("/workspace/notes/:id/revisions", h.ListRevisions)
	notes.POST("/workspace/notes/:id/revisions/:revId/restore", h.RestoreRevision)
	notes.GET("/workspace/notes/:id/comments", h.ListComments)
	notes.POST("/workspace/notes/:id/comments", h.AddComment)
	notes.DELETE("/workspace/notes/:id/comments/:commentId", h.DeleteComment)
	notes.POST("/workspace/notes/:id/attachments", h.UploadAttachment)
	notes.GET("/workspace/notes/attachments/:attId", h.GetAttachment)
}

func (h *WorkspaceAppsHandler) requireBuiltinApp(id string) gin.HandlerFunc {
	return func(c *gin.Context) {
		sess, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			c.Abort()
			return
		}
		access := h.AppAccess
		if access == nil && h.PlatformPool != nil {
			access = plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
		}
		if access == nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			c.Abort()
			return
		}
		allowed, err := access.IsEnabled(c.Request.Context(), plugin.AppBuiltin, id, sess.TenantID, sess.MailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			c.Abort()
			return
		}
		if !allowed {
			authError(c, http.StatusForbidden, "APP_DISABLED")
			c.Abort()
			return
		}
		c.Next()
	}
}

func requireWorkspaceMailboxSession(c *gin.Context) (webmail.Session, bool) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return webmail.Session{}, false
	}
	return sess, true
}

func writeWorkspaceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, workspace.ErrInvalidInput):
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
	case errors.Is(err, workspace.ErrForbidden):
		authError(c, http.StatusForbidden, "FORBIDDEN")
	case errors.Is(err, workspace.ErrNotFound):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, workspace.ErrConflict):
		authError(c, http.StatusConflict, "CONFLICT")
	case errors.Is(err, workspace.ErrAttachmentTooLarge):
		authError(c, http.StatusRequestEntityTooLarge, "ATTACHMENT_TOO_LARGE")
	case errors.Is(err, workspace.ErrUnsupportedAttachment):
		authError(c, http.StatusBadRequest, "UNSUPPORTED_ATTACHMENT")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}

func parseWorkspaceID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

type createTaskRequest struct {
	Title             string     `json:"title"`
	Description       string     `json:"description"`
	Status            string     `json:"status"`
	Priority          string     `json:"priority"`
	DueAt             *time.Time `json:"due_at"`
	Position          int        `json:"position"`
	ScopeType         string     `json:"scope_type"`
	ScopeID           *int64     `json:"scope_id"`
	AssigneeMailboxID *int64     `json:"assignee_mailbox_id"`
}

type createTaskFromEmailRequest struct {
	Title             string     `json:"title"`
	Description       string     `json:"description"`
	Priority          string     `json:"priority"`
	DueAt             *time.Time `json:"due_at"`
	ScopeType         string     `json:"scope_type"`
	ScopeID           *int64     `json:"scope_id"`
	AssigneeMailboxID *int64     `json:"assignee_mailbox_id"`
	SourceFolder      string     `json:"source_folder"`
	SourceMessageUID  int64      `json:"source_message_uid"`
	SourceSubject     string     `json:"source_subject"`
}

type updateTaskRequest struct {
	Title             *string    `json:"title"`
	Description       *string    `json:"description"`
	Status            *string    `json:"status"`
	Priority          *string    `json:"priority"`
	DueAt             *time.Time `json:"due_at"`
	ClearDueAt        bool       `json:"clear_due_at"`
	Position          *int       `json:"position"`
	AssigneeMailboxID *int64     `json:"assignee_mailbox_id"`
	ClearAssignee     bool       `json:"clear_assignee"`
}

// ListTasks handles GET /workspace/tasks.
func (h *WorkspaceAppsHandler) ListTasks(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}

	var filter workspace.TaskFilter
	filter.Status = strings.TrimSpace(c.Query("status"))
	filter.ScopeType = strings.TrimSpace(c.Query("scope_type"))
	if raw := strings.TrimSpace(c.Query("assignee_mailbox_id")); raw != "" {
		id, valid := parseWorkspaceID(raw)
		if !valid {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		filter.AssigneeMailboxID = &id
	}
	if raw := strings.TrimSpace(c.Query("scope_id")); raw != "" {
		id, valid := parseWorkspaceID(raw)
		if !valid {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		filter.ScopeID = &id
	}

	tasks, err := svc.ListTasks(c.Request.Context(), sess.TenantID, sess.MailboxID, filter)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tasks": tasks})
}

// CreateTask handles POST /workspace/tasks.
func (h *WorkspaceAppsHandler) CreateTask(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	var req createTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	task, err := svc.CreateTask(c.Request.Context(), workspace.CreateTaskInput{
		TenantID:          sess.TenantID,
		CreatorMailboxID:  sess.MailboxID,
		AssigneeMailboxID: req.AssigneeMailboxID,
		Title:             req.Title,
		Description:       req.Description,
		Status:            req.Status,
		Priority:          req.Priority,
		DueAt:             req.DueAt,
		Position:          req.Position,
		ScopeType:         req.ScopeType,
		ScopeID:           req.ScopeID,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.PlatformPool, sess.TenantID, "task.created.v1", map[string]any{
		"tenant_id":  sess.TenantID,
		"mailbox_id": sess.MailboxID,
		"task_id":    task.ID,
		"title":      task.Title,
		"status":     task.Status,
	})
	c.JSON(http.StatusCreated, gin.H{"task": task})
}

// CreateTaskFromEmail handles POST /workspace/tasks/from-email.
func (h *WorkspaceAppsHandler) CreateTaskFromEmail(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	var req createTaskFromEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	task, err := svc.CreateTaskFromEmail(c.Request.Context(), workspace.CreateTaskFromEmailInput{
		TenantID:          sess.TenantID,
		CreatorMailboxID:  sess.MailboxID,
		AssigneeMailboxID: req.AssigneeMailboxID,
		Title:             req.Title,
		Description:       req.Description,
		Priority:          req.Priority,
		DueAt:             req.DueAt,
		ScopeType:         req.ScopeType,
		ScopeID:           req.ScopeID,
		SourceFolder:      req.SourceFolder,
		SourceMessageUID:  req.SourceMessageUID,
		SourceSubject:     req.SourceSubject,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.PlatformPool, sess.TenantID, "task.created.v1", map[string]any{
		"tenant_id":     sess.TenantID,
		"mailbox_id":    sess.MailboxID,
		"task_id":       task.ID,
		"title":         task.Title,
		"status":        task.Status,
		"source_folder": req.SourceFolder,
	})
	c.JSON(http.StatusCreated, gin.H{"task": task})
}

// UpdateTask handles PATCH /workspace/tasks/:id.
func (h *WorkspaceAppsHandler) UpdateTask(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	taskID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req updateTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	task, err := svc.UpdateTask(c.Request.Context(), sess.TenantID, sess.MailboxID, taskID, workspace.UpdateTaskInput{
		Title:             req.Title,
		Description:       req.Description,
		Status:            req.Status,
		Priority:          req.Priority,
		DueAt:             req.DueAt,
		ClearDueAt:        req.ClearDueAt,
		Position:          req.Position,
		AssigneeMailboxID: req.AssigneeMailboxID,
		ClearAssignee:     req.ClearAssignee,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	if req.Status != nil && task.Status == workspace.TaskStatusDone {
		publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.PlatformPool, sess.TenantID, "task.completed.v1", map[string]any{
			"tenant_id":  sess.TenantID,
			"mailbox_id": sess.MailboxID,
			"task_id":    task.ID,
			"title":      task.Title,
			"status":     task.Status,
		})
	}
	c.JSON(http.StatusOK, gin.H{"task": task})
}

// DeleteTask handles DELETE /workspace/tasks/:id.
func (h *WorkspaceAppsHandler) DeleteTask(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	taskID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := svc.DeleteTask(c.Request.Context(), sess.TenantID, sess.MailboxID, taskID); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type createNoteSpaceRequest struct {
	Name       string `json:"name"`
	Visibility string `json:"visibility"`
	ScopeID    *int64 `json:"scope_id"`
}

// ListNoteSpaces handles GET /workspace/note-spaces.
func (h *WorkspaceAppsHandler) ListNoteSpaces(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	spaces, err := svc.ListNoteSpaces(c.Request.Context(), sess.TenantID, sess.MailboxID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"spaces": spaces})
}

// CreateNoteSpace handles POST /workspace/note-spaces.
func (h *WorkspaceAppsHandler) CreateNoteSpace(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	var req createNoteSpaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	space, err := svc.CreateNoteSpace(c.Request.Context(), workspace.CreateNoteSpaceInput{
		TenantID:       sess.TenantID,
		OwnerMailboxID: sess.MailboxID,
		Name:           req.Name,
		Visibility:     req.Visibility,
		ScopeID:        req.ScopeID,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"space": space})
}

type updateNoteSpaceRequest struct {
	Name *string `json:"name"`
}

// UpdateNoteSpace handles PATCH /workspace/note-spaces/:id.
func (h *WorkspaceAppsHandler) UpdateNoteSpace(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	spaceID, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req updateNoteSpaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	access := middleware.GetAdminAccess(c)
	isAdmin := access != nil && access.UserID > 0
	space, err := svc.UpdateNoteSpace(c.Request.Context(), sess.TenantID, sess.MailboxID, spaceID, isAdmin, workspace.UpdateNoteSpaceInput{
		Name: req.Name,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"space": space})
}

// DeleteNoteSpace handles DELETE /workspace/note-spaces/:id.
func (h *WorkspaceAppsHandler) DeleteNoteSpace(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	spaceID, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	access := middleware.GetAdminAccess(c)
	isAdmin := access != nil && access.UserID > 0
	if err := svc.DeleteNoteSpace(c.Request.Context(), sess.TenantID, sess.MailboxID, spaceID, isAdmin); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type createNoteRequest struct {
	SpaceID           int64                  `json:"space_id"`
	Title             string                 `json:"title"`
	ContentMD         string                 `json:"content_md"`
	LinkedTaskIDs     []int64                `json:"linked_task_ids"`
	LinkedMessageRefs []workspace.MessageRef `json:"linked_message_refs"`
}

type updateNoteRequest struct {
	Title             *string                `json:"title"`
	ContentMD         *string                `json:"content_md"`
	LinkedTaskIDs     []int64                `json:"linked_task_ids"`
	LinkedMessageRefs []workspace.MessageRef `json:"linked_message_refs"`
}

type recentNoteItem struct {
	workspace.Note
	SpaceName string `json:"space_name"`
}

// ListNotes handles GET /workspace/notes?space_id=... or GET /workspace/notes?recent=<limit>.
func (h *WorkspaceAppsHandler) ListNotes(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	if recentRaw, hasRecent := c.GetQuery("recent"); hasRecent {
		limit, err := strconv.Atoi(strings.TrimSpace(recentRaw))
		if err != nil || limit <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		if limit > 20 {
			limit = 20
		}
		spaces, err := svc.ListNoteSpaces(c.Request.Context(), sess.TenantID, sess.MailboxID)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
		all := make([]recentNoteItem, 0)
		for _, sp := range spaces {
			spaceNotes, err := svc.ListNotes(c.Request.Context(), sess.TenantID, sess.MailboxID, sp.ID)
			if err != nil {
				writeWorkspaceError(c, err)
				return
			}
			for _, n := range spaceNotes {
				all = append(all, recentNoteItem{Note: n, SpaceName: sp.Name})
			}
		}
		sort.Slice(all, func(i, j int) bool {
			if !all[i].UpdatedAt.Equal(all[j].UpdatedAt) {
				return all[i].UpdatedAt.After(all[j].UpdatedAt)
			}
			return all[i].ID > all[j].ID
		})
		if len(all) > limit {
			all = all[:limit]
		}
		c.JSON(http.StatusOK, gin.H{"notes": all})
		return
	}
	spaceID, valid := parseWorkspaceID(c.Query("space_id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	notes, err := svc.ListNotes(c.Request.Context(), sess.TenantID, sess.MailboxID, spaceID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"notes": notes})
}

// CreateNote handles POST /workspace/notes.
func (h *WorkspaceAppsHandler) CreateNote(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	var req createNoteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	note, err := svc.CreateNote(c.Request.Context(), workspace.CreateNoteInput{
		TenantID:          sess.TenantID,
		SpaceID:           req.SpaceID,
		AuthorMailboxID:   sess.MailboxID,
		Title:             req.Title,
		ContentMD:         req.ContentMD,
		LinkedTaskIDs:     req.LinkedTaskIDs,
		LinkedMessageRefs: req.LinkedMessageRefs,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"note": note})
}

// GetNote handles GET /workspace/notes/:id.
func (h *WorkspaceAppsHandler) GetNote(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	note, err := svc.GetNote(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"note": note})
}

// UpdateNote handles PATCH /workspace/notes/:id.
func (h *WorkspaceAppsHandler) UpdateNote(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req updateNoteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	note, err := svc.UpdateNote(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID, workspace.UpdateNoteInput{
		Title:             req.Title,
		ContentMD:         req.ContentMD,
		LinkedTaskIDs:     req.LinkedTaskIDs,
		SetLinkedTaskIDs:  req.LinkedTaskIDs != nil,
		LinkedMessageRefs: req.LinkedMessageRefs,
		SetMessageRefs:    req.LinkedMessageRefs != nil,
	})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.PlatformPool, sess.TenantID, "note.updated.v1", map[string]any{
		"tenant_id":  sess.TenantID,
		"mailbox_id": sess.MailboxID,
		"note_id":    note.ID,
		"space_id":   note.SpaceID,
		"title":      note.Title,
	})
	c.JSON(http.StatusOK, gin.H{"note": note})
}

// DeleteNote handles DELETE /workspace/notes/:id.
func (h *WorkspaceAppsHandler) DeleteNote(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := svc.DeleteNote(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListRevisions handles GET /workspace/notes/:id/revisions.
func (h *WorkspaceAppsHandler) ListRevisions(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	revs, err := svc.ListRevisions(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"revisions": revs})
}

// RestoreRevision handles POST /workspace/notes/:id/revisions/:revId/restore.
func (h *WorkspaceAppsHandler) RestoreRevision(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	revID, valid := parseWorkspaceID(c.Param("revId"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	note, err := svc.RestoreRevision(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID, revID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"note": note})
}

type addCommentRequest struct {
	Body string `json:"body"`
}

// ListComments handles GET /workspace/notes/:id/comments.
func (h *WorkspaceAppsHandler) ListComments(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	comments, err := svc.ListComments(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"comments": comments})
}

// AddComment handles POST /workspace/notes/:id/comments.
func (h *WorkspaceAppsHandler) AddComment(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req addCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	comment, err := svc.AddComment(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID, req.Body)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"comment": comment})
}

// DeleteComment handles DELETE /workspace/notes/:id/comments/:commentId.
func (h *WorkspaceAppsHandler) DeleteComment(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	commentID, valid := parseWorkspaceID(c.Param("commentId"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := svc.DeleteComment(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID, commentID); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// UploadAttachment handles POST /workspace/notes/:id/attachments.
func (h *WorkspaceAppsHandler) UploadAttachment(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	noteID, valid := parseWorkspaceID(c.Param("id"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	const maxMultipartOverhead = 64 << 10
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, workspace.MaxAttachmentBytes+maxMultipartOverhead)

	fh, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			authError(c, http.StatusRequestEntityTooLarge, "ATTACHMENT_TOO_LARGE")
			return
		}
		authError(c, http.StatusBadRequest, "INVALID_ATTACHMENT_UPLOAD")
		return
	}
	f, err := fh.Open()
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_ATTACHMENT_UPLOAD")
		return
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, workspace.MaxAttachmentBytes+1))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_ATTACHMENT_UPLOAD")
		return
	}

	declaredMIME := fh.Header.Get("Content-Type")
	att, err := svc.UploadAttachment(c.Request.Context(), sess.TenantID, sess.MailboxID, noteID, fh.Filename, declaredMIME, raw)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"attachment": att})
}

// GetAttachment handles GET /workspace/notes/attachments/:attId.
func (h *WorkspaceAppsHandler) GetAttachment(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	svc := h.service()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
		return
	}
	attID, valid := parseWorkspaceID(c.Param("attId"))
	if !valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	att, err := svc.GetAttachment(c.Request.Context(), sess.TenantID, sess.MailboxID, attID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf("inline; filename=%q", att.Filename))
	c.Data(http.StatusOK, att.MimeType, att.Data)
}
