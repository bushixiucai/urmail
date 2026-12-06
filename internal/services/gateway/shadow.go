package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ShadowDoer executes a mirrored HTTP request against the shadow backend.
type ShadowDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// ShadowConfig configures a ShadowComparator.
type ShadowConfig struct {
	TargetBaseURL      string
	Doer               ShadowDoer
	Timeout            time.Duration
	MaxInFlight        int
	IgnoreFields       []string
	DiffThreshold      float64
	MinSamplesForAlert int64
	OnAlert            func(ShadowStats)
	OnDiff             func(ShadowDiff)
	Logger             *zap.Logger
}

// ShadowStats summarizes shadow comparison outcomes.
type ShadowStats struct {
	Total             int64   `json:"total"`
	Matched           int64   `json:"matched"`
	Mismatched        int64   `json:"mismatched"`
	Errors            int64   `json:"errors"`
	Dropped           int64   `json:"dropped"`
	MismatchRate      float64 `json:"mismatch_rate"`
	ThresholdExceeded bool    `json:"threshold_exceeded"`
}

// ShadowDiff describes a single discrepancy between primary and shadow responses.
type ShadowDiff struct {
	Method        string `json:"method"`
	Path          string `json:"path"`
	PrimaryStatus int    `json:"primary_status"`
	ShadowStatus  int    `json:"shadow_status"`
	Reason        string `json:"reason"`
}

// ShadowComparator mirrors read-only (GET/HEAD) HTTP requests asynchronously to a
// shadow backend, normalizes and compares status codes and JSON bodies, and
// tracks mismatch rates against an alert threshold.
type ShadowComparator struct {
	targetBase    *url.URL
	doer          ShadowDoer
	timeout       time.Duration
	sem           chan struct{}
	ignoreFields  map[string]struct{}
	diffThreshold float64
	minSamples    int64
	onAlert       func(ShadowStats)
	onDiff        func(ShadowDiff)
	logger        *zap.Logger

	total      atomic.Int64
	matched    atomic.Int64
	mismatched atomic.Int64
	errs       atomic.Int64
	dropped    atomic.Int64
	alerted    atomic.Bool

	wg sync.WaitGroup
}

// NewShadowComparator constructs a ShadowComparator from cfg.
func NewShadowComparator(cfg ShadowConfig) (*ShadowComparator, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	maxInFlight := cfg.MaxInFlight
	if maxInFlight <= 0 {
		maxInFlight = 64
	}
	doer := cfg.Doer
	if doer == nil {
		doer = &http.Client{Timeout: timeout}
	}

	var parsedBase *url.URL
	if raw := strings.TrimSpace(cfg.TargetBaseURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		parsedBase = u
	}

	ignore := make(map[string]struct{}, len(cfg.IgnoreFields))
	for _, f := range cfg.IgnoreFields {
		if f = strings.TrimSpace(f); f != "" {
			ignore[f] = struct{}{}
		}
	}

	minSamples := cfg.MinSamplesForAlert
	if minSamples <= 0 {
		minSamples = 1
	}

	return &ShadowComparator{
		targetBase:    parsedBase,
		doer:          doer,
		timeout:       timeout,
		sem:           make(chan struct{}, maxInFlight),
		ignoreFields:  ignore,
		diffThreshold: cfg.DiffThreshold,
		minSamples:    minSamples,
		onAlert:       cfg.OnAlert,
		onDiff:        cfg.OnDiff,
		logger:        logger,
	}, nil
}

// IsReadOnlyMethod reports whether method is eligible for shadow mirroring.
func IsReadOnlyMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

// Middleware returns a Gin middleware that mirrors GET/HEAD responses
// asynchronously without blocking the primary response path.
func (sc *ShadowComparator) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if sc == nil || !IsReadOnlyMethod(c.Request.Method) {
			c.Next()
			return
		}

		rec := &shadowResponseRecorder{
			ResponseWriter: c.Writer,
			status:         http.StatusOK,
		}
		c.Writer = rec
		c.Next()

		shadowReq := sc.cloneRequest(c.Request)
		if shadowReq == nil {
			return
		}
		primaryBody := append([]byte(nil), rec.body.Bytes()...)
		sc.CompareAsync(shadowReq, rec.status, primaryBody)
	}
}

// CompareAsync dispatches a non-blocking shadow comparison if capacity allows.
func (sc *ShadowComparator) CompareAsync(req *http.Request, primaryStatus int, primaryBody []byte) {
	if sc == nil || req == nil || !IsReadOnlyMethod(req.Method) {
		return
	}
	select {
	case sc.sem <- struct{}{}:
	default:
		sc.dropped.Add(1)
		return
	}

	sc.wg.Add(1)
	go func() {
		defer sc.wg.Done()
		defer func() { <-sc.sem }()

		ctx, cancel := context.WithTimeout(context.Background(), sc.timeout)
		defer cancel()
		_, _ = sc.CompareSync(ctx, req, primaryStatus, primaryBody)
	}()
}

