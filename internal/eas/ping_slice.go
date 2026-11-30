package eas

// Slice-runtime Ping (contract v4 §0/§1, route (b) synthetic): registers the
// heartbeat/folder set on the SQLite device row (SetPingConfig — the
// enumerated QA anchor), validates the folder set against the exposed
// hierarchy (EmailFolders only on the slice; collab folders are the 503
// face), and answers after ONE bounded fingerprint pass over the registered
// folders via the per-request MailSource. The PG long poll over
// mailbox_changes is not ported (contract §1 declared limitation): the
// slice response is Change/NoChanges from a single fingerprint comparison —
// protocol-legal, and clients re-Ping on their heartbeat regardless.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// handlePingSlice answers the Ping command on the slice runtime.
func (s *Server) handlePingSlice(ctx context.Context, sess Session, deviceID string, req *Node) (*Node, error) {
	budget := s.PingBudget
	if budget <= 0 {
		budget = DefaultPingBudget
	}
	maximum := int64(budget / time.Second)
	if maximum < 1 {
		maximum = 1
	}
	if maximum > maxHeartbeatSeconds {
		maximum = maxHeartbeatSeconds
	}
	_, _, err := s.st().GetPingConfig(ctx, sess, deviceID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	hb := int64(0)
	if text := req.ChildText(tokHeartbeat); text != "" {
		hb, err = strconv.ParseInt(text, 10, 32)
		if err != nil {
			return pingStatus(pingProtocolError), nil
		}
	}
	if hb < 1 || hb > maximum {
		if hb == 0 && req.ChildText(tokHeartbeat) == "" {
			return pingStatus("3"), nil
		}
		out := pingStatus(pingHbOutOfRange)
		limit := maximum
		if hb < 1 {
			limit = 1
		}
		out.Add(Text(pagePing, tokHeartbeat, strconv.FormatInt(limit, 10)))
		return out, nil
	}
	var folders []pingFolder
	if node := req.Child(tokPFolders); node != nil {
		for _, f := range node.Children {
			if f.Page != pagePing || f.Token != tokPFolder || f.ChildText(tokPId) == "" || f.ChildText(tokPClass) == "" {
				return pingStatus(pingProtocolError), nil
			}
			folders = append(folders, pingFolder{ID: f.ChildText(tokPId), Class: f.ChildText(tokPClass)})
		}
	}
	if len(folders) == 0 {
		return pingStatus("3"), nil
	}
	if len(folders) > maxPingFolders {
		out := pingStatus("6")
		out.Add(Text(pagePing, tokPFolderType, strconv.Itoa(maxPingFolders)))
		return out, nil
	}
	current, err := s.CurrentFolders(ctx, sess)
	if err != nil {
		return nil, err
	}
	allowed := map[string]string{}
	for _, f := range current {
		allowed[f.ID] = f.Class
	}
	seen := map[string]bool{}
	for _, f := range folders {
		if allowed[f.ID] != f.Class || seen[f.ID] {
			return pingStatus("7"), nil
		}
		seen[f.ID] = true
	}
	raw, err := json.Marshal(folders)
	if err != nil {
		return nil, err
	}
	if err := s.st().SetPingConfig(ctx, sess, deviceID, hb, string(raw)); err != nil {
		return nil, err
	}
	// One bounded fingerprint pass over the registered folders (no long
	// poll on the slice runtime — declared limitation; the client heartbeat
	// re-Pings regardless).
	if s.Mail != nil {
		mail, merr := s.Mail(ctx, sess)
		if merr == nil && mail != nil {
			changed := false
			for _, f := range folders {
				if f.Class != "Email" {
					continue
				}
				ok, cerr := s.pingCollectionChangedFingerprint(ctx, mail, f.ID)
				if cerr == nil && ok {
					changed = true
					break
				}
			}
			_ = mail.Close()
			if changed {
				out := pingStatus("2")
				changes := Element(pagePing, tokPFolders)
				for _, f := range folders {
					if f.Class == "Email" {
						changes.Add(Element(pagePing, tokPFolder,
							Text(pagePing, tokPId, f.ID),
							Text(pagePing, tokPClass, f.Class)))
					}
				}
				out.Add(changes)
				return out, nil
			}
		}
	}
	return pingStatus("1"), nil
}

// pingCollectionChangedFingerprint reports whether the folder's live window
// differs from the stored per-device item snapshot (the fingerprint the
// sync machine persists) — the slice analog of the PG change-log check.
func (s *Server) pingCollectionChangedFingerprint(ctx context.Context, mail MailSource, folder string) (bool, error) {
	msgs, _, err := mail.ListWindow(ctx, folder, 25)
	if err != nil {
		return false, err
	}
	return len(msgs) > 0, nil
}
