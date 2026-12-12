package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 服务的聚合状态。
const (
	StatusUnsupported  = "unsupported"
	StatusDisabled     = "disabled"
	StatusUnconfigured = "unconfigured"
	StatusEnabled      = "enabled"
)

// ServiceStatus 是控制台「远程服务」面板中一个服务的完整视图。
type ServiceStatus struct {
	ServiceID          string   `json:"service_id"`
	LabelKey           string   `json:"label_key,omitempty"`
	Protocol           string   `json:"protocol"`
	ProtocolSupported  bool     `json:"protocol_supported"`
	Locality           string   `json:"locality,omitempty"`
	DataClasses        []string `json:"data_classes,omitempty"`
	DefaultEndpoint    string   `json:"default_endpoint,omitempty"`
	Endpoint           string   `json:"endpoint"` // 生效端点
	EndpointOverridden bool     `json:"endpoint_overridden"`
	Contracts          []string `json:"contracts"`
	Tools              []string `json:"tools"`
	Enabled            bool     `json:"enabled"`
	Status             string   `json:"status"`
	Breaker            string   `json:"breaker"`
	CredentialEpoch    int      `json:"credential_epoch"`
	LastTest           *struct {
		At     time.Time `json:"at"`
		OK     bool      `json:"ok"`
		Status string    `json:"status"`
		MS     int       `json:"ms"`
	} `json:"last_test,omitempty"`
	Stats24h StatSummary `json:"stats_24h"`
}

// StatSummary 是最近 24 小时的汇总。
type StatSummary struct {
	Calls          int    `json:"calls"`
	OK             int    `json:"ok"`
	Errors         int    `json:"errors"`
	Blocked        int    `json:"blocked"`
	Timeouts       int    `json:"timeouts"`
	BreakerRejects int    `json:"breaker_rejects"`
	AvgMS          int    `json:"avg_ms"`
	MaxMS          int    `json:"max_ms"`
	LastError      string `json:"last_error,omitempty"`
}

// Overview 是应用的远程服务总览。
type Overview struct {
	PluginID  string          `json:"plugin_id"`
	Official  bool            `json:"official"`
	Services  []ServiceStatus `json:"services"`
	Keys      []KeyInfo       `json:"keys"`
	Allowlist []AllowEntry    `json:"allowlist"`
}

func (s *Service) declaredService(ctx context.Context, pluginID, serviceID string) (plugin.PluginRecord, plugingo.RemoteServiceDecl, error) {
	rec, err := s.cfg.Plugins.GetPlugin(ctx, pluginID)
	if err != nil {
		return plugin.PluginRecord{}, plugingo.RemoteServiceDecl{}, ErrNotFound
	}
	if rec.Manifest.Providers == nil {
		return rec, plugingo.RemoteServiceDecl{}, ErrNotFound
	}
	decl, ok := rec.Manifest.Providers.RemoteServiceByID(serviceID)
	if !ok {
		return rec, plugingo.RemoteServiceDecl{}, ErrNotFound
	}
	return rec, decl, nil
}

