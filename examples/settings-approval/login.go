package main

import (
	"context"

	"github.com/agentum-cloud/z0"
)

const audience = "http://localhost:8080"

// trialVerify is a TRIAL login for the demonstration and the test: the bearer token names the caller. It believes whatever the caller writes:
// a real application puts its own login here (z0.WithAuth). alice and bob are persons who read and change settings; carol is the one actor
// the table's `reveal` row names, so she alone reads and writes a Redacted value (the scopes do not say it: a row does); viewer is a person
// who only reads; bot is an AI agent that reads and asks for approvals (the rows let no agent vote).
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience, audience + "/mcp"},
		Scopes: []string{"settings:read", "settings:list", "settings:create", "settings:update", "settings:patch", "settings:delete", "settings:restore",
			"approval_requests:read", "approval_requests:list", "approval_requests:create", "approval_requests:cancel", "approvals:read", "approvals:list", "approvals:create", "approvals:delete"}, Claims: map[string]any{"token_kind": "access"}} // the kind of a person's login: the rows of the policy count only such a token as acting for themselves ($request.token)
	switch token {
	case "alice", "bob":
	case "carol":
		p.Scopes = append(p.Scopes, "settings:reveal")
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
