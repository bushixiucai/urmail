package carddav

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCardDAVReportLimits(t *testing.T) {
	h := &Handler{}
	p := principal{TenantID: 1, MailboxID: 1}

	// 1. sync-collection with nresults=0 must be rejected with 400.
	syncBody := `<D:sync-collection xmlns:D="DAV:"><D:sync-token>urn:urmail:carddav:1:0</D:sync-token><D:limit><D:nresults>0</D:nresults></D:limit></D:sync-collection>`
	reqSync := httptest.NewRequestWithContext(context.Background(), "REPORT", "/carddav/1/contacts/", strings.NewReader(syncBody))
	recSync := httptest.NewRecorder()
	h.reportSync(recSync, []byte(syncBody), reqSync, p)
	if recSync.Code != http.StatusBadRequest {
		t.Fatalf("nresults=0: got %d, want 400", recSync.Code)
	}

	// 2. addressbook-multiget with >500 hrefs must be rejected with 400.
	var b strings.Builder
	b.WriteString(`<C:addressbook-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav">`)
	for i := 0; i < maxMultigetHrefs+1; i++ {
		fmt.Fprintf(&b, "<D:href>/carddav/1/contacts/%d.vcf</D:href>", i)
	}
	b.WriteString(`</C:addressbook-multiget>`)
	rawMG := []byte(b.String())
	reqMG := httptest.NewRequestWithContext(context.Background(), "REPORT", "/carddav/1/contacts/", strings.NewReader(b.String()))
	recMG := httptest.NewRecorder()
	h.reportMultiget(recMG, rawMG, reqMG, p)
	if recMG.Code != http.StatusBadRequest {
		t.Fatalf("multiget >500 hrefs: got %d, want 400", recMG.Code)
	}
}
