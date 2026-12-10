package handlers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"container/list"
	"io"
	"math"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// Limits for the in-process /_ext package cache and the digest-miss limiter.
const (
	extCacheDefaultMaxEntries = 64
	extCacheDefaultMaxBytes   = 64 << 20

	// extRawEntryMaxBytes / extRawTotalMaxBytes bound the raw tar scan that backs
	// the unpacked-archive lookup.
	extRawEntryMaxBytes = 16 << 20
	extRawTotalMaxBytes = 64 << 20

	extMissPerMinute  = 60
	extMissMaxClients = 10000
)

// extPkgKey identifies one immutable, digest-addressed package.
type extPkgKey struct {
	kind    string // "plugin" or "theme"
	id      string
	version string
	digest  string // 16-hex digest tag from the URL (already validated against the store)
}

// extPackageFiles is the unpacked, servable view of one package: a flat map of
// request-relative path -> content for the asset types /_ext may serve, plus a
// memo of stylesheet gatekeeper verdicts. It holds package content only, never
// an authorization decision.
type extPackageFiles struct {
	files map[string][]byte
	size  int64

	mu  sync.Mutex
	css map[string]bool // stylesheet path -> accepted by the CSS gatekeeper
}

func newExtPackageFiles(files map[string][]byte) *extPackageFiles {
	var size int64
	for _, data := range files {
		size += int64(len(data))
	}
	return &extPackageFiles{files: files, size: size, css: make(map[string]bool)}
}

func (f *extPackageFiles) lookup(rel string) ([]byte, bool) {
	if f == nil {
		return nil, false
	}
	data, ok := f.files[rel]
	return data, ok
}

// cssAccepted runs check once per stylesheet path and memoizes the verdict.
func (f *extPackageFiles) cssAccepted(rel string, data []byte, check func([]byte) error) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ok, done := f.css[rel]; done {
		return ok
	}
	ok := check(data) == nil
	f.css[rel] = ok
	return ok
}

// buildPluginExtFiles flattens a plugin package. Lookup precedence mirrors the
// historical resolution order (dist, static, ui, then raw tar entries).
func buildPluginExtFiles(pkg []byte) *extPackageFiles {
	files := make(map[string][]byte)
	for k, v := range rawServableEntries(pkg) { // lowest precedence
		files[k] = v
	}
	if archive, err := plugin.UnpackArchive(pkg); err == nil {
		for k, v := range archive.UIFiles {
			putServable(files, "ui/"+k, v)
		}
		for k, v := range archive.UIFiles {
			putServable(files, k, v)
		}
		for k, v := range archive.StaticFiles {
			putServable(files, "static/"+k, v)
		}
		for k, v := range archive.StaticFiles {
			putServable(files, k, v)
		}
		for k, v := range archive.DistFiles {
			putServable(files, k, v)
		}
		for k, v := range archive.DistFiles {
			putServable(files, "dist/"+k, v) // highest precedence
		}
	}
	return newExtPackageFiles(files)
}

// buildThemeExtFiles flattens a theme package (dist/ and assets/ trees).
func buildThemeExtFiles(pkg []byte) *extPackageFiles {
	files := make(map[string][]byte)
	for k, v := range rawServableEntries(pkg) { // lowest precedence
		files[k] = v
	}
	if unpacked, err := theme.UnpackThemeArchive(pkg); err == nil {
		for k, v := range unpacked.AssetFiles {
			putServable(files, k, v)
		}
		for k, v := range unpacked.DistFiles {
			putServable(files, k, v)
		}
		for k, v := range unpacked.AssetFiles {
			putServable(files, "assets/"+k, v)
		}
		for k, v := range unpacked.DistFiles {
			putServable(files, "dist/"+k, v) // highest precedence
		}
	}
	return newExtPackageFiles(files)
}

// putServable stores data under key only when /_ext could ever serve that path
// (extension allow-list), so wasm/manifest blobs never occupy cache memory.
func putServable(files map[string][]byte, key string, data []byte) {
	if _, _, ok := strictExtAssetMIME(key); !ok {
		return
	}
	files[key] = data
}

