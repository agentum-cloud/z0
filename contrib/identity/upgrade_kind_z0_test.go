// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The upgrade of docs/identity.md "Upgrading from v0.3.0", step by step: a database as the old release left it is refused at New; the
// migration file applied makes New work; the key minted before reads as unknown and never approves; a key minted again says its kind,
// the old one is deleted and then refused.
func TestTheDocumentedUpgradeOfTheKeyKind(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "up@example.com")
	acc := s(tk, "access_token")
	old := r.mint(t, acc, mintBodyOf("agent"), 201)
	// the database of the release before the kind: no column (and none of the later ones)
	previousRelease(t, r.pool)
	if _, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource}); err == nil || !strings.Contains(err.Error(), "identity.Migrations()") {
		t.Fatalf("New on the old database: %v", err)
	}
	// step 1: apply the files, in order
	for _, f := range []string{"20261202000000_identity_key_kind.sql", "20261203000000_identity_token_principal.sql", "20261203000001_identity_token_validate.sql", "20261203000002_identity_token_expires_index.sql"} {
		sql, err := fs.ReadFile(identity.Migrations(), f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.pool.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource})
	if err != nil {
		t.Fatalf("New after the migration: %v", err)
	}
	m.Close()
	// step 2: the old key is unknown and does not approve
	if p, err := r.m.Verify(ctx, s(old, "key")); err != nil || p.Kind != z0.KindUnknown {
		t.Fatalf("old key: %+v %v", p, err)
	}
	if c, _, _ := r.do(t, "POST", "/notes", s(old, "key"), `{"name":"approve-old"}`); c != 403 {
		t.Errorf("an old key approves: %d", c)
	}
	// step 3: mint again with a login and its kind, delete the old one
	again := r.mint(t, acc, mintBodyOf("agent"), 201)
	if p, err := r.m.Verify(ctx, s(again, "key")); err != nil || p.Kind != z0.KindAgent {
		t.Fatalf("new key: %+v %v", p, err)
	}
	_, _, h := r.do(t, "GET", "/api_keys/"+s(old, "id"), acc, "")
	if c, _, _ := r.do(t, "DELETE", "/api_keys/"+s(old, "id"), acc, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete the old key: %d", c)
	}
	if _, err := r.m.Verify(ctx, s(old, "key")); err == nil {
		t.Error("the deleted key is still accepted")
	}
}

// The mint asks the kind of the principal as well as the kind of the token: an access token that an app's own wrapper lowered to an
// agent makes no key.
func TestALoweredLoginMintsNoKey(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "low@example.com")
	acc := s(tk, "access_token")
	r.kind.Store(z0.KindAgent)
	r.mint(t, acc, mintBodyOf("agent"), 403)
	r.kind.Store(z0.KindPerson)
	r.mint(t, acc, mintBodyOf("agent"), 201)
}
