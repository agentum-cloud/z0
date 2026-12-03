package main

import (
	"context"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

const audience = "http://localhost:8080"

// people are the persons who may change the policy (the lock-out test of the seed counts them) and the PERSON kind of the trial login below.
func people(context.Context) ([]lifecycle.Present, error) {
	return []lifecycle.Present{{Actor: "alice", Kind: z0.KindPerson}, {Actor: "bob", Kind: z0.KindPerson}}, nil
}

// trialVerify is a TRIAL login for the demonstration and the test: the bearer token names the caller. It believes whatever the caller writes:
// a real application puts its own login here (z0.WithAuth). alice and bob are persons who read and change settings; carol is a person who may
// also reveal a Redacted value; viewer is a person who only reads; bot is an AI agent that reads and proposes.
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience, audience + "/mcp"},
		Scopes: []string{"settings:read", "settings:update", "policy_versions:read", "policy_head:read"}}
	switch token {
	case "alice", "bob":
	case "carol":
		p.Scopes = append(p.Scopes, "settings:reveal")
	case "viewer":
		p.Scopes = []string{"settings:read"}
	case "bot":
		p.Kind = z0.KindAgent
	case "viabot": // alice acting through the agent bot
		p.Actor, p.Via = "alice", "bot"
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}