// rawServableEntries reads the tar.gz entries /_ext may serve straight from the
// archive. It is the fallback when the typed unpacker rejects a package, and is
// bounded per entry and in total.
func rawServableEntries(pkg []byte) map[string][]byte {
	out := make(map[string][]byte)
	if len(pkg) == 0 {
		return out
	}
	gz, err := gzip.NewReader(bytes.NewReader(pkg))
	if err != nil {
		return out
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err != nil {
			return out // io.EOF or a corrupt archive: serve what was read
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if _, _, ok := strictExtAssetMIME(name); !ok || hdr.Size > extRawEntryMaxBytes {
			continue
		}
		if total += hdr.Size; total > extRawTotalMaxBytes {
			return out
		}
		data, err := io.ReadAll(io.LimitReader(tr, extRawEntryMaxBytes+1))
		if err != nil || int64(len(data)) > extRawEntryMaxBytes {
			continue
		}
		out[name] = data
	}
}

// extPackageCache is a size-bounded LRU of unpacked packages keyed by
// (kind, id, version, digest). Concurrent misses for one key share one load.
// The zero value is ready to use with the default limits.
type extPackageCache struct {
	maxEntries int
	maxBytes   int64

	mu      sync.Mutex
	bytes   int64
	ll      *list.List // front = most recently used; values are *extCacheItem
	items   map[extPkgKey]*list.Element
	loading map[extPkgKey]*extCacheFill
}

type extCacheItem struct {
	key   extPkgKey
	files *extPackageFiles
}

type extCacheFill struct {
	done  chan struct{}
	files *extPackageFiles
	err   error
}

func (c *extPackageCache) init() {
	if c.items == nil {
		c.ll = list.New()
		c.items = make(map[extPkgKey]*list.Element)
		c.loading = make(map[extPkgKey]*extCacheFill)
	}
	if c.maxEntries <= 0 {
		c.maxEntries = extCacheDefaultMaxEntries
	}
	if c.maxBytes <= 0 {
		c.maxBytes = extCacheDefaultMaxBytes
	}
}

// get returns the cached files for key, calling load on a miss.
func (c *extPackageCache) get(key extPkgKey, load func() (*extPackageFiles, error)) (*extPackageFiles, error) {
	c.mu.Lock()
	c.init()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		files := el.Value.(*extCacheItem).files
		c.mu.Unlock()
		return files, nil
	}
	if fill, ok := c.loading[key]; ok {
		c.mu.Unlock()
		<-fill.done
		return fill.files, fill.err
	}
	fill := &extCacheFill{done: make(chan struct{})}
	c.loading[key] = fill
	c.mu.Unlock()

	fill.files, fill.err = load()

	c.mu.Lock()
	delete(c.loading, key)
	if fill.err == nil && fill.files != nil {
		c.insertLocked(key, fill.files)
	}
	c.mu.Unlock()
	close(fill.done)
	return fill.files, fill.err
}

func (c *extPackageCache) insertLocked(key extPkgKey, files *extPackageFiles) {
	if files.size > c.maxBytes {
		return // too large to cache; served uncached
	}
	c.items[key] = c.ll.PushFront(&extCacheItem{key: key, files: files})
	c.bytes += files.size
	for c.ll.Len() > c.maxEntries || c.bytes > c.maxBytes {
		oldest := c.ll.Back()
		if oldest == nil || oldest == c.items[key] {
			break
		}
		item := oldest.Value.(*extCacheItem)
		c.ll.Remove(oldest)
		delete(c.items, item.key)
		c.bytes -= item.files.size
	}
}

// len reports the number of cached packages (tests).
func (c *extPackageCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ll == nil {
		return 0
	}
	return c.ll.Len()
}

// extMissLimiter is a per-client token bucket that only charges requests whose
// URL does not match a stored package (unknown id/version/digest). Matching
// requests are never charged. A client with an empty bucket is refused before
// any database work. The zero value uses extMissPerMinute.
type extMissLimiter struct {
	perMinute float64
	now       func() time.Time

	mu      sync.Mutex
	buckets map[string]*extMissBucket
}

type extMissBucket struct {
	tokens float64
	last   time.Time
}

func (l *extMissLimiter) rate() float64 {
	if l.perMinute > 0 {
		return l.perMinute
	}
	return extMissPerMinute
}

func (l *extMissLimiter) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// refill brings b up to date. Caller holds l.mu.
func (l *extMissLimiter) refill(b *extMissBucket, now time.Time) {
	limit := l.rate()
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = math.Min(limit, b.tokens+elapsed.Seconds()*limit/60)
	}
	b.last = now
}

// blocked reports whether the client has exhausted its budget and, if so, how
// long until one token is available. It never consumes a token.
func (l *extMissLimiter) blocked(client string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[client]
	if !ok {
		return 0, false
	}
	l.refill(b, l.clock())
	if b.tokens >= 1 {
		return 0, false
	}
	wait := time.Duration((1 - b.tokens) / l.rate() * 60 * float64(time.Second))
	return wait, true
}

// record charges one miss against the client.
func (l *extMissLimiter) record(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	if l.buckets == nil {
		l.buckets = make(map[string]*extMissBucket)
	}
	b, ok := l.buckets[client]
	if !ok {
		if len(l.buckets) >= extMissMaxClients {
			l.pruneLocked(now)
		}
		b = &extMissBucket{tokens: l.rate(), last: now}
		l.buckets[client] = b
	} else {
		l.refill(b, now)
	}
	b.tokens = math.Max(0, b.tokens-1)
}

// pruneLocked drops fully refilled buckets (clients that stopped missing); if
// every bucket is still active the table is reset to bound memory.
func (l *extMissLimiter) pruneLocked(now time.Time) {
	for k, b := range l.buckets {
		l.refill(b, now)
		if b.tokens >= l.rate() {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= extMissMaxClients {
		l.buckets = make(map[string]*extMissBucket)
	}
}
