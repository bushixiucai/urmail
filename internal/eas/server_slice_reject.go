package eas

// Slice-runtime clean rejections and dispatch helpers (contract §0, route
// (b) synthetic package; production wiring deferred).

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// st resolves the storage seam for Server-scoped handlers: slice runtime →
// injected SQLite mirror; PG runtime → adapter over the original functions.
func (s *Server) st() SyncStorage {
	if s.Store != nil {
		return s.Store
	}
	return NewPGSyncStorage(s.Pool)
}

// sliceComposeToken mirrors composeCommandToken (sendmail.go) — declared
// locally to keep this file self-contained for the slice rejection faces.
func sliceComposeToken(cmd string) byte {
	switch cmd {
	case CmdSmartReply:
		return 0x06
	case CmdSmartForward:
		return 0x07
	default:
		return 0x05 // SendMail
	}
}

// handleCommandLevelRefused answers SendMail/SmartReply/SmartForward with a
// command-level protocol Status (the compose family carries a single
// Status element — there is no per-item container). Zero side effects: no
// storage call, no Maildir touch, no SMTP submit.
func (s *Server) handleCommandLevelRefused(c *gin.Context, cmd string) {
	token := sliceComposeToken(cmd)
	resp := Element(pageComposeMail, token, Text(pageComposeMail, tokComposeStatus, "4"))
	c.Data(http.StatusOK, ContentTypeWBXML, Encode(resp))
}

// handleItemOperationsRefused answers ItemOperations with a per-item Status
// error for every requested operation element (the container has per-item
// Status semantics — contract §0 shape split). Zero side effects.
func (s *Server) handleItemOperationsRefused(c *gin.Context, req *Node) {
	resp := Element(pageItemOperations, tokItemOperations)
	emitted := false
	if req != nil {
		for _, child := range req.Children {
			if child.Page != pageItemOperations {
				continue
			}
			resp.Add(Element(pageItemOperations, tokIOResponse,
				Element(pageItemOperations, child.Token),
				Text(pageItemOperations, tokIOStatus, "4")))
			emitted = true
		}
	}
	if !emitted {
		// Undecodable or empty container: still answer one per-item Status 4
		// so a client never mistakes the refusal for success.
		resp.Add(Element(pageItemOperations, tokIOResponse,
			Text(pageItemOperations, tokIOStatus, "4")))
	}
	c.Data(http.StatusOK, ContentTypeWBXML, Encode(resp))
}

// syncHasCollabCollections reports whether the decoded Sync request
// addresses contacts (ab:) or calendar (cal:) collections — on the slice
// runtime those answer HTTP 503 FEATURE_UNAVAILABLE (zero side effects).
func syncHasCollabCollections(req *Node) bool {
	if req == nil {
		return false
	}
	cols := req.Child(tokCollections)
	if cols == nil {
		return false
	}
	for _, col := range cols.Children {
		if col.Token != tokCollection {
			continue
		}
		id := col.ChildText(tokCollectionID)
		if strings.HasPrefix(id, "ab:") || strings.HasPrefix(id, "cal:") {
			return true
		}
	}
	return false
}

// featureUnavailable503 emits the same JSON shape the slice gate uses.
func featureUnavailable503(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
		"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
	})
}