// CompareSync executes req against the shadow backend and compares the response
// against primaryStatus and primaryBody.
func (sc *ShadowComparator) CompareSync(ctx context.Context, req *http.Request, primaryStatus int, primaryBody []byte) (*ShadowDiff, error) {
	shadowReq := req.WithContext(ctx)
	if sc.targetBase != nil {
		u := *shadowReq.URL
		u.Scheme = sc.targetBase.Scheme
		u.Host = sc.targetBase.Host
		shadowReq.URL = &u
		shadowReq.Host = sc.targetBase.Host
	}

	resp, err := sc.doer.Do(shadowReq)
	if err != nil {
		sc.errs.Add(1)
		sc.total.Add(1)
		diff := &ShadowDiff{
			Method:        req.Method,
			Path:          req.URL.Path,
			PrimaryStatus: primaryStatus,
			Reason:        "shadow_error",
		}
		sc.notifyDiff(*diff)
		sc.checkAlert()
		return diff, err
	}
	defer func() { _ = resp.Body.Close() }()

	shadowBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		sc.errs.Add(1)
		sc.total.Add(1)
		diff := &ShadowDiff{
			Method:        req.Method,
			Path:          req.URL.Path,
			PrimaryStatus: primaryStatus,
			ShadowStatus:  resp.StatusCode,
			Reason:        "shadow_error",
		}
		sc.notifyDiff(*diff)
		sc.checkAlert()
		return diff, err
	}

	sc.total.Add(1)
	if resp.StatusCode != primaryStatus {
		sc.mismatched.Add(1)
		diff := &ShadowDiff{
			Method:        req.Method,
			Path:          req.URL.Path,
			PrimaryStatus: primaryStatus,
			ShadowStatus:  resp.StatusCode,
			Reason:        "status_mismatch",
		}
		sc.notifyDiff(*diff)
		sc.checkAlert()
		return diff, nil
	}

	if req.Method != http.MethodHead && !sc.bodiesEqual(primaryBody, shadowBody) {
		sc.mismatched.Add(1)
		diff := &ShadowDiff{
			Method:        req.Method,
			Path:          req.URL.Path,
			PrimaryStatus: primaryStatus,
			ShadowStatus:  resp.StatusCode,
			Reason:        "body_mismatch",
		}
		sc.notifyDiff(*diff)
		sc.checkAlert()
		return diff, nil
	}

	sc.matched.Add(1)
	return nil, nil
}

// Wait blocks until all in-flight async shadow comparisons complete.
func (sc *ShadowComparator) Wait() {
	sc.wg.Wait()
}

// Stats returns a snapshot of shadow comparison metrics.
func (sc *ShadowComparator) Stats() ShadowStats {
	total := sc.total.Load()
	matched := sc.matched.Load()
	mismatched := sc.mismatched.Load()
	errs := sc.errs.Load()
	dropped := sc.dropped.Load()

	var rate float64
	if total > 0 {
		rate = float64(mismatched) / float64(total)
	}
	exceeded := sc.diffThreshold > 0 && total >= sc.minSamples && rate > sc.diffThreshold

	return ShadowStats{
		Total:             total,
		Matched:           matched,
		Mismatched:        mismatched,
		Errors:            errs,
		Dropped:           dropped,
		MismatchRate:      rate,
		ThresholdExceeded: exceeded,
	}
}

// ExceedsThreshold reports whether the mismatch rate currently exceeds the
// configured DiffThreshold.
func (sc *ShadowComparator) ExceedsThreshold() bool {
	return sc.Stats().ThresholdExceeded
}

func (sc *ShadowComparator) checkAlert() {
	stats := sc.Stats()
	if stats.ThresholdExceeded && sc.onAlert != nil && sc.alerted.CompareAndSwap(false, true) {
		sc.onAlert(stats)
	}
}

func (sc *ShadowComparator) notifyDiff(diff ShadowDiff) {
	sc.logger.Warn("shadow traffic diff detected",
		zap.String("method", diff.Method),
		zap.String("path", diff.Path),
		zap.Int("primary_status", diff.PrimaryStatus),
		zap.Int("shadow_status", diff.ShadowStatus),
		zap.String("reason", diff.Reason),
	)
	if sc.onDiff != nil {
		sc.onDiff(diff)
	}
}

func (sc *ShadowComparator) bodiesEqual(a, b []byte) bool {
	ta := bytes.TrimSpace(a)
	tb := bytes.TrimSpace(b)
	if len(ta) == 0 && len(tb) == 0 {
		return true
	}

	var va, vb any
	if errA := json.Unmarshal(ta, &va); errA == nil {
		if errB := json.Unmarshal(tb, &vb); errB == nil {
			na := normalizeJSONValue(va, sc.ignoreFields)
			nb := normalizeJSONValue(vb, sc.ignoreFields)
			return reflect.DeepEqual(na, nb)
		}
		return false
	}
	return bytes.Equal(ta, tb)
}

func normalizeJSONValue(v any, ignore map[string]struct{}) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if _, skip := ignore[k]; skip {
				continue
			}
			out[k] = normalizeJSONValue(item, ignore)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = normalizeJSONValue(item, ignore)
		}
		return out
	default:
		return val
	}
}

func (sc *ShadowComparator) cloneRequest(src *http.Request) *http.Request {
	if src == nil || src.URL == nil {
		return nil
	}
	u := *src.URL
	cloned, err := http.NewRequest(src.Method, u.String(), nil)
	if err != nil {
		return nil
	}
	cloned.Header = src.Header.Clone()
	cloned.Header.Set("X-UrMail-Shadow", "true")
	cloned.Host = src.Host
	return cloned
}

type shadowResponseRecorder struct {
	gin.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *shadowResponseRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *shadowResponseRecorder) Write(p []byte) (int, error) {
	r.body.Write(p)
	return r.ResponseWriter.Write(p)
}

func (r *shadowResponseRecorder) WriteString(s string) (int, error) {
	r.body.WriteString(s)
	return r.ResponseWriter.WriteString(s)
}
