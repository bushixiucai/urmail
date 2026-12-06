package gateway

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type funcShadowDoer func(req *http.Request) (*http.Response, error)

func (f funcShadowDoer) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestShadowComparator_MirrorsGETAndNormalizesJSON(t *testing.T) {
	var shadowCalls atomic.Int32
	comp, err := NewShadowComparator(ShadowConfig{
		TargetBaseURL: "http://shadow.internal",
		IgnoreFields:  []string{"timestamp", "request_id"},
		DiffThreshold: 0.10,
		Doer: funcShadowDoer(func(req *http.Request) (*http.Response, error) {
			shadowCalls.Add(1)
			if req.Header.Get("X-UrMail-Shadow") != "true" {
				t.Fatalf("missing X-UrMail-Shadow header")
			}
			body := `{"items":[1,2],"status":"ok","timestamp":"2026-12-06T00:00:00Z","request_id":"shadow-1"}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewBufferString(body)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewShadowComparator: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(comp.Middleware())
	r.GET("/api/open/v1/domains", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json", []byte(`{"status":"ok","items":[1,2],"request_id":"primary-1","timestamp":"2026-12-06T00:00:01Z"}`))
	})
	r.POST("/api/open/v1/domains", func(c *gin.Context) {
		c.Status(http.StatusCreated)
	})

	// GET is mirrored and matches after JSON normalization.
	getReq := httptest.NewRequest(http.MethodGet, "/api/open/v1/domains", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRec.Code)
	}

	// POST is not mirrored.
	postReq := httptest.NewRequest(http.MethodPost, "/api/open/v1/domains", nil)
	postRec := httptest.NewRecorder()
	r.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201", postRec.Code)
	}

	comp.Wait()

	if shadowCalls.Load() != 1 {
		t.Fatalf("shadowCalls = %d, want 1", shadowCalls.Load())
	}
	stats := comp.Stats()
	if stats.Total != 1 || stats.Matched != 1 || stats.Mismatched != 0 || stats.ThresholdExceeded {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestShadowComparator_DetectsDiffAndThresholdAlert(t *testing.T) {
	var alerted atomic.Bool
	comp, err := NewShadowComparator(ShadowConfig{
		TargetBaseURL:      "http://shadow.internal",
		DiffThreshold:      0.25,
		MinSamplesForAlert: 2,
		OnAlert: func(stats ShadowStats) {
			alerted.Store(true)
		},
		Doer: funcShadowDoer(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/diff-status" {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":"boom"}`)),
					Header:     make(http.Header),
				}, nil
			}
			if req.URL.Path == "/diff-body" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewBufferString(`{"count":99}`)),
					Header:     make(http.Header),
				}, nil
			}
			return nil, errors.New("dial timeout")
		}),
	})
	if err != nil {
		t.Fatalf("NewShadowComparator: %v", err)
	}

	req1 := httptest.NewRequest(http.MethodGet, "/diff-status", nil)
	diff1, err := comp.CompareSync(req1.Context(), req1, http.StatusOK, []byte(`{"ok":true}`))
	if err != nil || diff1 == nil || diff1.Reason != "status_mismatch" {
		t.Fatalf("diff1 = %+v, err = %v", diff1, err)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/diff-body", nil)
	diff2, err := comp.CompareSync(req2.Context(), req2, http.StatusOK, []byte(`{"count":1}`))
	if err != nil || diff2 == nil || diff2.Reason != "body_mismatch" {
		t.Fatalf("diff2 = %+v, err = %v", diff2, err)
	}

	stats := comp.Stats()
	if stats.Total != 2 || stats.Mismatched != 2 || stats.MismatchRate != 1.0 || !stats.ThresholdExceeded {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if !alerted.Load() {
		t.Fatalf("expected OnAlert callback to fire")
	}

	// Verify HEAD skips body comparison when status matches.
	compHead, err := NewShadowComparator(ShadowConfig{
		Timeout: time.Second,
		Doer: funcShadowDoer(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(bytes.NewBufferString("")),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewShadowComparator HEAD: %v", err)
	}
	headReq := httptest.NewRequest(http.MethodHead, "/healthz", nil)
	diffHead, err := compHead.CompareSync(headReq.Context(), headReq, http.StatusNoContent, []byte("ignored"))
	if err != nil || diffHead != nil {
		t.Fatalf("HEAD diff = %+v, err = %v, want nil", diffHead, err)
	}
}
