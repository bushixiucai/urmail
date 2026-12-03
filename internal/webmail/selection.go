package webmail

import (
	"context"
	"strconv"
	"strings"
)

// SelectionReader enumerates a complete result set before any write. No
// message bodies, previews, sort windows or thread representatives are needed.
type SelectionReader interface {
	MatchingUIDs(ctx context.Context, folder, query string, includeDeleted bool) (uint32, []uint32, error)
	ExistingUIDs(ctx context.Context, folder string, uids []uint32) ([]uint32, error)
}

func (c *imapConn) MatchingUIDs(ctx context.Context, folder, query string, includeDeleted bool) (uint32, []uint32, error) {
	criteria, attachments, filename, onlyUndated, err := buildSearchPlanWithMeta(query)
	if err != nil {
		return 0, nil, err
	}
	if err = c.selectFolder(ctx, folder); err != nil {
		return 0, nil, err
	}
	if !includeDeleted {
		criteria = visibleSearchCriteria(criteria)
	}
	uids, err := c.uidSearch(ctx, criteria)
	if err == nil && attachments {
		uids, err = c.filterAttachmentUIDsWithFilter(ctx, uids, filename)
	}
	if err == nil && onlyUndated {
		uids, err = c.senderDateOrder(ctx, folder, uids, false, false, true)
	}
	return c.selectedUIDValidity, uids, err
}

func (c *imapConn) ExistingUIDs(ctx context.Context, folder string, uids []uint32) ([]uint32, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	if err := c.selectFolder(ctx, folder); err != nil {
		return nil, err
	}
	return c.uidSearch(ctx, "UID "+formatUIDSet(uids))
}

// visibleSearchCriteria keeps lists and bulk targets on the same visible copies.
func visibleSearchCriteria(criteria string) string {
	if criteria == "ALL" {
		return "UNDELETED"
	}
	return "UNDELETED " + criteria
}

// FolderSelectionBatch packs common contiguous folders into one IMAP command.
// Sparse sets stay under the IMAP command-line budget even at 10-digit UIDs.
func FolderSelectionBatch(uids []uint32) []uint32 {
	const maxRuns = 160 // at most 22 bytes per "first:last," run
	n, runs := 0, 0
	for n < min(len(uids), 8192) {
		if n == 0 || uids[n]-1 != uids[n-1] {
			if runs == maxRuns {
				break
			}
			runs++
		}
		n++
	}
	return uids[:n]
}

func compactUIDSet(uids []uint32) string {
	var set strings.Builder
	for start := 0; start < len(uids); {
		end := start + 1
		for end < len(uids) && uids[end]-1 == uids[end-1] {
			end++
		}
		if start > 0 {
			set.WriteByte(',')
		}
		set.WriteString(strconv.FormatUint(uint64(uids[start]), 10))
		if end > start+1 {
			set.WriteByte(':')
			set.WriteString(strconv.FormatUint(uint64(uids[end-1]), 10))
		}
		start = end
	}
	return set.String()
}
