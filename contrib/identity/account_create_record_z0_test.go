// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// stamped is the system columns of a user.
func stamped(t *testing.T, r *tokRig, email string) (by, kind, via *string) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT created_by, created_kind, created_via FROM users WHERE email = $1`, email).Scan(&by, &kind, &via); err != nil {
		t.Fatal(err)
	}
	return by, kind, via
}

func isNull(t *testing.T, what string, p *string) {
	t.Helper()
	if p != nil {
		t.Errorf("%s: %q, want NULL", what, *p)
	}
}

func is(t *testing.T, what string, p *string, want string) {
	t.Helper()
	if p == nil || *p != want {
		t.Errorf("%s: %v, want %q", what, p, want)
	}
}

// The module's own inserts of users say who made them: a signup the person itself, CreateUser the principal of its context (NULL with
// none), the CLI's AddUser nobody. A row on created_kind then matches a signed-up user.
func TestAccountCreateRecord(t *testing.T) {
	t.Parallel()
	signedUp := `{"key":"signed-up","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"created_kind","eq":"person"}]},"then":{"effect":"allow"}}`
	mk := `{"key":"mk","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"name","eq":"mk:bob@example.com"}]},"then":{"effect":"allow"}}`
	r := newAppRig(t, nil, nil, seedOf(tableOf("user", "", signedUp, personPatchesUser), keyTable, tableOf("note", "", mk)))
	makers.Store("mk:bob@example.com", r.m) // a create of "mk:<address>" makes that user from the request's context (Note's Hook)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")

	by, kind, via := stamped(t, r, "ann@example.com")
	is(t, "signup created_by", by, id)
	is(t, "signup created_kind", kind, "person")
	isNull(t, "signup created_via", via)
	if c, out, _ := r.do(t, "GET", "/users/"+id, acc, ""); c != 200 {
		t.Errorf("a row created_kind eq person must match a signed-up user: %d %v", c, out)
	}

	if c, out, _ := r.do(t, "POST", "/notes", acc, `{"name":"mk:bob@example.com"}`); c != 201 {
		t.Fatal(c, out)
	}
	by, kind, via = stamped(t, r, "bob@example.com")
	is(t, "CreateUser with a principal: created_by", by, id)
	is(t, "CreateUser with a principal: created_kind", kind, "person")
	isNull(t, "CreateUser with a principal: created_via", via)

	r.m.NoEvents() // a context that is no app's cannot leave the event of the create (TestCreateUserEvent)
	if _, err := r.m.CreateUser(context.Background(), "cy@example.com", false); err != nil {
		t.Fatal(err)
	}
	by, kind, via = stamped(t, r, "cy@example.com")
	isNull(t, "CreateUser with none: created_by", by)
	isNull(t, "CreateUser with none: created_kind", kind)
	isNull(t, "CreateUser with none: created_via", via)

	if _, err := identity.AddUser(context.Background(), r.pool, "dee@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	by, kind, via = stamped(t, r, "dee@example.com")
	isNull(t, "AddUser: created_by", by)
	isNull(t, "AddUser: created_kind", kind)
	isNull(t, "AddUser: created_via", via)
}
