// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/pgtest"
)

// The writes of the start have no client that waits, so a first run that outlasts a request's two seconds and then loses to another replica
// (40001) is run again, not answered "took longer than the server allows". The first insert of the declaration sleeps 2.2 s and fails with
// 40001; the start must end running.
func TestTheDeclarationOfTheStartIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	schemas := []Interface{DoNote{}, DoLine{}}
	url := scratchWithDDL(t, schemas)
	exec(t, url,
		`CREATE SEQUENCE slow_start`,
		`CREATE FUNCTION slow_start() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_start') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_start BEFORE INSERT ON decisions FOR EACH ROW EXECUTE FUNCTION slow_start()`)
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatalf("the start after one slow 40001: %v", err)
	}
	a.Close()
}

// `<app> init --owner` runs the same declaration outside any start, and has the budget of the start too: its first insert sleeps 2.2 s and
// fails with 40001, the declaration is run again, and the command ends 0.
func TestInitOwnerIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	u := initDB(t)
	exec(t, u,
		`CREATE SEQUENCE slow_init`,
		`CREATE FUNCTION slow_init() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_init') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_init BEFORE INSERT ON decisions FOR EACH ROW EXECUTE FUNCTION slow_init()`)
	if code, out, errs := initRun(t, u, nil, "--owner", "idp|alice-7"); code != 0 || !strings.Contains(out, "declared") {
		t.Fatalf("init after one slow 40001: %d %q %q", code, out, errs)
	}
}

// The stamp of the settings' redacted marks is written at the start too, and has the budget of the start: its first write sleeps 2.2 s and
// fails with 40001 (another replica stamped the row), the stamp is run again, and the start ends running.
func TestTheStampOfRedactedIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	open := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true}
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true, Redacted: true}
	schemas := []Interface{HidOvr{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), plugSettingsResource("hid_ovrs"))...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	release := func(d AnySetting) (*App, error) {
		return New(schemas, append(allowAllSeed(schemas), WithPool(pool), plugSettingsResource("hid_ovrs"), plugSettings(d))...)
	}
	a, err := release(open)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"t.net.hosts","value":"\"a\"","redacted":false}`, "")
	ts.Close()
	a.Close()
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	exec(t, u,
		`CREATE SEQUENCE slow_stamp`,
		`CREATE FUNCTION slow_stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_stamp') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_stamp BEFORE UPDATE ON hid_ovrs FOR EACH ROW EXECUTE FUNCTION slow_stamp()`)
	a, err = release(hidden) // the key is Redacted now: the stamp of the open row is written
	if err != nil {
		t.Fatalf("the start after one slow 40001 of the stamp: %v", err)
	}
	a.Close()
}
