package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

const audience = "http://localhost:8080"

// trialScopes are the scopes of the app, the policy's among them: a person has every one (z0 checks a token that holds a name of the catalogue).
var trialScopes = sync.OnceValues(func() ([]string, error) { return z0.Scopes(schema.All) })

// trialVerify is a TRIAL login: the bearer token is the user, alice or bob, both persons, or alice-agent, an AI agent that acts for alice
// (its writes are alice's, through the agent). The rows that let alice change the policy match her agent too, so its token is bound here: it
// holds the scopes of the customers, the orders and the products, and none of the policy. The login believes whatever the caller writes. A
// token serves the API and its MCP server (/mcp).
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience, audience + "/mcp"}}
	switch token {
	case "alice", "bob":
	case "alice-agent":
		p.Actor, p.Via, p.Kind = "alice", token, z0.KindAgent
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	scopes, err := trialScopes()
	if err != nil {
		return z0.Principal{}, err
	}
	for _, s := range scopes {
		resource, _, _ := strings.Cut(s, ":")
		if p.Kind == z0.KindPerson || slices.Contains([]string{"customers", "orders", "products"}, resource) {
			p.Scopes = append(p.Scopes, s)
		}
	}
	return p, nil
}

// trialLogin is the trial login of ORDERS_DEV_LOGIN: it refuses to start unless the app listens on this machine only (Z0_LISTEN, empty is
// localhost:8080), and it refuses every request that is not from this machine or that carries a forwarding header.
func trialLogin(listen string) ([]z0.Option, error) {
	if listen != "" {
		host, _, err := net.SplitHostPort(listen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return nil, fmt.Errorf("ORDERS_DEV_LOGIN signs in anyone who names alice or bob: Z0_LISTEN=%q is not a loopback address; unset the variable or listen on 127.0.0.1", listen)
		}
	}
	return []z0.Option{z0.WithAuth(audience, trialVerify, "https://idp.invalid"), z0.WithMiddleware(thisMachineOnly)}, nil
}

var errNotHere = errors.New("the trial login serves only a caller on this machine, direct")

// thisMachineOnly refuses a caller that is not on this machine and any request that carries a forwarding header: behind a reverse proxy on the
// same host every caller would look local. A proxy or a tunnel that adds none of these headers is not seen, and whoever reaches it signs in as
// alice: never put one in front of the trial login.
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
