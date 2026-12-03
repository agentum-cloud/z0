package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// people are the persons of this trial: the lock-out test of the seed counts them (somebody present must be able to change the policy), and the
// trial login below signs them in as persons. A real application lists the people of its own login.
func people(context.Context) ([]lifecycle.Present, error) {
	return []lifecycle.Present{{Actor: "admin", Kind: z0.KindPerson}, {Actor: "mona", Kind: z0.KindPerson}}, nil
}

const audience = "http://localhost:8080"

// policyScopes are the scopes a person needs to change the policy; a login has every scope here.
var policyScopes = []string{"policy_versions:read", "policy_versions:create", "policy_versions:update", "policy_versions:check", "policy_versions:activate",
	"policy_versions:discard", "policy_head:read", "policy_approvals:read", "policy_approvals:create", "policy_activations:read"}

// trialVerify is a TRIAL login: the bearer token is the user, admin or mona, and both are persons. It believes whatever the caller writes.
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	switch token {
	case "admin", "mona":
		return z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience}, Scopes: policyScopes}, nil
	}
	return z0.Principal{}, z0.ErrInvalidToken
}

// trialLogin is the trial login of MEMBERSHIPS_DEV_LOGIN: it refuses to start unless the app listens on this machine only (Z0_LISTEN, empty is
// localhost:8080), and it refuses every request that is not from this machine or that a proxy forwarded.
func trialLogin(listen string) ([]z0.Option, error) {
	if listen != "" {
		host, _, err := net.SplitHostPort(listen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return nil, fmt.Errorf("MEMBERSHIPS_DEV_LOGIN signs in anyone who names admin or mona: Z0_LISTEN=%q is not a loopback address; unset the variable or listen on 127.0.0.1", listen)
		}
	}
	return []z0.Option{z0.WithAuth(audience, trialVerify, "https://idp.invalid"), z0.WithMiddleware(thisMachineOnly)}, nil
}

var errNotHere = errors.New("the trial login serves only a caller on this machine, direct")

// thisMachineOnly refuses a caller that is not on this machine and any request a proxy forwarded: behind a reverse proxy on the same host every
// caller would look local.
func thisMachineOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
			http.Error(w, errNotHere.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
