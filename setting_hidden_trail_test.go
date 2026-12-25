// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The audit row of a write keeps no value of a field the WRITER's own mask hides on the record (N2 of 18.28): the mask that
// WithSettingsResource puts on a row stamped open whose key is Redacted reaches the announcement the audit trigger reads (z0.write), end to
// end. Here the rule is open to everyone and has no `fields` row, so the table's side names nothing: only the writer's mask can name
// "value", and an engine that drops it (hiddenOf) announces `hidden:[]` for the Redacted key.
func TestTheWritersMaskReachesTheAuditAnnouncement(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
	open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	stamped := &Setting[string]{Key: "t.net.stamp", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	schemas := []Interface{HidOvr{}}
	opts := append(allowAllSeed(schemas), plugSettingsResource("hid_ovrs"), plugSettings(hidden, open, stamped))
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	exec(t, u, `CREATE TABLE seen (n serial PRIMARY KEY, k text, v text);
		CREATE FUNCTION see() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO seen (k, v) VALUES (NEW.key, coalesce(current_setting('z0.write', true), '')); RETURN NULL; END $$;
		CREATE TRIGGER see AFTER INSERT ON hid_ovrs FOR EACH ROW EXECUTE FUNCTION see()`)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	for _, key := range []string{"t.net.hosts", "t.net.port"} { // each row stamped open, as an older release of a rolling deploy writes it
		if c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"`+key+`","value":"\"b\"","redacted":false}`, ""); c != 201 {
			t.Fatalf("create %s: %d %s", key, c, b)
		}
	}
	// G4 M2: a row stamped redacted (the default) keeps no value in the trail either, whatever its key's declaration: the mask of the rule
	// shows it to the writer the rows spare, so only the stamp can name it
	if c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"t.net.stamp","value":"\"b\""}`, ""); c != 201 {
		t.Fatalf("create the stamped row: %d %s", c, b)
	}
	rows, err := pool.Query(context.Background(), `SELECT k, v FROM seen ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		var w struct{ Hidden []string }
		if err := json.Unmarshal([]byte(v), &w); err != nil {
			t.Fatalf("the announcement of %s is %q: %v", k, v, err)
		}
		got[k] = w.Hidden
	}
	if !slices.Equal(got["t.net.hosts"], []string{"value"}) || len(got["t.net.port"]) != 0 || !slices.Equal(got["t.net.stamp"], []string{"value"}) || len(got) != 3 {
		t.Errorf("hidden names announced: %v; want value for the Redacted key and the row stamped redacted, none for the open one", got)
	}
}
