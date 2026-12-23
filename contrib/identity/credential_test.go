// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"testing"

	"github.com/agentum-cloud/z0"
)

// PK-13 (the check alone): credCheck passes a person's own access token, of a live and fresh login, on the person's own record, with mfa when a
// factor is on; each clause refuses alone, every other clause met (the controls of Passkey.lean: rows_only_admits_client, tok_not_in_db_refused,
// create_for_other_refused and cross_user_delete_refused, fresh_only_admits_pre_mfa).
func TestTheCredentialCheckHoldsEachCondition(t *testing.T) {
	t.Parallel()
	const ann, bob = "8f4c4a4e-6c0a-4d38-9a8e-2b7e4e0a1c01", "8f4c4a4e-6c0a-4d38-9a8e-2b7e4e0a1c02"
	person := z0.Principal{Actor: ann, Kind: z0.KindPerson, Claims: map[string]any{"token_kind": "access", "client_id": ""}}
	good := credWrite{p: person, owner: ann, live: true, fresh: true, mfa: true, factorOn: true}
	if err := credCheck(good); err != nil {
		t.Fatalf("the person's own fresh login of two factors: %v", err)
	}
	if err := credCheck(credWrite{p: person, owner: ann, live: true, fresh: true}); err != nil {
		t.Errorf("no factor on, a login of one: %v", err)
	}
	with := func(f func(*credWrite)) credWrite {
		c := good
		c.p.Claims = map[string]any{"token_kind": "access", "client_id": ""}
		f(&c)
		return c
	}
	for name, c := range map[string]struct {
		w    credWrite
		want error
	}{
		"a client's token": {with(func(c *credWrite) { c.p.Claims["client_id"] = "app1" }), errNotOwnLogin},
		"a key":            {with(func(c *credWrite) { c.p.Claims["token_kind"] = "key" }), errNotOwnLogin},
		"an agent":         {with(func(c *credWrite) { c.p.Kind = z0.KindAgent }), errNotOwnLogin},
		"a Via":            {with(func(c *credWrite) { c.p.Via = "key1" }), errNotOwnLogin},
		"no actor":         {with(func(c *credWrite) { c.p.Actor, c.owner = "", "" }), errNotOwnLogin},
		"another's row":    {with(func(c *credWrite) { c.owner = bob }), errNotOwner},
		"no login row":     {with(func(c *credWrite) { c.live = false }), errLoginGone},
		"a stale login":    {with(func(c *credWrite) { c.fresh = false }), errStaleLogin},
		"pre-factor login": {with(func(c *credWrite) { c.mfa = false }), errNeedsMFA},
	} {
		if err := credCheck(c.w); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// the owner is compared as an id, whatever its case
	if err := credCheck(with(func(c *credWrite) { c.owner = "8F4C4A4E-6C0A-4D38-9A8E-2B7E4E0A1C01" })); err != nil {
		t.Errorf("the owner in upper case: %v", err)
	}
}

// The relying party of the passkeys: the RP ID and the origins default to the address the module serves, and a party an authenticator would
// refuse (an origin of another site, http off localhost, a path, an RP ID with a port) is refused at New.
func TestThePasskeyPartyIsTheModulesAddress(t *testing.T) {
	t.Parallel()
	o := options{}
	if err := o.passkeyParty("https://id.example.com"); err != nil || o.rpID != "id.example.com" || len(o.origins) != 1 || o.origins[0] != "https://id.example.com" {
		t.Fatalf("the default: %v %q %v", err, o.rpID, o.origins)
	}
	ok := options{rpID: "example.com", origins: []string{"https://app.example.com", "https://example.com"}}
	if err := ok.passkeyParty("https://api.example.com"); err != nil {
		t.Errorf("an app below the RP ID: %v", err)
	}
	for name, bad := range map[string]options{
		"another site":    {rpID: "example.com", origins: []string{"https://example.net"}},
		"a suffix only":   {rpID: "example.com", origins: []string{"https://badexample.com"}},
		"http":            {rpID: "example.com", origins: []string{"http://app.example.com"}},
		"a path":          {rpID: "example.com", origins: []string{"https://app.example.com/x"}},
		"a port in RP ID": {rpID: "example.com:443"},
		"upper case":      {rpID: "Example.com"},
	} {
		if err := bad.passkeyParty("https://example.com"); err == nil {
			t.Errorf("%s: no refusal", name)
		}
	}
	local := options{}
	if err := local.passkeyParty("http://localhost:8080"); err != nil || local.rpID != "localhost" || local.origins[0] != "http://localhost:8080" {
		t.Errorf("localhost: %v %q %v", err, local.rpID, local.origins)
	}
}