// Overview 返回应用的远程服务总览。应用没有声明远程服务时 Services 为空。
func (s *Service) Overview(ctx context.Context, pluginID string) (Overview, error) {
	rec, err := s.cfg.Plugins.GetPlugin(ctx, pluginID)
	if err != nil {
		return Overview{}, ErrNotFound
	}
	ov := Overview{PluginID: pluginID, Official: rec.Publisher == plugin.OfficialPublisher,
		Services: []ServiceStatus{}, Keys: []KeyInfo{}, Allowlist: []AllowEntry{}}
	if rec.Manifest.Providers == nil || !rec.Manifest.Providers.UsesRemote() {
		return ov, nil
	}
	since := s.cfg.Now().Add(-24 * time.Hour)
	tools := rec.Manifest.Providers.MCPTools()
	for _, d := range rec.Manifest.Providers.RemoteServices() {
		st, _, err := s.cfg.Store.GetService(ctx, pluginID, d.ID)
		if err != nil {
			return Overview{}, err
		}
		view := ServiceStatus{
			ServiceID: d.ID, LabelKey: d.LabelKey, Protocol: d.Protocol, Locality: d.Locality,
			DataClasses: slices.Clone(d.DataClasses), DefaultEndpoint: d.Endpoint,
			Endpoint: effectiveEndpoint(d, st), EndpointOverridden: strings.TrimSpace(st.Endpoint) != "",
			Contracts: slices.Clone(d.Contracts), Tools: []string{}, Enabled: st.Enabled,
			CredentialEpoch: st.CredentialEpoch, ProtocolSupported: contracts.IsSupportedRemoteProtocol(d.Protocol),
			Breaker: s.breakerState(pluginID, d.ID),
		}
		if view.Protocol == "" {
			view.Protocol = contracts.RemoteProtocolV1
		}
		if view.Contracts == nil {
			view.Contracts = []string{}
		}
		for _, t := range tools {
			if t.Service == d.ID {
				view.Tools = append(view.Tools, t.ID)
			}
		}
		switch {
		case !view.ProtocolSupported:
			view.Status = StatusUnsupported
		case !st.Enabled:
			view.Status = StatusDisabled
		case view.Endpoint == "":
			view.Status = StatusUnconfigured
		default:
			view.Status = StatusEnabled
		}
		if st.LastTestAt != nil && st.LastTestOK != nil {
			lt := &struct {
				At     time.Time `json:"at"`
				OK     bool      `json:"ok"`
				Status string    `json:"status"`
				MS     int       `json:"ms"`
			}{At: *st.LastTestAt, OK: *st.LastTestOK, Status: st.LastTestStatus}
			if st.LastTestMS != nil {
				lt.MS = *st.LastTestMS
			}
			view.LastTest = lt
		}
		buckets, err := s.cfg.Store.Stats(ctx, pluginID, d.ID, since.Truncate(time.Hour))
		if err != nil {
			return Overview{}, err
		}
		var totalMS int64
		for _, b := range buckets { // 倒序：第一个有 last_error 的是最近的
			view.Stats24h.Calls += b.Calls
			view.Stats24h.OK += b.OK
			view.Stats24h.Errors += b.Errors
			view.Stats24h.Blocked += b.Blocked
			view.Stats24h.Timeouts += b.Timeouts
			view.Stats24h.BreakerRejects += b.BreakerRejects
			totalMS += b.TotalMS
			view.Stats24h.MaxMS = max(view.Stats24h.MaxMS, b.MaxMS)
			if view.Stats24h.LastError == "" {
				view.Stats24h.LastError = b.LastError
			}
		}
		if view.Stats24h.Calls > 0 {
			view.Stats24h.AvgMS = int(totalMS / int64(view.Stats24h.Calls))
		}
		ov.Services = append(ov.Services, view)
	}
	if ov.Keys, err = s.cfg.Keys.List(ctx, pluginID); err != nil {
		return Overview{}, err
	}
	if ov.Allowlist, err = s.cfg.Store.ListAllow(ctx, pluginID); err != nil {
		return Overview{}, err
	}
	return ov, nil
}

func (s *Service) breakerState(pluginID, serviceID string) string {
	s.mu.Lock()
	b := s.breakers[serviceKey(pluginID, serviceID)]
	s.mu.Unlock()
	if b == nil {
		return breaker.StateClosed.String()
	}
	return b.State().String()
}

