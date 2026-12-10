package pluginhost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestHostCapabilityGating_MailOps(t *testing.T) {
	ctx := context.Background()

	imapReq, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:     "imap.example.com",
		Port:     993,
		Username: "user@example.com",
		Password: "secret",
		Op:       "ping",
	})
	smtpReq, _ := json.Marshal(plugingo.SMTPSendRequest{
		Host:          "smtp.example.com",
		Port:          465,
		Username:      "user@example.com",
		Password:      "secret",
		From:          "user@example.com",
		To:            []string{"to@example.com"},
		RawMessageB64: base64.StdEncoding.EncodeToString([]byte("Subject: hi\r\n\r\nhello")),
	})

	// 1. Denied when net:imap_smtp@1 is absent (even if other capabilities are present).
	deniedEnv := &HostEnv{
		PluginID:                 "test-mail-denied",
		ApprovedHosts:            []string{"imap.example.com", "smtp.example.com"},
		ApprovedHostCapabilities: []string{"core:api@1", "core:kv@1", "net:http@1"},
	}
	imapDenied := deniedEnv.handleMailIMAPOp(ctx, imapReq)
	if !strings.Contains(imapDenied.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(imapDenied.Error, "net:imap_smtp@1") {
		t.Fatalf("expected IMAP capability denied error, got %+v", imapDenied)
	}
	smtpDenied := deniedEnv.handleMailSMTPSend(ctx, smtpReq)
	if !strings.Contains(smtpDenied.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(smtpDenied.Error, "net:imap_smtp@1") {
		t.Fatalf("expected SMTP capability denied error, got %+v", smtpDenied)
	}

	// 2. Passes capability check when net:imap_smtp@1 is present (reaches host validation).
	allowedEnv := &HostEnv{
		PluginID:                 "test-mail-allowed",
		ApprovedHosts:            []string{},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
	}
	imapAllowed := allowedEnv.handleMailIMAPOp(ctx, imapReq)
	if strings.Contains(imapAllowed.Error, ErrHostCapabilityDenied.Error()) {
		t.Fatalf("expected IMAP to pass capability check, got %+v", imapAllowed)
	}
	if !strings.Contains(imapAllowed.Error, "not in approved_hosts") {
		t.Fatalf("expected IMAP to reach host validation error, got %+v", imapAllowed)
	}

	smtpAllowed := allowedEnv.handleMailSMTPSend(ctx, smtpReq)
	if strings.Contains(smtpAllowed.Error, ErrHostCapabilityDenied.Error()) {
		t.Fatalf("expected SMTP to pass capability check, got %+v", smtpAllowed)
	}
	if !strings.Contains(smtpAllowed.Error, "not in approved_hosts") {
		t.Fatalf("expected SMTP to reach host validation error, got %+v", smtpAllowed)
	}
}

func TestHostCapabilityGating_HTTPAPIAndKV(t *testing.T) {
	ctx := context.Background()
	emptyEnv := &HostEnv{
		PluginID: "test-empty-caps",
	}

	httpReq, _ := json.Marshal(plugingo.OutboundHTTPRequest{Method: "GET", URL: "https://example.com"})
	httpResp := emptyEnv.handleOutboundHTTP(ctx, httpReq)
	if !strings.Contains(httpResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(httpResp.Error, "net:http@1") {
		t.Fatalf("expected http_request capability denied error, got %+v", httpResp)
	}

	apiReq, _ := json.Marshal(plugingo.HostAPICallRequest{Method: "GET", Path: "/api/plugin/v1/self/config"})
	apiResp := emptyEnv.handleHostAPICall(ctx, apiReq)
	if !strings.Contains(apiResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(apiResp.Error, "core:api@1") {
		t.Fatalf("expected host_api_call capability denied error, got %+v", apiResp)
	}

	kvGetReq, _ := json.Marshal(plugingo.KVGetRequest{Key: "k"})
	kvGetResp := emptyEnv.handleKVGet(ctx, kvGetReq)
	if !strings.Contains(kvGetResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(kvGetResp.Error, "core:kv@1") {
		t.Fatalf("expected kv_get capability denied error, got %+v", kvGetResp)
	}

	kvPutReq, _ := json.Marshal(plugingo.KVPutRequest{Key: "k", ValueB64: "YQ=="})
	kvPutResp := emptyEnv.handleKVPut(ctx, kvPutReq)
	if !strings.Contains(kvPutResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(kvPutResp.Error, "core:kv@1") {
		t.Fatalf("expected kv_put capability denied error, got %+v", kvPutResp)
	}

	kvDelReq, _ := json.Marshal(plugingo.KVDeleteRequest{Key: "k"})
	kvDelResp := emptyEnv.handleKVDelete(ctx, kvDelReq)
	if !strings.Contains(kvDelResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(kvDelResp.Error, "core:kv@1") {
		t.Fatalf("expected kv_delete capability denied error, got %+v", kvDelResp)
	}

	kvListReq, _ := json.Marshal(plugingo.KVListRequest{})
	kvListResp := emptyEnv.handleKVList(ctx, kvListReq)
	if !strings.Contains(kvListResp.Error, ErrHostCapabilityDenied.Error()) || !strings.Contains(kvListResp.Error, "core:kv@1") {
		t.Fatalf("expected kv_list capability denied error, got %+v", kvListResp)
	}
}

func TestNewPluginRuntime_RejectsIncompatibleContractsAndMissingHookExport(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wasmBytes := buildTestWasm(t, testPluginSource)

	t.Run("incompatible host_abi", func(t *testing.T) {
		pkgBytes := buildTestURPlug(t, ManifestV2{
			SchemaVersion: 4,
			ID:            "bad-abi",
			Version:       "1.0.0",
			Compatibility: &contracts.PluginCompatInput{
				HostABI:       ">=99.0.0",
				HostAPI:       ">=1.0.0",
				UrmailVersion: ">=1.0.0",
			},
		}, wasmBytes, nil)

		_, err := NewPluginRuntime(ctx, PluginSpec{
			PluginID:     "bad-abi",
			Version:      "1.0.0",
			Enabled:      true,
			PackageBytes: pkgBytes,
		}, logger, nil)
		if !errors.Is(err, ErrPluginIncompatible) {
			t.Fatalf("expected ErrPluginIncompatible, got %v", err)
		}
		var incompatErr *IncompatibleLoadError
		if !errors.As(err, &incompatErr) {
			t.Fatalf("expected *IncompatibleLoadError, got %T", err)
		}
		if incompatErr.Report.Compatible || len(incompatErr.Report.FailedContracts) == 0 {
			t.Fatalf("expected failed contracts in report, got %+v", incompatErr.Report)
		}
	})

	t.Run("removed or unknown hook", func(t *testing.T) {
		pkgBytes := buildTestURPlug(t, ManifestV2{
			SchemaVersion: 4,
			ID:            "bad-hook",
			Version:       "1.0.0",
			Compatibility: &contracts.PluginCompatInput{
				HostABI:       ">=2.0.0",
				HostAPI:       ">=1.0.0",
				UrmailVersion: ">=1.0.0",
			},
			Hooks: []contracts.HookCompatSpec{
				{Stage: "smtp.removed_legacy@0"},
			},
		}, wasmBytes, nil)

		_, err := NewPluginRuntime(ctx, PluginSpec{
			PluginID:     "bad-hook",
			Version:      "1.0.0",
			Enabled:      true,
			PackageBytes: pkgBytes,
		}, logger, nil)
		if !errors.Is(err, ErrPluginIncompatible) {
			t.Fatalf("expected ErrPluginIncompatible, got %v", err)
		}
	})

	t.Run("declared hook missing on_hook export", func(t *testing.T) {
		// testPluginSource does not export on_hook.
		pkgBytes := buildTestURPlug(t, ManifestV2{
			SchemaVersion: 4,
			ID:            "missing-on-hook",
			Version:       "1.0.0",
			Compatibility: &contracts.PluginCompatInput{
				HostABI:       ">=2.0.0",
				HostAPI:       ">=1.0.0",
				UrmailVersion: ">=1.0.0",
			},
			Hooks: []contracts.HookCompatSpec{
				{Stage: "smtp.inbound@1"},
			},
		}, wasmBytes, nil)

		_, err := NewPluginRuntime(ctx, PluginSpec{
			PluginID:     "missing-on-hook",
			Version:      "1.0.0",
			Enabled:      true,
			PackageBytes: pkgBytes,
		}, logger, nil)
		if !errors.Is(err, ErrPluginIncompatible) {
			t.Fatalf("expected ErrPluginIncompatible when on_hook is missing, got %v", err)
		}
	})
}

type stubIncompatSource struct {
	specs          []PluginSpec
	incompatPlugin string
	incompatReport contracts.CompatibilityReport
	statusPlugin   string
	statusValue    string
	statusErr      string
}

func (s *stubIncompatSource) ListEnabledPlugins(context.Context) ([]PluginSpec, error) {
	return append([]PluginSpec(nil), s.specs...), nil
}

func (s *stubIncompatSource) ReportIncompatible(_ context.Context, pluginID string, report contracts.CompatibilityReport) error {
	s.incompatPlugin = pluginID
	s.incompatReport = report
	return nil
}

func (s *stubIncompatSource) ReportStatus(_ context.Context, pluginID, status, lastError string) error {
	s.statusPlugin = pluginID
	s.statusValue = status
	s.statusErr = lastError
	return nil
}

type stubStatusOnlySource struct {
	specs        []PluginSpec
	statusPlugin string
	statusValue  string
	statusErr    string
}

func (s *stubStatusOnlySource) ListEnabledPlugins(context.Context) ([]PluginSpec, error) {
	return append([]PluginSpec(nil), s.specs...), nil
}

func (s *stubStatusOnlySource) ReportStatus(_ context.Context, pluginID, status, lastError string) error {
	s.statusPlugin = pluginID
	s.statusValue = status
	s.statusErr = lastError
	return nil
}

func TestWatcherReconcile_IncompatiblePlugin(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wasmBytes := buildTestWasm(t, testPluginSource)

	pkgBytes := buildTestURPlug(t, ManifestV2{
		SchemaVersion: 4,
		ID:            "incompat-plugin",
		Version:       "1.0.0",
		Compatibility: &contracts.PluginCompatInput{
			HostABI:       ">=99.0.0",
			HostAPI:       ">=1.0.0",
			UrmailVersion: ">=1.0.0",
		},
	}, wasmBytes, nil)

	t.Run("uses IncompatibleStatusReporter when implemented", func(t *testing.T) {
		mgr := NewHostManager(logger, nil)
		defer mgr.Close(ctx)

		src := &stubIncompatSource{
			specs: []PluginSpec{
				{
					PluginID:     "incompat-plugin",
					Version:      "1.0.0",
					Enabled:      true,
					PackageBytes: pkgBytes,
				},
			},
		}
		w := NewWatcher(src, nil, mgr, nil, time.Minute, logger)
		if err := w.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if src.incompatPlugin != "incompat-plugin" {
			t.Fatalf("expected ReportIncompatible for incompat-plugin, got %q", src.incompatPlugin)
		}
		if src.incompatReport.Compatible || len(src.incompatReport.FailedContracts) == 0 {
			t.Fatalf("expected incompatible report, got %+v", src.incompatReport)
		}
		if src.statusValue != "" {
			t.Fatalf("did not expect ReportStatus when ReportIncompatible succeeded, got %q", src.statusValue)
		}
	})

	t.Run("falls back to ReportStatus with StatusDisabledIncompatible", func(t *testing.T) {
		mgr := NewHostManager(logger, nil)
		defer mgr.Close(ctx)

		src := &stubStatusOnlySource{
			specs: []PluginSpec{
				{
					PluginID:     "incompat-plugin",
					Version:      "1.0.0",
					Enabled:      true,
					PackageBytes: pkgBytes,
				},
			},
		}
		w := NewWatcher(src, nil, mgr, nil, time.Minute, logger)
		if err := w.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if src.statusPlugin != "incompat-plugin" || src.statusValue != StatusDisabledIncompatible {
			t.Fatalf("expected status %q for incompat-plugin, got (%q, %q)", StatusDisabledIncompatible, src.statusPlugin, src.statusValue)
		}
	})
}

func TestV5HostRejectsRetiredBackendHook(t *testing.T) {
	raw := buildTestURPlug(t, ManifestV2{
		SchemaVersion: contracts.AppPlatformManifestVersion, ID: "retired-test", Version: "1.0.0",
		BackendHooks: json.RawMessage(`[{"hook":"mail.message.render_meta","type":"filter"}]`),
	}, []byte{0}, nil)
	_, err := NewPluginRuntime(t.Context(), PluginSpec{PluginID: "retired-test", CoreVersion: "2.0.0", PackageBytes: raw}, nil, nil)
	var failure *IncompatibleLoadError
	if !errors.As(err, &failure) {
		t.Fatalf("expected a retired-contract rejection before compilation, got %v", err)
	}
	for _, contract := range failure.Report.FailedContracts {
		if contract.Kind == "manifest" && contract.ID == "backend_hooks" {
			return
		}
	}
	t.Fatalf("missing retired-contract diagnostic: %+v", failure.Report)
}
