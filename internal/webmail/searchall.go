package webmail

import (
	"context"
	"strings"
	"time"
)

// Cross-folder search bounds. Bounded fan-out keeps a single request from
// walking a huge namespace or pinning the one IMAP connection forever.
const (
	// MaxSearchFolders caps how many folders one fan-out request visits.
	MaxSearchFolders = 20
	// MaxSearchPerFolder caps fetched hits per folder.
	MaxSearchPerFolder = 50
	// MaxSearchTotal caps the merged result set.
	MaxSearchTotal = 200
	// DefaultSearchDeadline bounds the whole fan-out when the caller set none.
	DefaultSearchDeadline = 8 * time.Second
)

// FolderLister is the slice of Client the fan-out needs; fakes in tests
// implement exactly this.
type FolderLister interface {
	ListFolders(ctx context.Context) ([]Folder, error)
	ListMessages(ctx context.Context, folder string, opts ListOpts) (ListResult, error)
}

// SearchAll fans a query out across folders and merges results by date
// (descending). Scope rules:
//
//   - folders nil/empty: every TOP-LEVEL folder (no hierarchy delimiter in
//     the name, skipping \Noselect containers), capped at MaxSearchFolders;
//   - folders named: used as-is (already decoded), capped likewise.
//
// Each folder gets one ListMessages call with Query=q and Limit=perFolder;
// the whole fan-out shares ctx (handlers pass a deadline-bounded context).
// Per-folder errors are skipped (best effort) so one broken mailbox does not
// hide the rest; the merged list is trimmed to MaxSearchTotal.
func SearchAll(ctx context.Context, client FolderLister, q string, folders []string, perFolder int) ([]MessageSummary, error) {
	return SearchAllWithOptions(ctx, client, q, folders, perFolder, false)
}

// SearchAllWithOptions fans a query out across folders, optionally including
// selectable user subfolders (skipping Trash and Junk/Spam) when folders is empty.
func SearchAllWithOptions(ctx context.Context, client FolderLister, q string, folders []string, perFolder int, includeSubfolders bool) ([]MessageSummary, error) {
	rows, _, err := SearchAllSorted(ctx, client, q, folders, perFolder, includeSubfolders, "date", true)
	return rows, err
}

// SearchAllSorted uses the same requested order before and after merging each folder.
func SearchAllSorted(ctx context.Context, client FolderLister, q string, folders []string, perFolder int, includeSubfolders bool, sortBy string, desc bool) ([]MessageSummary, bool, error) {
	if perFolder <= 0 || perFolder > MaxSearchPerFolder {
		perFolder = MaxSearchPerFolder
	}
	names, truncated, err := resolveSearchFoldersWithOptions(ctx, client, folders, includeSubfolders)
	if err != nil {
		return nil, false, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultSearchDeadline)
		defer cancel()
	}
	var merged []MessageSummary
	for _, name := range names {
		if ctx.Err() != nil {
			truncated = true
			break
		}
		res, listErr := client.ListMessages(ctx, name, ListOpts{Limit: perFolder, Query: q, SortBy: sortBy, SortDesc: desc})
		if listErr != nil || ctx.Err() != nil {
			truncated = true
			continue // best-effort per folder
		}
		truncated = truncated || res.NextCursor != 0 || res.Total > len(res.Messages)
		for _, m := range res.Messages {
			m.UIDValidity = res.UIDValidity
			m.Folder = name
			m.FolderEnc = EncodeFolderName(name)
			merged = append(merged, m)
		}
	}
	SortSummaries(merged, sortBy, desc)
	if len(merged) > MaxSearchTotal {
		truncated = true
		merged = merged[:MaxSearchTotal]
	}
	return merged, truncated, nil
}

// resolveSearchFoldersWithOptions maps the requested scope to concrete mailbox names.
func resolveSearchFoldersWithOptions(ctx context.Context, client FolderLister, folders []string, includeSubfolders bool) ([]string, bool, error) {
	if len(folders) == 0 {
		list, err := client.ListFolders(ctx)
		if err != nil {
			return nil, false, err
		}
		folders = SearchableFolders(list, includeSubfolders)
	}
	if len(folders) > MaxSearchFolders {
		return folders[:MaxSearchFolders], true, nil
	}
	return folders, false, nil
}

// SearchableFolders applies the same hierarchy and special-use semantics to
// search previews and full selections, before any preview fan-out limit.
func SearchableFolders(list []Folder, includeSubfolders bool) []string {
	var out []string
	for _, f := range list {
		if hasFlagFolded(f.Flags, "\\Noselect") {
			continue
		}
		if !includeSubfolders && f.Delimiter != "" && strings.Contains(f.Name, f.Delimiter) {
			continue // only top-level
		}
		if includeSubfolders && (hasFlagFolded(f.Flags, "\\Trash") || hasFlagFolded(f.Flags, "\\Junk") || strings.EqualFold(f.Name, "Trash") || strings.EqualFold(f.Name, "Spam") || strings.EqualFold(f.Name, "Junk")) {
			continue
		}
		out = append(out, f.Name)
	}
	return out
}

func hasFlagFolded(flags []string, want string) bool {
	want = strings.ToLower(want)
	for _, f := range flags {
		if strings.ToLower(strings.TrimSpace(f)) == want {
			return true
		}
	}
	return false
}
