package provideradapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// fixtureHandler 把 davfixture.ProviderFixture（SpokeAdapter 形态）桥接成线上的 SourceSyncHandler，
// 使 RawFaults 产生的畸形数据以「线上响应」的形式到达适配器。
type fixtureHandler struct {
	ad synctypes.SpokeAdapter
}

func (h fixtureHandler) Describe(int64) (plugingo.SourceSyncDescribeResult, error) {
	c, err := h.ad.Describe(context.Background())
	if err != nil {
		return plugingo.SourceSyncDescribeResult{}, wireErr(err)
	}
	return plugingo.SourceSyncDescribeResult{CanWrite: c.CanWrite, Features: c.Features, MaxItemBytes: c.MaxItemBytes}, nil
}

func (h fixtureHandler) Changes(_ int64, req plugingo.SourceSyncChangesRequest) (plugingo.SourceSyncChangesResult, error) {
	d, err := h.ad.Changes(context.Background(), req.Cursor, req.Limit)
	if err != nil {
		return plugingo.SourceSyncChangesResult{}, wireErr(err)
	}
	out := plugingo.SourceSyncChangesResult{Mode: d.Mode, Removed: d.Removed, NextCursor: d.NextCursor, HasMore: d.HasMore,
		FullComplete: d.FullComplete, CursorReset: d.CursorReset}
	for _, it := range d.Items {
		out.Items = append(out.Items, plugingo.SourceSyncItem{Key: it.Key, ETag: it.ETag, Content: string(it.Content)})
	}
	return out, nil
}

func (h fixtureHandler) Fetch(_ int64, req plugingo.SourceSyncFetchRequest) (plugingo.SourceSyncFetchResult, error) {
	its, err := h.ad.Fetch(context.Background(), req.Keys)
	if err != nil {
		return plugingo.SourceSyncFetchResult{}, wireErr(err)
	}
	var out plugingo.SourceSyncFetchResult
	for _, it := range its {
		out.Items = append(out.Items, plugingo.SourceSyncItem{Key: it.Key, ETag: it.ETag, Content: string(it.Content)})
	}
	return out, nil
}

func (h fixtureHandler) Upsert(_ int64, req plugingo.SourceSyncUpsertRequest) (plugingo.SourceSyncUpsertResult, error) {
	r, err := h.ad.Upsert(context.Background(), synctypes.UpsertOp{Key: req.Key, IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch,
		Content: []byte(req.Content), RequestID: req.RequestID})
	if err != nil {
		return plugingo.SourceSyncUpsertResult{}, wireErr(err)
	}
	return plugingo.SourceSyncUpsertResult{Key: r.Key, ETag: r.ETag, Status: r.Status}, nil
}

func (h fixtureHandler) Delete(_ int64, req plugingo.SourceSyncDeleteRequest) (plugingo.SourceSyncDeleteResult, error) {
	r, err := h.ad.Delete(context.Background(), synctypes.DeleteOp{Key: req.Key, IfMatch: req.IfMatch, RequestID: req.RequestID})
	if err != nil {
		return plugingo.SourceSyncDeleteResult{}, wireErr(err)
	}
	return plugingo.SourceSyncDeleteResult{Status: r.Status}, nil
}

func wireErr(err error) error {
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) {
		return err
	}
	m := map[synctypes.ErrorCode]string{
		synctypes.ErrAuthFailed: plugingo.SourceSyncErrAuthExpired, synctypes.ErrSourceForbidden: plugingo.SourceSyncErrSourceForbidden,
		synctypes.ErrWriteForbidden: plugingo.SourceSyncErrWriteForbidden, synctypes.ErrPreconditionFailed: plugingo.SourceSyncErrPreconditionFailed,
		synctypes.ErrRateLimited: plugingo.SourceSyncErrRateLimited, synctypes.ErrTooLarge: plugingo.SourceSyncErrTooLarge,
		synctypes.ErrRejected: plugingo.SourceSyncErrRejected, synctypes.ErrUnsupported: plugingo.SourceSyncErrUnsupported,
	}
	if c, ok := m[ae.Code]; ok {
		return &plugingo.SourceSyncError{Code: c, RetryAfter: ae.RetryAfter}
	}
	return err
}

