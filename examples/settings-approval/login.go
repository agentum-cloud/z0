package main

import (
	"context"

	"github.com/agentum-cloud/z0"
)

const audience = "http://localhost:8080"

// trialVerify is a TRIAL login for the demonstration and the test: the bearer token names the caller. It believes whatever the caller writes:
// a real application puts its own login here (z0.WithAuth). alice and bob are the owners (Z0_OWNER), who may say who may do what, and read and change settings; carol is the one actor
// the table's `hide` row spares, so she alone reads and writes a Redacted value (the scopes do not say it: a row does); viewer is a person
// who only reads; bot is an AI agent that reads and asks for approvals (the rows let no agent vote).
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience, audience + "/mcp"},
		Scopes: []string{"settings:read", "settings:list", "settings:create", "settings:update", "settings:patch", "settings:delete", "settings:restore",
			"approval_requests:read", "approval_requests:list", "approval_requests:create", "approval_requests:cancel", "approvals:read", "approvals:list", "approvals:create", "approvals:delete"}, Claims: map[string]any{"token_kind": "access"}} // the kind of a person's login: the rows of the policy count only such a token as acting for themselves ($request.token)
	switch token {
	case "alice", "bob":
		p.Scopes = append(p.Scopes, "decisions:read", "decisions:list", "decisions:create", "decisions:activate", "decision_versions:read", "decision_versions:list", "decision_versions:create")
	case "carol":
	case "viewer":
		p.Scopes = []string{"settings:read", "settings:list", "approval_requests:read", "approval_requests:list", "approvals:read", "approvals:list"}
	case "bot":
		p.Kind = z0.KindAgent
	case "viabot": // alice acting through the agent bot
		p.Actor, p.Via = "alice", "bot"
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}
