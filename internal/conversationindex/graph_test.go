package conversationindex

import (
	"slices"
	"strings"
	"testing"

	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

func TestDuplicateMessageIDsDoNotJoinIndependentPhysicalCopies(t *testing.T) {
	rows := []storepg.ConversationEdgesRow{
		{Folder: "INBOX", UidValidity: 1, Uid: 1, MessageID: "dupe@example"},
		{Folder: "Sent", UidValidity: 2, Uid: 1, MessageID: "dupe@example"},
		{Folder: "INBOX", UidValidity: 1, Uid: 2, MessageID: "reply@example", ReplyIds: []string{"dupe@example"}},
		{Folder: "INBOX", UidValidity: 1, Uid: 3, ReplyIds: []string{"reply@example"}},
		{Folder: "INBOX", UidValidity: 1, Uid: 4, MessageID: "sibling@example", ReplyIds: []string{"dupe@example"}},
	}
	g := assignGroups(rows)
	if len(g) != 5 || g[4].GroupID == g[2].GroupID || g[0].GroupID == g[1].GroupID || g[2].GroupID == g[0].GroupID || g[2].GroupID == g[1].GroupID || g[2].GroupID != g[3].GroupID {
		t.Fatalf("ambiguous duplicate parent %+v", g)
	}
}

func TestCanonicalReferences(t *testing.T) {
	for _, tt := range []struct {
		refs, parent string
		want         []string
	}{
		{`<"A.b"@Test.Example> <A.b@test.EXAMPLE>`, "<wrong@example>", []string{"A.b@test.example"}},
		{`<"A\.b"@example> <a.b@example>`, "", []string{"A.b@example", "a.b@example"}},
		{"<a..b@example> <a,<@bad> <x@y:bad>", "<fallback@example>", []string{"fallback@example"}},
		{`(ignore (nested \) <one@test>) <two@test>) "display \"<three@test>" <"yes"@EXAMPLE>`, "", []string{"yes@example"}},
		{"(ignore <ignored@test>)\r\n\t<real@example>\r\n <child@example>", "", []string{"real@example", "child@example"}},
		{`"only <ignored@example>" (also <ignored2@example>)`, "<fallback@example>", []string{"fallback@example"}},
		{strings.Repeat("x", maxReplyHeaderBytes+1), "<safe@example>", []string{"safe@example"}},
		{strings.Repeat("<hi@example> ", maxReplyIDs+1), "", []string{}},
	} {
		if result := replyIDs(tt.refs, tt.parent); !slices.Equal(result, tt.want) {
			t.Fatalf("IDs %q wanted %q", result, tt.want)
		}
	}
}
