package pluginops

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// 宿主进程的转发表必须与网关侧 pluginapi 的真实 op 表一致（名称与 ReadOnly）。
func TestForwardedOpsMatchPluginAPI(t *testing.T) {
	actual := map[string]bool{}
	for _, op := range pluginapi.Ops() {
		actual[op.Name] = op.ReadOnly
	}
	if len(actual) != len(Ops) {
		t.Fatalf("forward table has %d ops, pluginapi has %d", len(Ops), len(actual))
	}
	for name, ro := range actual {
		got, ok := Ops[name]
		if !ok || got != ro {
			t.Fatalf("op %s: forwarded=%v ok=%v, pluginapi readOnly=%v", name, got, ok, ro)
		}
	}
	all := All()
	for name, ro := range actual {
		if all[name].ReadOnly != ro {
			t.Fatalf("%s readOnly mismatch", name)
		}
		_, hasService := all[ServicePrefix+name]
		if hasService != ro {
			t.Fatalf("service variant of %s: have=%v, readOnly=%v (只读 op 才有 service 变体)", name, hasService, ro)
		}
	}
}

func TestInitRegistersWithHost(t *testing.T) {
	registered := pluginhost.ForwardedOps(pluginhost.HostCapWorkspace)
	if len(registered) != len(All()) {
		t.Fatalf("registered %d ops, want %d", len(registered), len(All()))
	}
}
