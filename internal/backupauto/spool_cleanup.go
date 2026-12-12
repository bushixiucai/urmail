package backupauto

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// DefaultLocalSpoolKeep is the number of verified local backup generations
// kept in the local spool after successful offsite upload.
const DefaultLocalSpoolKeep = 2

var localSpoolFileStampRe = regexp.MustCompile(`^urmail-(?:(?:config|mail|mail-index|postfix-queue|topology)-)?(\d{8}T\d{6}Z)\.(?:dump|sqlite|tar\.gz|json|manifest\.json|sha256)$`)

// PruneLocalSpool removes local backup generation files in dir beyond the
// newest keepGenerations stamps, always preserving protectStamp and any
// non-generation files or subdirectories (such as pre-deploy snapshots or
// the CAS index).
func PruneLocalSpool(dir string, keepGenerations int, protectStamp string) (int, error) {
	if dir == "" || keepGenerations <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read local backup spool: %w", err)
	}
	byStamp := map[string][]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		m := localSpoolFileStampRe.FindStringSubmatch(entry.Name())
		if len(m) != 2 {
			continue
		}
		stamp := m[1]
		byStamp[stamp] = append(byStamp[stamp], entry.Name())
	}
	if len(byStamp) <= keepGenerations {
		return 0, nil
	}
	stamps := make([]string, 0, len(byStamp))
	for stamp := range byStamp {
		stamps = append(stamps, stamp)
	}
	// Ascending lexicographical order matches chronological UTC stamp order.
	sort.Strings(stamps)
	keepSet := map[string]bool{}
	if protectStamp != "" {
		keepSet[protectStamp] = true
	}
	for i := len(stamps) - 1; i >= 0 && len(keepSet) < keepGenerations; i-- {
		keepSet[stamps[i]] = true
	}
	deleted := 0
	for _, stamp := range stamps {
		if keepSet[stamp] {
			continue
		}
		for _, name := range byStamp[stamp] {
			path := filepath.Join(dir, name)
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return deleted, fmt.Errorf("remove expired local backup file %s: %w", name, err)
			}
			deleted++
		}
	}
	return deleted, nil
}