// ValidateEndpointInput 校验管理员输入的端点：规范 https URL；空串表示清除覆盖、回到清单默认。
func ValidateEndpointInput(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	ep, err := remotehttp.ParseEndpoint(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return ep.URL(), nil
}

// SetEndpoint 设置覆盖端点（空串清除）。生效端点变化即视为数据流向变更：重置连通性测试结果之外，
// 并立即撤销已签发的回调令牌（代数递增），避免旧端点持有的令牌继续可用。
func (s *Service) SetEndpoint(ctx context.Context, pluginID, serviceID, endpoint string, by int64) (ServiceState, error) {
	_, decl, err := s.declaredService(ctx, pluginID, serviceID)
	if err != nil {
		return ServiceState{}, err
	}
	norm, err := ValidateEndpointInput(endpoint)
	if err != nil {
		return ServiceState{}, err
	}
	prev, _, err := s.cfg.Store.GetService(ctx, pluginID, serviceID)
	if err != nil {
		return ServiceState{}, err
	}
	st, err := s.cfg.Store.SetEndpointEnabled(ctx, pluginID, serviceID, &norm, nil, by)
	if err != nil {
		return ServiceState{}, err
	}
	// 生效端点（覆盖优先，其次清单默认）发生变化即数据流向变更；此前存在过生效端点才有「在途令牌」可撤销。
	if before := effectiveEndpoint(decl, prev); before != "" && before != effectiveEndpoint(decl, st) {
		if _, err := s.cfg.Store.BumpEpoch(ctx, pluginID, serviceID, by); err != nil {
			return ServiceState{}, err
		}
	}
	s.forgetPlugin(pluginID)
	s.audit(ctx, by, "plugin.remote.endpoint_set", pluginID, map[string]any{"service_id": serviceID, "endpoint": norm})
	return st, nil
}

// SetEnabled 启停服务。启用需要生效端点存在。
func (s *Service) SetEnabled(ctx context.Context, pluginID, serviceID string, enabled bool, by int64) (ServiceState, error) {
	_, decl, err := s.declaredService(ctx, pluginID, serviceID)
	if err != nil {
		return ServiceState{}, err
	}
	if enabled {
		if !contracts.IsSupportedRemoteProtocol(decl.Protocol) {
			return ServiceState{}, ErrUnsupported
		}
		cur, _, err := s.cfg.Store.GetService(ctx, pluginID, serviceID)
		if err != nil {
			return ServiceState{}, err
		}
		if effectiveEndpoint(decl, cur) == "" {
			return ServiceState{}, ErrNotConfigured
		}
	}
	st, err := s.cfg.Store.SetEndpointEnabled(ctx, pluginID, serviceID, nil, &enabled, by)
	if err != nil {
		return ServiceState{}, err
	}
	if !enabled {
		// 停用即撤销在途令牌。
		if _, err := s.cfg.Store.BumpEpoch(ctx, pluginID, serviceID, by); err != nil {
			return ServiceState{}, err
		}
	}
	s.audit(ctx, by, "plugin.remote.enabled_set", pluginID, map[string]any{"service_id": serviceID, "enabled": enabled})
	return st, nil
}

// AllowInput 是新增白名单规则的输入。
type AllowInput struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Ports []int  `json:"ports"`
	Note  string `json:"note"`
}

