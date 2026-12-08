package dnsprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAliyunEnsureTXT_ExactRRMatch(t *testing.T) {
	var actions []string
	var updatedID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("Action")
		actions = append(actions, action)
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "DescribeDomainRecords":
			// First record is a substring match (_dmarc.sub), second is exact (_dmarc).
			_, _ = w.Write([]byte(`{"DomainRecords":{"Record":[{"RecordId":"rec-sub","RR":"_dmarc.sub","Type":"TXT","Value":"old"},{"RecordId":"rec-exact","RR":"_dmarc","Type":"TXT","Value":"old"}]}}`))
		case "UpdateDomainRecord":
			updatedID = r.URL.Query().Get("RecordId")
			_, _ = w.Write([]byte(`{"RecordId":"rec-exact"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	a := &Aliyun{
		AccessKeyID:     "id",
		AccessKeySecret: "sec",
		Client:          srv.Client(),
		Base:            srv.URL + "/",
	}
	if err := a.EnsureTXT(context.Background(), "example.com", "_dmarc.example.com", "v=DMARC1; p=reject"); err != nil {
		t.Fatalf("EnsureTXT: %v", err)
	}
	if updatedID != "rec-exact" {
		t.Fatalf("updated RecordId = %q, want rec-exact", updatedID)
	}
}
