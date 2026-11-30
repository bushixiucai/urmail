package eas

// Slice-runtime FolderSync (contract §1): full-hierarchy resync every round
// (the PG mailbox_changes incremental face is not ported); the exposed
// hierarchy on the slice is the EmailFolders half only — collab folders
// belong to the contacts/calendar 503 face. Sync keys derive from the
// stored snapshot's max change_seq + 1 (monotonic per device).

import (
	"strconv"

	"context"
)

// handleFolderSyncSlice implements FolderSync on the slice runtime.
func (s *Server) handleFolderSyncSlice(ctx context.Context, sess Session, deviceID string, req *Node) (*Node, error) {
	if req.Page != pageFolderHierarchy || req.Token != tokFolderSync {
		return Element(pageFolderHierarchy, tokFolderSync, Text(pageFolderHierarchy, tokFStatus, folderSyncProtocolError)), nil
	}
	syncKey := req.ChildText(tokFSyncKey)
	if s.EmailFolders == nil {
		// No folder source wired: empty hierarchy, still protocol-legal.
		return Element(pageFolderHierarchy, tokFolderSync, Text(pageFolderHierarchy, tokFStatus, folderSyncSuccess)), nil
	}
	tokenHash, _ := ctx.Value(tokenHashKey{}).(string)
	current, err := s.EmailFolders(ctx, sess, tokenHash)
	if err != nil {
		return nil, err
	}
	st := s.st()
	stored, err := st.LoadFolderSnapshot(ctx, sess, deviceID)
	if err != nil {
		return nil, err
	}
	seq, err := st.NextFolderChangeSeq(ctx, sess, deviceID)
	if err != nil {
		return nil, err
	}
	resp := Element(pageFolderHierarchy, tokFolderSync)
	if syncKey == "" || syncKey == "0" {
		if err = st.ReplaceFolderSnapshot(ctx, sess, deviceID, current, seq); err != nil {
			return nil, err
		}
		resp.Add(Text(pageFolderHierarchy, tokFStatus, folderSyncSuccess))
		resp.Add(Text(pageFolderHierarchy, tokFSyncKey, strconv.FormatInt(seq, 10)))
		changes := Element(pageFolderHierarchy, tokChanges)
		for _, f := range current {
			changes.Add(addFolder(f))
		}
		changes.Children = append([]*Node{Text(pageFolderHierarchy, tokFCount, strconv.Itoa(len(changes.Children)))}, changes.Children...)
		resp.Add(changes)
		return resp, nil
	}
	if len(stored) == 0 {
		// non-zero key without a snapshot: ask the client to resync
		resp.Add(Text(pageFolderHierarchy, tokFStatus, folderSyncInvalidKey))
		return resp, nil
	}
	resp.Add(Text(pageFolderHierarchy, tokFStatus, folderSyncSuccess))
	resp.Add(Text(pageFolderHierarchy, tokFSyncKey, strconv.FormatInt(seq, 10)))
	changes := Element(pageFolderHierarchy, tokChanges)
	currentByID := make(map[string]Folder, len(current))
	for _, f := range current {
		currentByID[f.ID] = f
	}
	storedByID := make(map[string]Folder, len(stored))
	for _, f := range stored {
		storedByID[f.ID] = f
	}
	for _, f := range current {
		prev, known := storedByID[f.ID]
		if known && prev == f {
			continue
		}
		if known {
			upd := Element(pageFolderHierarchy, tokFUpdate)
			upd.Add(Text(pageFolderHierarchy, tokFolderID, f.ID))
			upd.Add(Text(pageFolderHierarchy, tokParentID, folderParentID(f.ParentID)))
			upd.Add(Text(pageFolderHierarchy, tokDisplayName, f.DisplayName))
			upd.Add(Text(pageFolderHierarchy, tokType, strconv.Itoa(f.Type)))
			changes.Add(upd)
			continue
		}
		changes.Add(addFolder(f))
	}
	for id := range storedByID {
		if _, ok := currentByID[id]; ok {
			continue
		}
		del := Element(pageFolderHierarchy, tokFDelete)
		del.Add(Text(pageFolderHierarchy, tokFolderID, id))
		changes.Add(del)
	}
	if err = st.ReplaceFolderSnapshot(ctx, sess, deviceID, current, seq); err != nil {
		return nil, err
	}
	if len(changes.Children) > 0 {
		changes.Children = append([]*Node{Text(pageFolderHierarchy, tokFCount, strconv.Itoa(len(changes.Children)))}, changes.Children...)
		resp.Add(changes)
	}
	return resp, nil
}
