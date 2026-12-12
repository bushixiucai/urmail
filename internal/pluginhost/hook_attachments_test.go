package pluginhost

import (
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func scanRequest() plugingo.HookRequest {
	return plugingo.HookRequest{Attachments: []plugingo.HookAttachment{
		{Filename: "a.exe", SHA256: "aa", ContentBase64: "QUJD"},
		{Filename: "b.pdf", SHA256: "bb", ContentBase64: "REVG"},
	}}
}

func TestScopeRequestForHookStripsContentWithoutGrant(t *testing.T) {
	req := scanRequest()
	got := scopeRequestForHook(attachmentScanStage, ApprovedHookSpec{}, req)
	for _, a := range got.Attachments {
		if a.ContentBase64 != "" || a.SHA256 == "" || a.Filename == "" {
			t.Fatalf("content must be removed, metadata kept: %+v", a)
		}
	}
	// 共享的请求不能被改写：后面被授权的钩子仍要能看到内容。
	if req.Attachments[0].ContentBase64 != "QUJD" {
		t.Fatal("input request was mutated")
	}
}

func TestScopeRequestForHookKeepsContentForGrantedHookOnly(t *testing.T) {
	req := scanRequest()
	granted := scopeRequestForHook(attachmentScanStage, ApprovedHookSpec{AttachmentContent: true}, req)
	if granted.Attachments[0].ContentBase64 != "QUJD" {
		t.Fatal("granted hook must keep content")
	}
	other := scopeRequestForHook(attachmentScanStage, ApprovedHookSpec{}, req)
	if other.Attachments[0].ContentBase64 != "" {
		t.Fatal("ungranted hook must not see content even if another hook was granted")
	}
}

func TestScopeRequestForHookIgnoresOtherStages(t *testing.T) {
	req := scanRequest()
	got := scopeRequestForHook("smtp.inbound@1", ApprovedHookSpec{}, req)
	if got.Attachments[0].ContentBase64 != "QUJD" {
		t.Fatal("other stages are passed through unchanged")
	}
}