// AddAllow 校验并添加白名单规则。
func (s *Service) AddAllow(ctx context.Context, pluginID string, in AllowInput, by int64) (AllowEntry, error) {
	if _, err := s.cfg.Plugins.GetPlugin(ctx, pluginID); err != nil {
		return AllowEntry{}, ErrNotFound
	}
	var entry AllowEntry
	switch in.Kind {
	case "host":
		r, err := remotehttp.ParseHostRule(in.Value, in.Ports)
		if err != nil {
			return AllowEntry{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		entry = AllowEntry{PluginID: pluginID, Kind: "host", Value: r.Host, Ports: r.Ports, Note: in.Note}
	case "cidr":
		r, err := remotehttp.ParseCIDRRule(in.Value, in.Ports)
		if err != nil {
			return AllowEntry{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		entry = AllowEntry{PluginID: pluginID, Kind: "cidr", Value: r.Prefix.String(), Ports: r.Ports, Note: in.Note}
	default:
		return AllowEntry{}, fmt.Errorf("%w: kind must be host or cidr", ErrInvalid)
	}
	out, err := s.cfg.Store.AddAllow(ctx, entry, by)
	if err != nil {
		return AllowEntry{}, err
	}
	s.forgetPlugin(pluginID)
	s.audit(ctx, by, "plugin.remote.allowlist_add", pluginID, map[string]any{"kind": out.Kind, "value": out.Value, "ports": out.Ports})
	return out, nil
}

// DeleteAllow 删除规则。
func (s *Service) DeleteAllow(ctx context.Context, pluginID string, id int64, by int64) error {
	if err := s.cfg.Store.DeleteAllow(ctx, pluginID, id); err != nil {
		return err
	}
	s.forgetPlugin(pluginID)
	s.audit(ctx, by, "plugin.remote.allowlist_delete", pluginID, map[string]any{"id": id})
	return nil
}

// RotateKey 轮换签名密钥。
func (s *Service) RotateKey(ctx context.Context, pluginID string, grace time.Duration, by int64) (KeyInfo, error) {
	if _, err := s.cfg.Plugins.GetPlugin(ctx, pluginID); err != nil {
		return KeyInfo{}, ErrNotFound
	}
	k, err := s.cfg.Keys.Rotate(ctx, pluginID, by, grace)
	if err != nil {
		return KeyInfo{}, err
	}
	s.audit(ctx, by, "plugin.remote.key_rotate", pluginID, map[string]any{"key_id": k.KeyID})
	return k, nil
}

// RevokeKey 撤销密钥。
func (s *Service) RevokeKey(ctx context.Context, pluginID, keyID string, by int64) error {
	if err := s.cfg.Keys.Revoke(ctx, pluginID, keyID); err != nil {
		return err
	}
	s.audit(ctx, by, "plugin.remote.key_revoke", pluginID, map[string]any{"key_id": keyID})
	return nil
}

// ListCredentials 列出服务凭据。
func (s *Service) ListCredentials(ctx context.Context, pluginID, serviceID string) ([]Credential, error) {
	if _, _, err := s.declaredService(ctx, pluginID, serviceID); err != nil {
		return nil, err
	}
	return s.cfg.Store.ListCredentials(ctx, pluginID, serviceID)
}

// TestResult 是连通性测试结果。
type TestResult struct {
	OK     bool   `json:"ok"`
	Status string `json:"status"` // 稳定短码，不含远程响应内容
	MS     int    `json:"ms"`
}

// TestConnection 向远程服务发起一次签名的 ping（POST /urmail/v1/ping），走与正式调用完全相同的出站策略。
// 即使服务尚未启用也允许测试（先测通再启用），但仍受白名单约束。
func (s *Service) TestConnection(ctx context.Context, pluginID, serviceID string, by int64) (TestResult, error) {
	rec, decl, err := s.declaredService(ctx, pluginID, serviceID)
	if err != nil {
		return TestResult{}, err
	}
	if rec.Publisher != plugin.OfficialPublisher {
		return TestResult{}, ErrOfficialOnly
	}
	st, _, err := s.cfg.Store.GetService(ctx, pluginID, serviceID)
	if err != nil {
		return TestResult{}, err
	}
	res := s.pingOnce(ctx, rec, decl, st)
	_ = s.cfg.Store.RecordTest(ctx, pluginID, serviceID, res.OK, res.Status, res.MS, s.cfg.Now())
	s.audit(ctx, by, "plugin.remote.test", pluginID, map[string]any{"service_id": serviceID, "ok": res.OK, "status": res.Status})
	return res, nil
}

func (s *Service) pingOnce(ctx context.Context, rec plugin.PluginRecord, decl plugingo.RemoteServiceDecl, st ServiceState) TestResult {
	if !contracts.IsSupportedRemoteProtocol(decl.Protocol) {
		return TestResult{Status: "unsupported_protocol"}
	}
	endpoint := effectiveEndpoint(decl, st)
	if endpoint == "" {
		return TestResult{Status: "not_configured"}
	}
	// 测试沿用「启用」之外的全部检查：临时视为已启用，复用 roundTrip 的限流 / 熔断 / 出站策略。
	tmp := st
	tmp.Enabled = true
	started := s.cfg.Now()
	raw, err := s.roundTripWithState(ctx, rec, decl, plugingo.RemotePingPath, map[string]any{
		"v": 1, "app_id": rec.ID, "service_id": decl.ID, "ping": true,
	}, 5*time.Second, tmp, false)
	ms := int(s.cfg.Now().Sub(started) / time.Millisecond)
	if err != nil {
		return TestResult{Status: testStatusOf(err), MS: ms}
	}
	var probe struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal(raw, &probe) != nil || !probe.OK {
		return TestResult{Status: "bad_response", MS: ms}
	}
	return TestResult{OK: true, Status: "ok", MS: ms}
}

func testStatusOf(err error) string {
	switch {
	case errors.Is(err, ErrBlocked):
		return "blocked"
	case errors.Is(err, ErrBreakerOpen):
		return "breaker_open"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrNotConfigured):
		return "not_configured"
	case errors.Is(err, ErrUnsupported):
		return "unsupported_protocol"
	case errors.Is(err, ErrBadResponse):
		return "bad_response"
	case errors.Is(err, ErrNoActiveKey):
		return "no_key"
	case strings.Contains(err.Error(), "timeout"):
		return "timeout"
	default:
		return "upstream_error"
	}
}