// fixtureRig 把夹具装进适配器：调用经 JSON 往返，和线上一致。
func fixtureRig(t *testing.T, raw bool, opts ...davfixture.Option) (*davfixture.ProviderFixture, synctypes.SpokeAdapter) {
	t.Helper()
	fx, spoke := davfixture.NewProviderFixture(t, opts...)
	fx.RawFaults(raw)
	h := plugingo.SourceSyncHandler(fixtureHandler{ad: fx.AdapterFor("calendar")})
	_ = spoke
	grants := &fakeGrants{binding: provideradapter.Binding{PluginID: rigPlugin, SourceID: rigSource, Kind: synctypes.KindCalendar,
		Contract: "source.calendar.sync@1", Decl: plugingo.SourceSyncDecl{ID: rigDecl, SourceID: rigSource, MaxBatch: 50}}}
	caller := callerFn(func(_ context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		raw, _ := json.Marshal(req)
		var in plugingo.ProviderRequest
		_ = json.Unmarshal(raw, &in)
		raw, _ = json.Marshal(plugingo.HandleSourceSync(in, h))
		var resp plugingo.ProviderResponse
		_ = json.Unmarshal(raw, &resp)
		return resp, nil
	})
	f := provideradapter.NewFactory(provideradapter.Deps{Caller: caller, Grants: grants, SaltFor: func(int64) []byte { return rigSalt }})
	ad, err := f.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, Kind: synctypes.KindCalendar,
		Endpoint: "provider://" + rigPlugin + "/" + rigSource})
	if err != nil {
		t.Fatal(err)
	}
	return fx, ad
}

func seedFixture(fx *davfixture.ProviderFixture, n int) {
	for i := 0; i < n; i++ {
		fx.Seed("calendar", davfixture.Item{Key: keyN(i), Raw: []byte(ics("fx"+keyN(i), "s"))})
	}
}

func keyN(i int) string { return "fx" + string(rune('a'+i)) + ".ics" }

func TestSyncFixtureHappyPath(t *testing.T) {
	fx, ad := fixtureRig(t, false)
	seedFixture(fx, 3)
	caps, err := ad.Describe(bg)
	if err != nil || !caps.CanWrite {
		t.Fatalf("%+v %v", caps, err)
	}
	d, err := ad.Changes(bg, "", 200)
	if err != nil || len(d.Items) != 3 {
		t.Fatalf("%+v %v", d, err)
	}
	if res, err := ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("new", "n")), RequestID: "fx-1"}); err != nil || res.Key == "" {
		t.Fatalf("%+v %v", res, err)
	}
}

// RawFaults：夹具把畸形数据原样交出，适配器必须整批拒收（不能部分应用）。
func TestSyncFixtureRawFaultsAreRejectedWholesale(t *testing.T) {
	cases := []struct {
		name string
		add  func(*davfixture.Faults)
		code synctypes.ErrorCode
	}{
		{"oversize item", func(f *davfixture.Faults) { f.Oversize(0, davfixture.On("changes")) }, synctypes.ErrTooLarge},
		{"bad href", func(f *davfixture.Faults) { f.BadHref(davfixture.On("changes")) }, synctypes.ErrIncomplete},
		{"duplicate href", func(f *davfixture.Faults) { f.DupHref(davfixture.On("changes")) }, synctypes.ErrIncomplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx, ad := fixtureRig(t, true)
			seedFixture(fx, 3)
			tc.add(fx.Fault())
			d, err := ad.Changes(bg, "", 200)
			wantCode(t, err, tc.code)
			if len(d.Items) != 0 {
				t.Fatalf("partial application of a malformed batch: %+v", d)
			}
		})
	}
}

// 局限（文档化）：提供方撒谎地声称「完整」而实际截断 / 丢条目，适配器无法识别，
// 由引擎的「两次观察」与批量删除熔断兜底。此测试固定这一事实，避免有人误以为适配器能挡住。
func TestSyncFixtureTruncationIsNotDetectableByTheAdapter(t *testing.T) {
	fx, ad := fixtureRig(t, true)
	seedFixture(fx, 4)
	fx.Fault().Truncate(2, davfixture.On("changes"))
	d, err := ad.Changes(bg, "", 200)
	if err != nil {
		t.Fatalf("truncation is well-formed on the wire: %v", err)
	}
	if len(d.Items) >= 4 || !d.FullComplete {
		t.Fatalf("expected a truncated list claiming completeness: items=%d complete=%v", len(d.Items), d.FullComplete)
	}
}

func TestSyncFixtureNonRawFaultsMapToCodes(t *testing.T) {
	fx, ad := fixtureRig(t, false)
	seedFixture(fx, 2)
	fx.Fault().Status(401, davfixture.On("changes"), davfixture.Times(1))
	_, err := ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrAuthFailed)
	fx.Fault().RetryAfter(3*time.Second, davfixture.On("changes"), davfixture.Times(1))
	_, err = ad.Changes(bg, "", 10)
	if ae := wantCode(t, err, synctypes.ErrRateLimited); ae.RetryAfter != 3*time.Second {
		t.Fatalf("retry after = %v", ae.RetryAfter)
	}
}
