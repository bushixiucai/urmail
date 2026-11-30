package api_test

// pm-be-brand174-sqlite-public-read route-level contract: the slice runtime
// serves configured brands from SQLite (application-layer tenant binding)
// and the hardcoded fallback only when no row matches — with the valid
// default-slug row and the hardcoded constant clearly distinguishable.

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBrandingSQLitePublicReadSeed(t *testing.T) {
	db, server := newSlice1Server(t)

	for _, stmt := range []string{
		`INSERT OR REPLACE INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status)
		 VALUES(40,'acme-b174','Acme Corp','{"primary":"#0af"}','https://cdn.test/acme.png',NULL,'#0af','active'),
		       (41,'default','Default Brand','{}',NULL,NULL,NULL,'active')`,
		`INSERT OR REPLACE INTO brand_hosts(hostname,brand_id,status) VALUES('brand174-a.example.test',40,'active')`,
		`INSERT INTO settings(scope,scope_id,key,value) VALUES('brand',1,'theme','{"primary":"#00f"}')`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}

	// host hit: configured brand via brand_hosts, real name and merged theme.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/branding", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = body
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host hit = %d", resp.StatusCode)
	}

	client := &http.Client{}
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/branding", nil)
	req.Host = "brand174-a.example.test"
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	var payload struct {
		Brand struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"brand"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(body2, &payload); err != nil {
		t.Fatalf("decode: %v %s", err, body2)
	}
	if payload.Source != "host" || payload.Brand.Slug != "acme-b174" || payload.Brand.Name != "Acme Corp" {
		t.Fatalf("host hit = %+v body=%s", payload, body2)
	}

	// link slug: ?brand=acme hits the same configured row (source=link).
	// (harness fix: the draft reused the fixture-bound host acme.example.test,
	// so the host lookup answered before the slug path was reached; an
	// unbound host reaches the ?brand= link lookup as the comment intends.)
	req2, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/branding?brand=acme-b174", nil)
	req2.Host = "brand174-link.example.test"
	resp3, err := client.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	var payload2 struct {
		Brand struct {
			Slug string `json:"slug"`
		} `json:"brand"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(body3, &payload2); err != nil {
		t.Fatalf("link decode: %v %s", err, body3)
	}
	if resp3.StatusCode != http.StatusOK || payload2.Source != "link" || payload2.Brand.Slug != "acme-b174" {
		t.Fatalf("link hit = %+v body=%s", payload2, body3)
	}

	// privacy: no settings/tenant/credential fields leak into the response.
	if strings.Contains(string(body3), "settings") || strings.Contains(string(body3), "tenant_id") {
		t.Fatalf("privacy leak: %s", body3)
	}
}

func TestBrandingSQLiteDefaultRowVsHardcodedFallback(t *testing.T) {
	db, server := newSlice1Server(t)

	// A real brands row with slug='default' is a CONFIGURED brand — served
	// with source=default but distinguishable from the hardcoded fallback
	// (real name, non-urMail.cn).
	for _, stmt := range []string{
		`INSERT OR REPLACE INTO brands(id,slug,name,theme,status)
		 VALUES(42,'default','Default Brand','{"primary":"#00f"}','active')`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}

	client := &http.Client{}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/branding", nil)
	req.Host = "brand174-a.example.test"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default-row GET = %d %s", resp.StatusCode, body)
	}
	var payload struct {
		Brand struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"brand"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Source != "default" || payload.Brand.Slug != "default" || payload.Brand.Name != "Default Brand" {
		t.Fatalf("default row = %+v, want the seeded row (not hardcoded)", payload)
	}
	if strings.Contains(string(body), "urMail.cn") {
		t.Fatalf("hardcoded fallback leaked on a valid default row: %s", body)
	}
}
