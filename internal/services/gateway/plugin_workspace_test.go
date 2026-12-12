package gateway

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

func TestWorkspaceHandlerOpMetadata(t *testing.T) {
	h := &workspaceCallHandler{}
	if h.Capability() != "core:workspace@1" {
		t.Fatalf("capability = %s", h.Capability())
	}
	list, ok := h.Op("tasks.list")
	if !ok || !list.ReadOnly || !slices.Equal(list.RequiredScopes, []string{"workspace.tasks:read"}) || list.AllowAppService {
		t.Fatalf("tasks.list = %+v", list)
	}
	del, ok := h.Op("tasks.delete")
	if !ok || del.ReadOnly || !del.HighRisk || !slices.Equal(del.RequiredScopes, []string{"workspace.tasks:delete"}) {
		t.Fatalf("tasks.delete = %+v", del)
	}
	svc, ok := h.Op("service.tasks.list")
	if !ok || !svc.ReadOnly || !svc.HighRisk || !slices.Equal(svc.RequiredScopes, []string{"app:workspace.tasks.read"}) {
		t.Fatalf("service.tasks.list = %+v", svc)
	}
	// 应用服务主体没有写 op，也没有未登记的 op。
	for _, name := range []string{"service.tasks.create", "service.tasks.delete", "service.nope", "nope", "service."} {
		if _, ok := h.Op(name); ok {
			t.Fatalf("%s must not exist", name)
		}
	}
	// 每个 service.* op 的 scope 都必须被分发器识别为组织级 scope，否则永远无法被应用服务主体调用。
	for _, op := range pluginapi.Ops() {
		if !op.ReadOnly {
			continue
		}
		m, ok := h.Op("service." + op.Name)
		if !ok || len(m.RequiredScopes) != 1 || !IsOrgScope(m.RequiredScopes[0]) {
			t.Fatalf("service.%s: %+v", op.Name, m)
		}
	}
}

func TestIsOrgScopeAcceptsWorkspaceAndKeepsPriorRules(t *testing.T) {
	if !IsOrgScope("app:workspace.tasks.read") {
		t.Fatal("workspace org scope not recognized")
	}
	if !IsOrgScope("app:collections.read") {
		t.Fatal("prior app: prefix rule was lost")
	}
	if IsOrgScope("workspace.tasks:read") || IsOrgScope("") {
		t.Fatal("member scope treated as org scope")
	}
	if !plugin.IsOrgScope("app:workspace.directory.read") {
		t.Fatal("catalog disagrees")
	}
}

func TestWorkspaceCallErrorMapping(t *testing.T) {
	cases := []struct {
		err    *pluginapi.Error
		code   string
		status int
	}{
		{pluginapi.ErrCrossMailbox, PluginCallCodeForbidden, http.StatusForbidden},
		{pluginapi.ErrServiceWriteDenied, PluginCallCodeForbidden, http.StatusForbidden},
		{pluginapi.ErrInvalidParams, PluginCallCodeInvalidRequest, http.StatusBadRequest},
		{pluginapi.ErrUnknownOp, PluginCallCodeOpUnknown, http.StatusNotFound},
		{pluginapi.ErrRateLimited, PluginCallCodeRateLimited, http.StatusTooManyRequests},
		{pluginapi.ErrNotFound, "NOT_FOUND", http.StatusNotFound},
		{pluginapi.ErrIdempotencyReused, "IDEMPOTENCY_KEY_REUSED", http.StatusUnprocessableEntity},
	}
	for _, c := range cases {
		got := workspaceCallError(c.err)
		if got.Code != c.code || got.HTTPStatus() != c.status {
			t.Fatalf("%s → %s/%d, want %s/%d", c.err.Code, got.Code, got.HTTPStatus(), c.code, c.status)
		}
		if c.code == PluginCallCodeForbidden && got.Message != c.err.Code {
			t.Fatalf("forbidden must keep the specific code in message: %+v", got)
		}
	}
	if got := workspaceCallError(errors.New("pq: secret detail")); got.Code != PluginCallCodeInternal || strings.Contains(got.Message, "secret") {
		t.Fatalf("internal error leaked: %+v", got)
	}
}

// 主体与 op 变体必须严格对应：应用服务主体不能调成员 op，成员主体不能调 service.* op。
func TestWorkspaceHandlerRejectsPrincipalMismatch(t *testing.T) {
	h := &workspaceCallHandler{api: pluginapi.New(pluginapi.Deps{})}
	for name, tc := range map[string]struct {
		principal PluginPrincipalKind
		op        string
	}{
		"service on member op":   {PrincipalAppService, "tasks.list"},
		"delegated on service":   {PrincipalDelegated, "service.tasks.list"},
		"initiated on service":   {PrincipalAppInitiated, "service.tasks.list"},
		"unknown principal":      {"", "tasks.list"},
		"service principal fake": {"admin", "service.tasks.list"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := h.Handle(t.Context(), PluginCallContext{PluginID: "x", Principal: tc.principal, MailboxID: 1}, tc.op, nil)
			var pce *PluginCallError
			if !errors.As(err, &pce) || pce.Code != PluginCallCodeForbidden {
				t.Fatalf("got %v", err)
			}
		})
	}
}
