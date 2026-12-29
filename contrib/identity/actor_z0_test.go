// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// The writes of the module run the way core's run: a request that was authenticated carries its actor as z0.actor, for a trigger or a row-level
// security policy of the app; the public routes carry none, since nobody is signed in yet.
func TestIdentityWriteCarriesActor(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds triggers
	r := newTokRig(t)
	ctx := context.Background()
	if _, err := platformtest.Migrator(t, r.pool).Exec(ctx, `CREATE TABLE zz_actor (tbl text, actor text);
		CREATE FUNCTION zz_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO zz_actor VALUES (TG_TABLE_NAME, nullif(current_setting('z0.actor', true), '')); RETURN NULL; END $$;
		CREATE TRIGGER zz_users AFTER INSERT OR UPDATE ON users FOR EACH ROW EXECUTE FUNCTION zz_note();
		CREATE TRIGGER zz_password AFTER INSERT OR UPDATE ON password FOR EACH ROW EXECUTE FUNCTION zz_note()`); err != nil {
		t.Fatal(err)
	}
	counts := func(tbl, actor string) (withActor, all int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE actor = $2), count(*) FROM zz_actor WHERE tbl = $1`, tbl, actor).Scan(&withActor, &all); err != nil {
			t.Fatal(err)
		}
		return withActor, all
	}

	// a sign-up is a public route, and a write of the person it makes: the engine carries the new user as the actor of the users row and the password
	if c, b, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"new@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	fresh := r.userID(t, "new@example.com")
	for _, tbl := range []string{"users", "password"} {
		name := tbl[strings.LastIndex(tbl, ".")+1:]
		if n, all := counts(name, fresh); all == 0 || n != all {
			t.Errorf("a sign-up: %d of %d rows of %s carry the new user %s", n, all, tbl, fresh)
		}
	}

	id, tk := r.user(t, "ann@example.com")
	if _, err := platformtest.Migrator(t, r.pool).Exec(ctx, `TRUNCATE zz_actor`); err != nil {
		t.Fatal(err)
	}
	// a password change is a Bearer route: its writes carry the user
	if c, b, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"new":"a brand new password"}`); c != 204 {
		t.Fatal(c, b)
	}
	if n, all := counts("password", id); n == 0 || n != all {
		t.Errorf("the password rows of a Bearer write: %d of %d carry the user %s", n, all, id)
	}
}

// The three overrides of the account a person asks for pass z0.AsHandlerFor (the module, for this person), so each write they leave
// carries the person as z0.actor; a switch of any one to z0.AsHandler (no actor) fails the row it names. (The account page's end of a session,
// POST /account/end, runs the engine's delete of `session` the same way and has its own browser rig.)
func TestTheOverridesOfTheAccountCarryTheirActor(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds triggers
	r := newTokRig(t)
	ctx := context.Background()
	if _, err := platformtest.Migrator(t, r.pool).Exec(ctx, `CREATE TABLE zz_actor (tbl text, actor text);
		CREATE FUNCTION zz_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO zz_actor VALUES (TG_TABLE_NAME, nullif(current_setting('z0.actor', true), '')); RETURN NULL; END $$;
		CREATE TRIGGER zz_password AFTER INSERT OR UPDATE ON password FOR EACH ROW EXECUTE FUNCTION zz_note();
		CREATE TRIGGER zz_otp AFTER INSERT ON otp FOR EACH ROW EXECUTE FUNCTION zz_note();
		CREATE TRIGGER zz_token AFTER UPDATE ON token FOR EACH ROW EXECUTE FUNCTION zz_note()`); err != nil {
		t.Fatal(err)
	}
	id, first := r.user(t, "ann@example.com")
	c, second, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`)
	if c != 200 {
		t.Fatal(c, second)
	}
	for _, tc := range []struct{ action, table, token, body string }{
		{"request_email_change", "otp", s(first, "access_token"), `{"email":"new@example.com"}`},
		{"end_other_sessions", "token", s(second, "access_token"), `{}`}, // ends the first login
		{"change_password", "password", s(second, "access_token"), `{"new":"a brand new password"}`},
	} {
		if _, err := platformtest.Migrator(t, r.pool).Exec(ctx, `TRUNCATE zz_actor`); err != nil {
			t.Fatal(err)
		}
		if c, out, _ := r.do(t, "POST", poPath(id, tc.action), tc.token, tc.body); c/100 != 2 {
			t.Fatalf("%s: %d %v", tc.action, c, out)
		}
		var n, all int
		if err := r.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE actor = $2), count(*) FROM zz_actor WHERE tbl = $1`, tc.table, id).Scan(&n, &all); err != nil {
			t.Fatal(err)
		}
		if all == 0 || n != all {
			t.Errorf("%s: %d of %d rows of %s carry the user %s as z0.actor", tc.action, n, all, tc.table, id)
		}
	}
}
