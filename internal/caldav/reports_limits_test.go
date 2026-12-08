package caldav

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
)

func TestCalDAVReportLimits(t *testing.T) {
	srv := &Server{}
	p := appcollab.Principal{TenantID: 1, MailboxID: 1}

	// 1. sync-collection with nresults=0 must be rejected with 400.
	syncBody := `<D:sync-collection xmlns:D="DAV:"><D:sync-token>urn:urmail:caldav:1:0</D:sync-token><D:limit><D:nresults>0</D:nresults></D:limit></D:sync-collection>`
	reqSync := httptest.NewRequestWithContext(context.Background(), "REPORT", "/caldav/calendar/", strings.NewReader(syncBody))
	recSync := httptest.NewRecorder()
	srv.report(recSync, reqSync, p)
	if recSync.Code != http.StatusBadRequest {
		t.Fatalf("nresults=0: got %d, want 400", recSync.Code)
	}

	// 2. calendar-multiget with >500 hrefs must be rejected with 400.
	var b strings.Builder
	b.WriteString(`<C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`)
	for i := 0; i < maxMultigetHrefs+1; i++ {
		fmt.Fprintf(&b, "<D:href>/caldav/calendar/ev-%d.ics</D:href>", i)
	}
	b.WriteString(`</C:calendar-multiget>`)
	reqMG := httptest.NewRequestWithContext(context.Background(), "REPORT", "/caldav/calendar/", strings.NewReader(b.String()))
	recMG := httptest.NewRecorder()
	srv.report(recMG, reqMG, p)
	if recMG.Code != http.StatusBadRequest {
		t.Fatalf("multiget >500 hrefs: got %d, want 400", recMG.Code)
	}
}
