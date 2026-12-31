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

// allScopes is every scope name of the schemas of this package's apps and of core's decision resources: z0 checks the scopes of a token that
// holds one name of the catalogue (docs/policy-reference.md, "Scopes"), so "holds every scope" is the whole catalogue, not a few names.
var allScopes = catalogueScopes(
	[]z0.Interface{Refund{}, RefundApproval{}, IndexedApproval{}},
	[]z0.Interface{Note{}, Seat{}},
	[]z0.Interface{Sale{}, Bin{}, Pinbox{}},
	[]z0.Interface{S3Bucket{}, HTTPLog{}, APIKey{}},
	[]z0.Interface{Folder{}, Team{}, TeamLink{}, Share{}, Paper{}},
)

func catalogueScopes(groups ...[]z0.Interface) []string {
	var out []string
	for _, g := range groups {
		names, err := scopesOf(g)
		if err != nil {
			panic(err)
		}
		out = append(out, names...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// verify: ann is a person who holds every scope; bot an agent that holds every scope; viaann is ann with the agent bot behind the token;
// noscope a person with no scope; svc a service.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: allScopes, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cal": // three persons
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "bobviabot", "annviabot", "bobviaann": // a person through an agent: actor, then the agent
		p.Actor, p.Via = tok[:3], tok[6:]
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
	t.Parallel()
	cat, err := appOf([]z0.Interface{Order{}, Tag{}})
	if err != nil {
		t.Fatal(err)
	}
	o := cat.Resources["order"]
	if st, _ := o.Field("status"); !o.Writers || cat.Resources["tag"].Writers || st.Enum[1] != "paid" || field(o, "created_by").Kind != "string" || field(o, "price").Scale != 2 {
		t.Fatalf("%+v", o)
	}
	for _, a := range []string{"get", "list", "create", "pay", "update"} {
		if !slices.Contains(o.ActionVocab(), a) {
			t.Fatalf("no action %s in %v", a, o.ActionVocab())
		}
	}
}
