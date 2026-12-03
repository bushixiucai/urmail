package webmail

import (
	"cmp"
	"context"
	"math"
	"slices"
	"sync"
	"time"
)

const undatedStamp int64 = math.MinInt64

type dateScope struct {
	address, folder string
	validity        uint32
}

type cachedDates struct {
	uid  map[uint32]int64
	used time.Time
}

// DateIndex retains immutable sender timestamps between authenticated IMAP requests
// to the same server. Every read first checks current matching UIDs with Dovecot.
type DateIndex struct {
	mu      sync.Mutex
	folders map[dateScope]*cachedDates
	count   int
	loading map[dateScope]chan struct{}
}

func (index *DateIndex) read(scope dateScope, uids []uint32) (map[uint32]int64, []uint32) {
	dates := make(map[uint32]int64, len(uids))
	if index == nil || scope.validity == 0 || scope.address == "" {
		return dates, uids
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	f := index.folders[scope]
	if f == nil {
		return dates, uids
	}
	f.used = time.Now()
	var missing []uint32
	for _, uid := range uids {
		if v, ok := f.uid[uid]; ok {
			dates[uid] = v
		} else {
			missing = append(missing, uid)
		}
	}
	return dates, missing
}

func (index *DateIndex) add(scope dateScope, rows []MessageSummary) {
	if index == nil || scope.validity == 0 || scope.address == "" || len(rows) == 0 {
		return
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if index.folders == nil {
		index.folders = make(map[dateScope]*cachedDates)
	}
	f := index.folders[scope]
	if f == nil {
		f = &cachedDates{uid: make(map[uint32]int64)}
		index.folders[scope] = f
	}
	f.used = time.Now()
	for _, row := range rows {
		if _, found := f.uid[row.UID]; !found {
			index.count++
			f.uid[row.UID] = senderStamp(row)
		}
	}
	for index.count > 1_000_000 || len(index.folders) > 512 {
		var oldest dateScope
		var age time.Time
		for key, cached := range index.folders {
			if age.IsZero() || cached.used.Before(age) {
				oldest, age = key, cached.used
			}
		}
		index.count -= len(index.folders[oldest].uid)
		delete(index.folders, oldest)
	}
}

// Concurrent cold readers share completed batches. A canceled loader releases
// the folder immediately; its successor resumes with the still-missing UIDs.
func (index *DateIndex) start(ctx context.Context, scope dateScope) (func(), error) {
	if index == nil || scope.validity == 0 || scope.address == "" {
		return func() {}, nil
	}
	for {
		index.mu.Lock()
		if index.loading == nil {
			index.loading = make(map[dateScope]chan struct{})
		}
		if ready := index.loading[scope]; ready != nil {
			index.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		ready := make(chan struct{})
		index.loading[scope] = ready
		index.mu.Unlock()
		return func() {
			index.mu.Lock()
			defer index.mu.Unlock()
			delete(index.loading, scope)
			close(ready)
		}, nil
	}
}

func senderStamp(m MessageSummary) int64 {
	if m.Date == nil {
		return undatedStamp
	}
	return m.Date.Unix()
}

// Match the user-visible Date header exactly. IMAP SORT DATE silently substitutes
// INTERNALDATE for missing sender dates, so it cannot implement an undated tail.
func (c *imapConn) senderDateOrder(ctx context.Context, folder string, uids []uint32, sortByDate, descending, onlyUndated bool) ([]uint32, error) {
	scope := dateScope{address: c.principal, folder: folder, validity: c.selectedUIDValidity}
	dates, missing := c.dateIndex.read(scope, uids)
	if len(missing) > 0 {
		release, err := c.dateIndex.start(ctx, scope)
		if err != nil {
			return nil, err
		}
		defer release()
		dates, missing = c.dateIndex.read(scope, uids)
	}
	for batch := range slices.Chunk(missing, 512) {
		rows, err := c.uidFetchSummaryFields(ctx, batch, "UID BODY.PEEK[HEADER.FIELDS (DATE)]")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			dates[row.UID] = senderStamp(row)
		}
		c.dateIndex.add(scope, rows)
	}
	ordered := uids[:0]
	for _, uid := range uids {
		date, ok := dates[uid]
		if ok && (!onlyUndated || date == undatedStamp) {
			ordered = append(ordered, uid)
		}
	}
	if sortByDate {
		slices.SortFunc(ordered, func(a, b uint32) int {
			av, bv := dates[a], dates[b]
			if (av == undatedStamp) != (bv == undatedStamp) {
				if av == undatedStamp {
					return 1
				}
				return -1
			}
			order := cmp.Or(cmp.Compare(av, bv), cmp.Compare(a, b))
			if descending {
				return -order
			}
			return order
		})
	}
	return ordered, nil
}
