// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/pgtest"
)

// database is one with the tables of schemas and what sql does to it.
func database(t *testing.T, sql ...string) *pgxpool.Pool {
	t.Helper()
	pgtest.Own(t)
	ddl, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(ddl)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, s := range sql {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return pool
}

// starts is a start of the application of own with the trail of opts on pool.
func starts(t *testing.T, pool *pgxpool.Pool, opts ...audit.Option) error {
	t.Helper()
	a, err := z0.New(own, audit.Plugin(opts...), z0.WithPool(pool), z0.WithKeyEncryptionKey(kekA))
	if err == nil {
		a.Close()
	}
	return err
}

// functionOf is the statement of audit.SQL that makes the function, without the triggers.
func functionOf(sql string) string {
	f, _, _ := strings.Cut(sql, "\nCREATE OR REPLACE TRIGGER")
	return f
}

// Each thing that keeps a write out of the trail is named, one line for each resource, and nothing else is. A trail that is as audit.SQL prints it is whole.
func TestTheStartNamesWhatTheTrailLacks(t *testing.T) {
	t.Parallel()
	whole, err := audit.SQL(own)
	if err != nil {
		t.Fatal(err)
	}
	without, err := audit.SQL(own, "line")
	if err != nil {
		t.Fatal(err)
	}
	trigger := func(events, call string) string {
		return `CREATE OR REPLACE TRIGGER orders_audit AFTER ` + events + ` ON orders FOR EACH ROW EXECUTE FUNCTION ` + call
	}
	const every, ofOrder = "INSERT OR UPDATE OR DELETE", `z0_audit('order', '["title"]')`
	for name, c := range map[string]struct {
		sql   []string
		opts  []audit.Option
		wants []string
	}{
		"as it is printed":                 {sql: []string{whole}},
		"printed again":                    {sql: []string{whole, whole}},
		"on in every session":              {sql: []string{whole, `ALTER TABLE orders ENABLE ALWAYS TRIGGER orders_audit`}},
		"no trigger":                       {sql: []string{whole, `DROP TRIGGER orders_audit ON orders`}, wants: []string{`"order" has no trigger`}},
		"a trigger that is off":            {sql: []string{whole, `ALTER TABLE orders DISABLE TRIGGER orders_audit`}, wants: []string{`"order" has a trigger that is off`}},
		"a trigger of a replica":           {sql: []string{whole, `ALTER TABLE orders ENABLE REPLICA TRIGGER orders_audit`}, wants: []string{`"order" has a trigger that is off`}},
		"a trigger of other fields":        {sql: []string{whole, trigger(every, `z0_audit('order', '["name"]')`)}, wants: []string{`"order" has a trigger that was made for other fields`}},
		"a trigger of a field more":        {sql: []string{whole, trigger(every, `z0_audit('order', '["due","title"]')`)}}, // of a version beside this one: what this one has is written
		"a trigger of a field less":        {sql: []string{whole, trigger(every, `z0_audit('order', '[]')`)}, wants: []string{`"order" has a trigger that was made for other fields`}},
		"a trigger of a secret":            {sql: []string{whole, `CREATE OR REPLACE TRIGGER notes_audit AFTER ` + every + ` ON notes FOR EACH ROW EXECUTE FUNCTION z0_audit('note', '["body","memo","pin","status","title"]')`}, wants: []string{`"note" has a trigger that was made for other fields`}},
		"a trigger of another resource":    {sql: []string{whole, trigger(every, `z0_audit('note', '["title"]')`)}, wants: []string{`"order" has a trigger that was made for other fields`}},
		"a function that writes elsewhere": {sql: []string{whole, `CREATE SCHEMA old; CREATE TABLE old.audits (LIKE audits INCLUDING ALL)`, `ALTER FUNCTION z0_audit() SET search_path = pg_catalog, old, pg_temp`}, wants: []string{`the function z0_audit() of the database`}},
		"a function of another schema":     {sql: []string{whole, `CREATE SCHEMA old; CREATE TABLE old.audits (LIKE audits INCLUDING ALL)`, `SET LOCAL search_path = old, public; ` + functionOf(whole), trigger(every, `old.z0_audit('order', '["title"]')`)}, wants: []string{`"order" has a trigger that calls another function`}},
		"a trigger that sees no end":       {sql: []string{whole, trigger("INSERT OR UPDATE", ofOrder)}, wants: []string{`"order" has a trigger that does not run at every write`}},
		"a trigger of one column":          {sql: []string{whole, trigger("INSERT OR UPDATE OF title OR DELETE", ofOrder)}, wants: []string{`"order" has a trigger that does not run at every write`}},
		"a trigger with a condition":       {sql: []string{whole, `DROP TRIGGER orders_audit ON orders; CREATE TRIGGER orders_audit AFTER INSERT ON orders FOR EACH ROW WHEN (NEW.title = 'x') EXECUTE FUNCTION ` + ofOrder}, wants: []string{`"order" has a trigger that does not run at every write`}},
		"another function":                 {sql: []string{whole, `CREATE FUNCTION nothing() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`, trigger(every, `nothing('order', '["title"]')`)}, wants: []string{`"order" has a trigger that calls another function`}},
		"an older function":                {sql: []string{whole, `CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`}, wants: []string{`the function z0_audit() of the database`}},
		"an older function and no more":    {sql: []string{`CREATE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`}, wants: []string{`the function z0_audit() of the database`, `each of 5 resources has no trigger: "note", "order", "line", "decision", "flow"`}},
		"nothing was applied":              {wants: []string{`the database has no function z0_audit()`, `each of 5 resources has no trigger: "note", "order", "line", "decision", "flow"`}},
		"two of them":                      {sql: []string{whole, `DROP TRIGGER orders_audit ON orders; DROP TRIGGER flows_audit ON flows`}, wants: []string{`"order" has no trigger`, `"flow" has no trigger`}},
		"one that is left out":             {sql: []string{without}, wants: []string{`"line" has no trigger`}},
		"one left out on purpose":          {sql: []string{without}, opts: []audit.Option{audit.Of(own, "line")}},
		"one that is not in the list":      {sql: []string{without}, opts: []audit.Option{audit.Of(own[:2])}},
		"the list lacks what it says":      {sql: []string{without}, opts: []audit.Option{audit.Of(own)}, wants: []string{`"line" has no trigger`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := database(t, c.sql...)
			err := starts(t, pool, append(c.opts, audit.Required())...)
			if len(c.wants) == 0 {
				if err != nil {
					t.Errorf("a trail that is whole: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("the start is not refused, want %q", c.wants)
			}
			lines := strings.Split(err.Error(), "\n")
			if !strings.Contains(err.Error(), "audit.BusinessSQL") || len(lines) != len(c.wants)+1 || !strings.Contains(lines[len(lines)-1], "prints those of z0/schema") || strings.Contains(lines[len(lines)-1], "in main.go") != (c.opts == nil) {
				t.Errorf("%d lines, want one for each of %q and the way: %v", len(lines), c.wants, err)
			}
			for i, want := range c.wants {
				if i < len(lines) && !strings.Contains(lines[i], want) {
					t.Errorf("the line %q does not say %q", lines[i], want)
				}
			}
			if err := starts(t, pool, c.opts...); err != nil { // as it was called before there were options
				t.Errorf("without Required: %v", err)
			}
		})
	}
}

// Without Required a start warns and serves, and a trail that is whole is not spoken of. A role that may not read the triggers is told so once, and is
// refused with Required alone.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheStartWarnsOfATrailThatIsNotWhole(t *testing.T) {
	var mu sync.Mutex
	var log strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(locked{&mu, &log}, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	said := func() (out []string) {
		mu.Lock()
		defer mu.Unlock()
		for l := range strings.Lines(log.String()) {
			if strings.Contains(l, "audit: ") {
				out = append(out, l)
			}
		}
		log.Reset()
		return out
	}
	whole, err := audit.SQL(own)
	if err != nil {
		t.Fatal(err)
	}
	pool := database(t, whole, `DROP TRIGGER orders_audit ON orders`)
	for range 2 { // at each start, for it is so until somebody repairs it
		if err := starts(t, pool); err != nil {
			t.Fatal(err)
		}
		if got := said(); len(got) != 1 || !strings.Contains(got[0], "level=WARN") || !strings.Contains(got[0], `\"order\" has no trigger`) || !strings.Contains(got[0], "docs/audit.md") {
			t.Errorf("the warnings: %q", got)
		}
	}
	if _, err := pool.Exec(t.Context(), whole); err != nil {
		t.Fatal(err)
	}
	if err := starts(t, pool); err != nil {
		t.Fatal(err)
	}
	// An application's own user may be left out without a module warning.
	type User struct{ Order }
	if _, err := pool.Exec(t.Context(), "CREATE TABLE users (LIKE orders INCLUDING ALL)"); err != nil {
		t.Fatal(err)
	}
	list := append(slices.Clone(own), User{})
	app, err := z0.New(list, audit.Plugin(audit.Of(list, "user"), audit.Required()), z0.WithPool(pool), z0.WithKeyEncryptionKey(kekA))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	if got := said(); len(got) != 0 {
		t.Errorf("a trail that is whole: %q", got)
	}

	role := fmt.Sprintf("audit_blind_%d", time.Now().UnixNano())
	for _, s := range []string{`CREATE ROLE ` + role + ` LOGIN PASSWORD 'pw'`, `GRANT ALL ON ALL TABLES IN SCHEMA public TO ` + role, `REVOKE SELECT ON pg_catalog.pg_trigger FROM PUBLIC`} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP OWNED BY `+role+`; DROP ROLE `+role); err != nil {
			t.Error(err)
		}
	})
	cfg := pool.Config().Copy()
	cfg.ConnConfig.User, cfg.ConnConfig.Password = role, "pw"
	blind, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blind.Close()
	const unknown, needs = "cannot tell whether the trail is whole", "SELECT on pg_catalog.pg_trigger and pg_catalog.pg_proc"
	if err := starts(t, blind); err != nil {
		t.Fatalf("a role that may not read the triggers: %v", err)
	}
	if got := said(); len(got) != 1 || !strings.Contains(got[0], unknown) || !strings.Contains(got[0], "permission denied") || !strings.Contains(got[0], needs) {
		t.Errorf("the warnings of a role that may not read the triggers: %q", got)
	}
	// who asks that the application never runs without its trail is told that nobody could look
	if err := starts(t, blind, audit.Required()); err == nil || !strings.Contains(err.Error(), unknown) || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), needs) {
		t.Errorf("with Required, the start: %v", err)
	}
}

// locked is a writer that several goroutines may write.
type locked struct {
	mu *sync.Mutex
	to *strings.Builder
}

func (l locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.to.Write(p)
}
