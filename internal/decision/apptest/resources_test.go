// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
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

// field is what a condition reads of the field name of r (the zero Field for none).
func field(r model.Resource, name string) condition.Field {
	for _, f := range decision.FieldsOf(r) {
		if f.Name == name {
			return f
		}
	}
	return condition.Field{}
}

func TestDocumentTheCatalogueIsTheAppsNotAGlobal(t *testing.T) {
	cat, err := appOf([]z0.Interface{Order{}, Tag{}})
	if err != nil {
		t.Fatal(err)
	}
	o := cat.Resources["order"]
	if st, _ := o.Field("status"); !o.Writers || cat.Resources["tag"].Writers || st.Enum[1] != "paid" || field(o, "created_by").Kind != "string" || field(o, "price").Scale != 2 {
		t.Fatalf("%+v", o)
	}
	for _, a := range []string{"read", "create", "pay", "update"} {
		if !slices.Contains(o.Actions(), a) {
			t.Fatalf("no action %s in %v", a, o.Actions())
		}
	}
}
