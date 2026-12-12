package pluginhost

import (
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// attachmentScanStage mirrors contracts.HookStageAttachmentScan without importing it here.
const attachmentScanStage = "attachment.scan@1"

// scopeRequestForHook returns the request a single hook is allowed to see.
// For attachment.scan@1 the attachment bytes are removed unless the hook was
// explicitly granted content access; every other stage is passed through.
// The input request is never mutated (it is shared by the remaining hooks).
func scopeRequestForHook(stage string, hook ApprovedHookSpec, req plugingo.HookRequest) plugingo.HookRequest {
	if stage != attachmentScanStage || len(req.Attachments) == 0 || hook.AttachmentContent {
		return req
	}
	stripped := make([]plugingo.HookAttachment, len(req.Attachments))
	for i, a := range req.Attachments {
		a.ContentBase64 = ""
		stripped[i] = a
	}
	req.Attachments = stripped
	return req
}
