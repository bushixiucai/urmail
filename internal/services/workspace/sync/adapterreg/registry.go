// Package adapterreg 是同步引擎的适配器工厂注册表（M5-T3a / T3b 共用）。
//
// 引擎只认一个 synctypes.AdapterFactory；真实实现按来源端点的 scheme 分派：
//
//	provider://<plugin_id>/<source_id> → T3b provideradapter（WASM / M3 远程 Provider）
//	https://…（以及 T3a 自行决定的 http）  → T3a DAV 适配器
//
// 「各自注册、互不改对方文件」：每一方只在自己的装配代码里调用 Register，注册表本身不 import 任何适配器实现，
// 因此两个并行任务不会在包依赖上互相牵制。没有注册的 scheme 返回 engine.ErrNoAdapter（链路降级退避，不崩溃）。
package adapterreg

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Registry 是按 scheme 分派的 AdapterFactory。并发安全；Register 一般只在进程装配期调用。
type Registry struct {
	mu    sync.RWMutex
	byURL map[string]synctypes.AdapterFactory
}

// New 返回空注册表。
func New() *Registry { return &Registry{byURL: map[string]synctypes.AdapterFactory{}} }

// Register 为一个 scheme（大小写不敏感，如 "provider" / "https"）注册工厂。
// 重复注册同一 scheme 是装配错误，返回错误而不是静默覆盖（避免一方悄悄顶掉另一方）。
func (r *Registry) Register(scheme string, f synctypes.AdapterFactory) error {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme == "" || strings.ContainsAny(scheme, ":/ ") {
		return fmt.Errorf("adapterreg: invalid scheme %q", scheme)
	}
	if f == nil {
		return errors.New("adapterreg: nil factory")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byURL[scheme]; dup {
		return fmt.Errorf("adapterreg: scheme %q already registered", scheme)
	}
	r.byURL[scheme] = f
	return nil
}

// MustRegister 是 Register 的装配期便捷形式；失败 panic（只会因编码错误触发）。
func (r *Registry) MustRegister(scheme string, f synctypes.AdapterFactory) {
	if err := r.Register(scheme, f); err != nil {
		panic(err)
	}
}

// Schemes 返回已注册的 scheme（测试 / 诊断用）。
func (r *Registry) Schemes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.byURL))
	for s := range r.byURL {
		out = append(out, s)
	}
	return out
}

// Open 实现 synctypes.AdapterFactory：按 link.Endpoint 的 scheme 分派；未知 / 未注册 → engine.ErrNoAdapter。
func (r *Registry) Open(ctx context.Context, link synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	scheme := schemeOf(link.Endpoint)
	r.mu.RLock()
	f := r.byURL[scheme]
	r.mu.RUnlock()
	if f == nil {
		return nil, engine.ErrNoAdapter
	}
	return f.Open(ctx, link)
}

// schemeOf 只取 scheme，不解析其余部分（各适配器自行严格校验端点；错误信息里不回显端点，端点可能含内网地址）。
func schemeOf(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if i := strings.Index(endpoint, "://"); i > 0 {
		return strings.ToLower(endpoint[:i])
	}
	if u, err := url.Parse(endpoint); err == nil {
		return strings.ToLower(u.Scheme)
	}
	return ""
}
