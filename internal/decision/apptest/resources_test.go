// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const aud = "https://policy.test"

var allScopes = []string{
	"decisions:read", "decisions:create", "decisions:update", "decision_versions:read", "decision_versions:create", "decision_versions:update",
	"decision_approvals:read", "decision_approvals:create", "decision_approvals:delete",
}

// verify: ann is a person who holds every scope; bot an agent that holds every scope; viaann is ann with the agent bot behind the token;
// noscope a person with no scope; svc a service.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: allScopes, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cal": // three persons
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "noscope":
		p.Scopes = nil
	case "svc":
		p.Kind = z0.KindService
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

func send(t *testing.T, tok, method, url, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	r, _ := http.NewRequest(method, url, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// resetCatalogue forgets the catalogue the process registered: for a test of a process that has none.
func resetCatalogue() {
	runningMu.Lock()
	running = nil
	runningMu.Unlock()
}

func TestDocumentOneCatalogueForAProcess(t *testing.T) {
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	one, two := []z0.Interface{Order{}}, []z0.Interface{Order{}, Tag{}}
	if _, _, err := decisions(one); err != nil {
		t.Fatal(err)
	}
	if _, _, err := decisions(one); err != nil {
		t.Fatalf("the same schemas are the same catalogue: %v", err)
	}
	if _, _, err := decisions(two); err == nil {
		t.Fatal("another app's schemas replaced the catalogue the first is checked against")
	}
}

func TestDocumentTheCatalogueIsTheAppsNotAGlobal(t *testing.T) {
	cat, err := appOf([]z0.Interface{Order{}, Tag{}})
	if err != nil {
		t.Fatal(err)
	}
	o := cat.Resources["order"]
	if !o.Writers || cat.Resources["tag"].Writers || o.Fields["status"].Enum[1] != "paid" || o.Fields["created_by"].Kind != "string" || o.Fields["price"].Scale != 2 {
		t.Fatalf("%+v", o)
	}
	for _, a := range []string{"read", "create", "pay", "update"} {
		if !slices.Contains(o.Actions, a) {
			t.Fatalf("no action %s in %v", a, o.Actions)
		}
	}
}
