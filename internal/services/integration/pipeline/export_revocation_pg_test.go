package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

func TestExportAttachmentRevocationWhileQueuedAndAcrossBatches(t *testing.T) {
	t.Run("revoked while queued prevents mail fetch and provider call", func(t *testing.T) {
		for _, mode := range []string{"content_granted", "scope", "manifest", "admin_authz"} {
			t.Run(mode, func(t *testing.T) {
				f := newFixture(t)
				f.installExporter(true)
				adminOK := true
				f.svc.AdminAuthz = func(_ context.Context, _ string) error {
					if !adminOK {
						return ErrNotAuthorized
					}
					return nil
				}
				req := exportReq(f.m1)
				req.IncludeAttachments = true
				e, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", req)
				if err != nil {
					t.Fatal(err)
				}

				switch mode {
				case "content_granted":
					s, err := f.svc.Settings.Get(f.ctx, "arch")
					if err != nil {
						t.Fatal(err)
					}
					s.ContentGranted = false
					if _, err := f.svc.Settings.Put(f.ctx, s); err != nil {
						t.Fatal(err)
					}
				case "scope":
					f.plugins.update("arch", func(r *plugin.PluginRecord) {
						r.ApprovedScopes = []string{"mail.archive:export"}
					})
				case "manifest":
					f.plugins.update("arch", func(r *plugin.PluginRecord) {
						r.Manifest.Providers.Ext[plugingo.ProviderArchiveExport] = []json.RawMessage{
							json.RawMessage(`{"id":"s3","label_key":"arch.s3","formats":["zip"],"include_attachments":false}`),
						}
					})
				case "admin_authz":
					adminOK = false
				}

				if _, err := (&ExportRunner{S: f.svc}).RunOnce(f.ctx); err != nil {
					t.Fatal(err)
				}
				var status, code string
				if err := f.platform.QueryRow(f.ctx, `SELECT status, COALESCE(error_code,'') FROM integration.archive_exports WHERE id=$1`, e.ID).Scan(&status, &code); err != nil {
					t.Fatal(err)
				}
				if status != ExportFailed || code != CodeNotAuthorized {
					t.Fatalf("%s: status=%s code=%s, want failed/%s", mode, status, code, CodeNotAuthorized)
				}
				if n := len(f.prov.byContract(plugingo.ProviderArchiveExport)); n != 0 {
					t.Fatalf("%s: expected 0 provider calls, got %d", mode, n)
				}
			})
		}
	})

	t.Run("revoked across batches stops before next mailbox", func(t *testing.T) {
		f := newFixture(t)
		f.installExporter(true)
		f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
			// Revoke attachment content_granted right after batch 1.
			s, err := f.svc.Settings.Get(f.ctx, "arch")
			if err != nil {
				return plugingo.ProviderResponse{}, err
			}
			s.ContentGranted = false
			if _, err := f.svc.Settings.Put(f.ctx, s); err != nil {
				return plugingo.ProviderResponse{}, err
			}
			return okJSON(struct{}{})
		})
		req := exportReq(f.m1, f.m2)
		req.IncludeAttachments = true
		e, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (&ExportRunner{S: f.svc}).RunOnce(f.ctx); err != nil {
			t.Fatal(err)
		}
		var status, code string
		if err := f.platform.QueryRow(f.ctx, `SELECT status, COALESCE(error_code,'') FROM integration.archive_exports WHERE id=$1`, e.ID).Scan(&status, &code); err != nil {
			t.Fatal(err)
		}
		if status != ExportFailed || code != CodeNotAuthorized {
			t.Fatalf("status=%s code=%s, want failed/%s", status, code, CodeNotAuthorized)
		}
		if n := len(f.prov.byContract(plugingo.ProviderArchiveExport)); n != 1 {
			t.Fatalf("expected exactly 1 provider call before abort, got %d", n)
		}
	})

	t.Run("admin authz denies CreateExport", func(t *testing.T) {
		f := newFixture(t)
		f.installExporter(true)
		f.svc.AdminAuthz = func(_ context.Context, _ string) error { return ErrNotAuthorized }
		if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1)); !errors.Is(err, ErrNotAuthorized) {
			t.Fatalf("expected ErrNotAuthorized, got %v", err)
		}
	})
}
