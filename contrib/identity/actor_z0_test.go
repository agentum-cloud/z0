// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"
)

// The writes of the module run the way core's run: a request that was authenticated carries its actor as z0.actor, for a trigger or a row-level
// security policy of the app; the public routes carry none, since nobody is signed in yet.
func TestIdentityWriteCarriesActor(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	if _, err := r.pool.Exec(ctx, `CREATE TABLE zz_actor (tbl text, actor text);
		CREATE FUNCTION zz_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO zz_actor VALUES (TG_TABLE_NAME, nullif(current_setting('z0.actor', true), '')); RETURN NULL; END $$;
		CREATE TRIGGER zz_users AFTER INSERT OR UPDATE ON users FOR EACH ROW EXECUTE FUNCTION zz_note();
		CREATE TRIGGER zz_password AFTER INSERT OR UPDATE ON identity.password FOR EACH ROW EXECUTE FUNCTION zz_note()`); err != nil {
		t.Fatal(err)
	}
	counts := func(tbl, actor string) (withActor, all int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE actor = $2), count(*) FROM zz_actor WHERE tbl = $1`, tbl, actor).Scan(&withActor, &all); err != nil {
			t.Fatal(err)
		}
		return withActor, all
	}

	// a sign-up is a public route: it writes users and the password with no actor
	if c, b, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"new@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	if _, all := counts("users", ""); all == 0 || all != countNull(t, r, "users") {
		t.Errorf("a public route: %d rows of users, %d with no actor", all, countNull(t, r, "users"))
	}

	id, tk := r.user(t, "ann@example.com")
	if _, err := r.pool.Exec(ctx, `TRUNCATE zz_actor`); err != nil {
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

func countNull(t *testing.T, r *tokRig, tbl string) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM zz_actor WHERE tbl = $1 AND actor IS NULL`, tbl).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
