// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func addArgs(extra ...string) []string {
	return append([]string{"client", "add", "--name", "Conformance", "--redirect", "https://app.example.com/cb", "--scope", "notes:read", "--confidential"}, extra...)
}

func countOf(t *testing.T, db *pgx.Conn, sql string, args ...any) (n int) {
	t.Helper()
	if err := db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNoPKCENeedsReason(t *testing.T) {
	db, url := cmdDB(t)
	env := map[string]string{"DATABASE_URL": url}
	if code, _, errs := runCmd(addArgs("--no-pkce"), "", env); code != 1 || !strings.Contains(errs, "--reason") {
		t.Fatalf("without a reason: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients`); n != 0 {
		t.Fatalf("a client was written without a reason: %d", n)
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log`); n != 0 {
		t.Fatalf("%d log rows", n)
	}
	code, out, errs := runCmd(addArgs("--no-pkce", "--reason", "interop suite"), "", env)
	if code != 0 {
		t.Fatalf("with a reason: %d %q %q", code, out, errs)
	}
	id := strings.Fields(out)[2]
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND NOT pkce_required`, id); n != 1 {
		t.Errorf("%d clients with PKCE off", n)
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log WHERE action = 'identity.client.no_pkce' AND key = $1 AND reason = 'interop suite' AND actor = 'operator'`, id); n != 1 {
		t.Errorf("%d log rows naming the client and the reason", n)
	}
	// PKCE on again needs no reason and leaves no row
	if code, _, errs := runCmd([]string{"client", "set", "--id", id, "--no-pkce=false"}, "", env); code != 0 {
		t.Fatalf("--no-pkce=false: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log`); n != 1 {
		t.Errorf("%d log rows after the change back", n)
	}
	// and turning it off again needs one
	if code, _, _ := runCmd([]string{"client", "set", "--id", id, "--no-pkce=true"}, "", env); code != 1 {
		t.Errorf("--no-pkce=true without a reason: %d", code)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND pkce_required`, id); n != 1 {
		t.Error("the refused change was written")
	}
}

// A public client (auth method none) has no secret to stand in for a challenge: PKCE is never stored off for it, by add or by set.
func TestNoPKCEIsRefusedForAPublicClient(t *testing.T) {
	db, url := cmdDB(t)
	env := map[string]string{"DATABASE_URL": url}
	public := []string{"client", "add", "--name", "Pub", "--redirect", "https://app.example.com/cb", "--scope", "notes:read"}
	code, _, errs := runCmd(append(public, "--no-pkce", "--reason", "R"), "", env)
	if code != 1 || !strings.Contains(errs, "public") || !strings.Contains(errs, "--confidential") {
		t.Fatalf("add: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients`); n != 0 {
		t.Errorf("%d clients written", n)
	}
	_, out, _ := runCmd(public, "", env) // a public client with PKCE on is fine
	id := strings.Fields(out)[2]
	code, _, errs = runCmd([]string{"client", "set", "--id", id, "--no-pkce=true", "--reason", "R"}, "", env)
	if code != 1 || !strings.Contains(errs, "public") {
		t.Errorf("set: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND pkce_required`, id); n != 1 {
		t.Error("the PKCE flag of a public client changed")
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log`); n != 0 {
		t.Errorf("%d log rows for a refusal", n)
	}
	// the other changes and PKCE on stay possible
	if code, _, errs := runCmd([]string{"client", "set", "--id", id, "--trusted=true", "--no-pkce=false"}, "", env); code != 0 {
		t.Errorf("trusted and PKCE on: %d %q", code, errs)
	}
}

func TestSetNoPKCEStaticOnly(t *testing.T) {
	db, url := cmdDB(t)
	env := map[string]string{"DATABASE_URL": url}
	_, out, _ := runCmd(addArgs(), "", env)
	id := strings.Fields(out)[2]
	if _, err := db.Exec(context.Background(), `UPDATE oauth_clients SET source = 'api' WHERE client_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	code, _, errs := runCmd([]string{"client", "set", "--id", id, "--no-pkce=true", "--reason", "R"}, "", env)
	if code != 1 || !strings.Contains(errs, "static") {
		t.Errorf("an api client: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND pkce_required`, id); n != 1 {
		t.Error("the PKCE flag of an api client changed")
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log`); n != 0 {
		t.Errorf("%d log rows for a change that was refused", n)
	}
	// a command that names --no-pkce, either value, is refused WHOLE for an api client: its other values change nothing either
	if code, _, _ := runCmd([]string{"client", "set", "--id", id, "--trusted=true", "--no-pkce=false"}, "", env); code != 1 {
		t.Errorf("--trusted with --no-pkce=false on an api client: %d", code)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND NOT trusted`, id); n != 1 {
		t.Error("the refused command still set trusted")
	}
	// the other fields of an api client are still the operator's to set, in a command that does not name --no-pkce
	if code, _, errs := runCmd([]string{"client", "set", "--id", id, "--trusted=true"}, "", env); code != 0 {
		t.Errorf("trusted on an api client: %d %q", code, errs)
	}
	// a static one: off with a reason, on again with none
	if _, err := db.Exec(context.Background(), `UPDATE oauth_clients SET source = 'static' WHERE client_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runCmd([]string{"client", "set", "--id", id, "--no-pkce=true", "--reason", "R"}, "", env); code != 0 {
		t.Errorf("a static client: %d %q", code, errs)
	}
	if code, _, errs := runCmd([]string{"client", "set", "--id", id, "--no-pkce=false"}, "", env); code != 0 {
		t.Errorf("--no-pkce=false: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM z0_operator_log`); n != 1 {
		t.Errorf("%d log rows, want the one of the change to off", n)
	}
}

func TestNoPKCEWithoutSettingsTable(t *testing.T) {
	db, url := cmdDB(t)
	if _, err := db.Exec(context.Background(), `DROP TABLE z0_operator_log`); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"DATABASE_URL": url}
	code, _, errs := runCmd(addArgs("--no-pkce", "--reason", "R"), "", env)
	if code != 1 || !strings.Contains(errs, "z0_operator_log") {
		t.Errorf("add: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients`); n != 0 {
		t.Errorf("%d clients written without a trace", n)
	}
	_, out, _ := runCmd(addArgs(), "", env) // with PKCE on there is nothing to trace
	id := strings.Fields(out)[2]
	code, _, errs = runCmd([]string{"client", "set", "--id", id, "--no-pkce=true", "--reason", "R"}, "", env)
	if code != 1 || !strings.Contains(errs, "z0_operator_log") {
		t.Errorf("set: %d %q", code, errs)
	}
	if n := countOf(t, db, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND pkce_required`, id); n != 1 {
		t.Error("the PKCE flag changed with no trace")
	}
}
