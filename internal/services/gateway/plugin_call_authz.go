package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 本文件承载「与 gin 解耦的邮箱授权校验」。authorizeMailboxOperation（HTTP 路由用）与
// 调用分发器的 app_initiated 主体共用同一份实现，保证两条路径的授权语义不会漂移（EX-31）。

// authorizeMailboxScope enforces the governance & scope intersection:
// visibility + (approved_scopes ∩ mailbox_plugin_grants.granted_scopes [∩ plugin_account_links.delegated_scopes] ∩ content_policy).
// 通过时返回 nil；拒绝时返回应写给调用方的 Problem。
func (h *pluginHostHandler) authorizeMailboxScope(
	ctx context.Context,
	ident PluginIdentity,
	mailboxID int64,
	requiredScope string,
	minPolicy string,
) *problem.Problem {
	deny := func(p problem.Problem) *problem.Problem { return &p }
	fromErr := func(err error) *problem.Problem { return deny(pluginStoreErrorProblem(err)) }

	if h.deps.Store == nil {
		return deny(problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
	}

	// 1. Check approved_scopes on the plugin's OAuth token.
	if !slices.Contains(ident.ApprovedScopes, requiredScope) {
		return deny(problem.Forbidden("SCOPE_DENIED", "Forbidden", "plugin lacks approved scope: "+requiredScope))
	}

	gov := h.governance()
	if gov == nil {
		// Fail-closed: without a governance store the visibility, domain_scope and
		// consent checks cannot run, so no mailbox data may be served.
		return deny(problem.New(http.StatusServiceUnavailable, "GOVERNANCE_UNAVAILABLE", "Service Unavailable", "plugin governance is not configured"))
	}

	allowedDomain, err := gov.IsPluginAllowedForMailbox(ctx, ident.PluginID, mailboxID)
	if err != nil {
		return fromErr(err)
	}
	if !allowedDomain {
		return deny(problem.Forbidden("PLUGIN_DOMAIN_NOT_ALLOWED", "Forbidden", "plugin is not allowed for the mailbox domain"))
	}

	visible, err := gov.IsPluginVisibleToMailbox(ctx, ident.PluginID, mailboxID)
	if err != nil {
		return fromErr(err)
	}
	if !visible {
		return deny(problem.Forbidden("PLUGIN_NOT_VISIBLE", "Forbidden", "plugin is not visible to mailbox"))
	}

	accountLinking, delegatedScopes, err := gov.GetPluginAccountLinkingPolicy(ctx, ident.PluginID)
	if err != nil {
		return fromErr(err)
	}

	grant, hasGrant, err := gov.GetMailboxPluginGrant(ctx, ident.PluginID, mailboxID)
	if err != nil {
		return fromErr(err)
	}
	if hasGrant && grant.RevokedAt != nil {
		return deny(problem.Forbidden("PLUGIN_CONSENT_REVOKED", "Forbidden", "mailbox plugin consent has been revoked"))
	}

	if accountLinking {
		link, linkErr := h.deps.Store.GetActiveMailboxLink(ctx, ident.PluginID, mailboxID)
		if linkErr != nil {
			if errors.Is(linkErr, ErrPluginDelegationMissing) || errors.Is(linkErr, ErrPluginNotFound) {
				return deny(problem.Forbidden("DELEGATION_REQUIRED", "Forbidden", "no active mailbox delegation for plugin"))
			}
			return fromErr(linkErr)
		}
		if link.RevokedAt != nil {
			return deny(problem.Forbidden("DELEGATION_REVOKED", "Forbidden", "mailbox delegation has been revoked"))
		}
		if !slices.Contains(link.DelegatedScopes, requiredScope) {
			return deny(problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not delegate scope: "+requiredScope))
		}
		if !hasGrant || !grant.AddedToWorkspace {
			return deny(problem.Forbidden("PLUGIN_CONSENT_REQUIRED", "Forbidden", "mailbox plugin consent required"))
		}
		if !slices.Contains(grant.GrantedScopes, requiredScope) {
			return deny(problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not grant scope: "+requiredScope))
		}
		return h.contentPolicyProblem(ctx, ident.PluginID, link.ContentPolicy, minPolicy)
	}

	// account_linking: false
	if len(delegatedScopes) > 0 {
		if !hasGrant || !grant.AddedToWorkspace {
			return deny(problem.Forbidden("PLUGIN_CONSENT_REQUIRED", "Forbidden", "mailbox plugin consent required"))
		}
		if !slices.Contains(grant.GrantedScopes, requiredScope) {
			return deny(problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not grant scope: "+requiredScope))
		}
	}
	return h.contentPolicyProblem(ctx, ident.PluginID, "", minPolicy)
}

// contentPolicyProblem 复核有效 content_policy（插件配置与链接策略取更严者）；满足时返回 nil。
func (h *pluginHostHandler) contentPolicyProblem(ctx context.Context, pluginID, linkPolicy, minPolicy string) *problem.Problem {
	effectivePolicy := linkPolicy
	if cfg, cfgErr := h.deps.Store.GetPluginConfig(ctx, pluginID); cfgErr == nil {
		effectivePolicy = stricterContentPolicy(cfg.ContentPolicy, linkPolicy)
	}
	if effectivePolicy == "" {
		effectivePolicy = ContentPolicyNotifyOnly
	}
	if contentPolicyRank(effectivePolicy) < contentPolicyRank(minPolicy) {
		p := problem.Forbidden("CONTENT_POLICY_DENIED", "Forbidden",
			"content_policy "+effectivePolicy+" does not permit "+minPolicy+" operation")
		return &p
	}
	return nil
}

// pluginStoreErrorProblem 把存储层错误映射为 Problem（writePluginStoreError 与分发器共用）。
func pluginStoreErrorProblem(err error) problem.Problem {
	switch {
	case errors.Is(err, ErrPluginUnauthorized):
		return problem.Unauthorized("UNAUTHORIZED", "Unauthorized", err.Error())
	case errors.Is(err, ErrPluginDelegationMissing), errors.Is(err, ErrPluginChallengeOwner):
		return problem.Forbidden("FORBIDDEN", "Forbidden", err.Error())
	case errors.Is(err, ErrPluginNotFound):
		return problem.NotFound("NOT_FOUND", "Not Found", err.Error())
	case errors.Is(err, ErrPluginInvalidToken), errors.Is(err, ErrPluginChallengeExpired):
		return problem.BadRequest("INVALID_TOKEN", "Bad Request", err.Error())
	case errors.Is(err, ErrPluginConflict):
		return problem.Conflict("CONFLICT", "Conflict", err.Error())
	case errors.Is(err, plugin.ErrKVQuotaExceeded):
		return problem.New(http.StatusRequestEntityTooLarge, "KV_QUOTA_EXCEEDED", "Payload Too Large", err.Error())
	default:
		return problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error())
	}
}
