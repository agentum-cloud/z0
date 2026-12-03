// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"

	"github.com/agentum-cloud/z0/lifecycle"
)

const rowC = `{"key":"c","title":"C","when":{"action":{"eq":"create"}},"effect":"allow"}`

func (l *lc) orders(tok, method string) int {
	l.t.Helper()
	body := ""
	if method == "POST" {
		body = `{"note":"x"}`
	}
	code, _ := l.do(tok, method, "/orders", body)
	return code
}

// The version in force rules the resource its tables name; the next version rules it at the very next request, and a request no allow row
// names is refused.
func TestEngineTheActiveVersionRulesAndAHeadChangeIsAtOnce(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	if c := l.orders("ann", "GET"); c != 200 {
		t.Fatalf("a read the active rows allow: %d", c)
	}
	if c := l.orders("ann", "POST"); c != 403 {
		t.Fatalf("a create no row allows: %d", c)
	}
	v2 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowC+`]`))
	l.move("ann", v2, "check")
	l.approve("ann", v2)
	if c, out := l.move("ann", v2, "activate"); c != 200 {
		t.Fatalf("activate: %d %s", c, out)
	}
	if c := l.orders("ann", "POST"); c != 201 {
		t.Fatalf("the new version was not in force at the next request: %d", c)
	}
}

// With no version ever in force the engine is wired and everything is closed: a resource with no Go Policy, a resource whose Go Policy allows
// everything (tags), and the module's own reads. The way in is the seed or force-activate.
func TestEngineAnEmptyHeadIsClosedEvenForAGoPolicy(t *testing.T) {
	l := newLC(t, "")
	if c := l.orders("ann", "GET"); c != 403 {
		t.Fatalf("a resource with no rule and no head: %d", c)
	}
	if c := l.tags("ann"); c != 403 {
		t.Fatalf("a resource whose Go Policy allows all, with no head: %d", c)
	}
	if c, _, _ := l.get("ann", "/policy_versions"); c != 403 {
		t.Fatalf("the module's own reads with no head: %d", c)
	}
}

// A head that names a version that is not in force (here: retired behind the triggers' back) closes every resource.
func TestEngineADanglingHeadClosesEverything(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	for _, q := range []string{`ALTER TABLE policy_versions DISABLE TRIGGER USER`, `UPDATE policy_versions SET status = 'retired'`, `ALTER TABLE policy_versions ENABLE TRIGGER USER`} {
		if _, err := l.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if c := l.orders("ann", "GET"); c != 403 {
		t.Fatalf("a head with no active version: %d", c)
	}
}

// Each app has its own population: the lock-out test of one never counts the people of another.
func TestEngineThePopulationIsPerApp(t *testing.T) {
	a := newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return people() }))
	b := newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return nil, errors.New("down") }))
	if p, err := present(withEngine(context.Background(), a)); err != nil || len(p) != 4 {
		t.Fatalf("app a: %v %v", p, err)
	}
	if _, err := present(withEngine(context.Background(), b)); err == nil {
		t.Fatal("app b counted app a's people")
	}
	if _, err := present(context.Background()); err == nil {
		t.Fatal("a context with no engine has a population")
	}
}

// force-activate moves the head to a checked version outside the API: the trail says break_glass, the one in force is retired, a draft is
// refused, and the lock-out test is not asked (no population is needed).
func TestEngineForceActivate(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	v1 := l.head()
	draft := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowC+`]`))
	v2 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	l.move("ann", v2, "check")
	run := func(v string) (z0Entry, error) {
		var e z0Entry
		tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		oe, err := newEngine().force(ctx, tx, v, "nobody can decide")
		if err != nil {
			_ = tx.Rollback(ctx)
			return e, err
		}
		e = z0Entry{oe.Action, oe.Key}
		return e, tx.Commit(ctx)
	}
	if _, err := run(draft); err == nil {
		t.Fatal("a draft was forced into force")
	}
	if e, err := run(v2); err != nil || e.key != v2 {
		t.Fatalf("force: %v %v", e, err)
	}
	var kind string
	if err := l.db.QueryRow(ctx, `SELECT kind FROM policy_activations ORDER BY seq DESC LIMIT 1`).Scan(&kind); err != nil || kind != "break_glass" {
		t.Fatalf("trail %q %v", kind, err)
	}
	if l.head() != v2 || l.status(v2) != StatusActive || l.status(v1) != StatusRetired {
		t.Fatalf("head %s, v2 %s, v1 %s", l.head(), l.status(v2), l.status(v1))
	}
	if _, err := run(v2); err == nil {
		t.Fatal("the version in force was forced again")
	}
	if e, err := run(v1); err != nil || l.head() != v1 { // a retired version goes back
		t.Fatalf("back to a retired version: %v %v", e, err)
	}
	if c := l.orders("ann", "GET"); c != 200 {
		t.Fatalf("the forced version does not rule: %d", c)
	}
}

// force-activate refuses a checked version whose document the running catalogue does not accept, and moves nothing.
func TestEngineForceActivateRefusesADocumentTheCatalogueRejects(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	bad := `{"schema":1,"tables":[{"key":"g","title":"G","resource":"ghost","columns":[],"rows":[]}],"meta":` + metaOne + `}`
	var id string
	if err := l.db.QueryRow(ctx, `INSERT INTO policy_versions (id, version, created_at, updated_at, title, reason, document, status)
		VALUES (gen_random_uuid(), 1, now(), now(), 'bad', 'r', $1::jsonb, 'draft') RETURNING id::text`, bad).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.Exec(ctx, `UPDATE policy_versions SET status = 'checked', report = '{}'::jsonb, catalogue_hash = 'x' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := newEngine().force(ctx, tx, id, "x"); err == nil {
		t.Fatal("a document the catalogue rejects was put in force")
	}
}

// An app that holds the resource of contrib/settings is refused until its rules are data; an app's own resource of the
// same name is not.
func TestEngineRefusesTheFirstPartyResourcesOfOtherModules(t *testing.T) {
	resetCatalogue()
	if _, err := Schemas([]z0.Interface{Setting{}}); err != nil { // lifted: the start asks for the reveal row instead (TestEngineSettingsStartAsksForTheRevealRow)
		t.Fatalf("an app with the settings resource: %v", err)
	}
	resetCatalogue()
	if _, err := Schemas([]z0.Interface{User{}}); err != nil {
		t.Fatalf("an app's own user resource was refused: %v", err)
	}
	resetCatalogue()
}

// An app's own user (the fixture Setting is in engine_settings_test.go).
type User struct{ z0.Schema }

func (User) Fields() []z0.Field { return []z0.Field{z0.String("email").MaxLen(20)} }

type z0Entry struct{ action, key string }

// The seed file is read only while the head and the trail are empty.
func TestEngineTheSeedFileIsReadOnlyOnAnEmptyHead(t *testing.T) {
	l := newLC(t, "")
	ctx := context.Background()
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "seed.json"), filepath.Join(dir, "bad.json")
	if err := os.WriteFile(good, []byte(docOf(metaOne, `[`+rowA+`]`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte(`{ not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	start := func(path string) error {
		tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		e := newEngine(WithPopulation(theEngine.population()), WithSeedFile(path))
		if err := e.start(ctx, tx); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		return tx.Commit(ctx)
	}
	if err := start(filepath.Join(dir, "none.json")); err != nil {
		t.Fatalf("no seed file: %v", err)
	}
	if err := start(bad); err == nil {
		t.Fatal("a seed that is not JSON was accepted")
	}
	if err := start(good); err != nil {
		t.Fatalf("seed: %v", err)
	}
	h := l.head()
	if err := start(bad); err != nil { // now the file is not even read
		t.Fatalf("a seed file was read over a head in force: %v", err)
	}
	if l.head() != h {
		t.Fatal("the head moved")
	}
}

func (l *lc) tags(tok string) int {
	l.t.Helper()
	code, _ := l.do(tok, "GET", "/tags", "")
	return code
}

// Once a version is in force every resource is the engine's: one no table names is closed, though its Go Policy allows everything, and
// removing a table (a narrowing) can only take authority away.
func TestEngineAResourceNoTableNamesIsClosedOnceAVersionIsInForce(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	if c := l.orders("ann", "GET"); c != 200 {
		t.Fatalf("a table of orders: %d", c)
	}
	if c := l.tags("ann"); c != 403 {
		t.Fatalf("tags has no table, its Go Policy allows all, and it answered %d", c)
	}
	none := `{"schema":1,"tables":[],"meta":` + metaOne + `}` // removes the table of orders: a narrowing
	v2 := l.propose("ann", none)
	if c, out := l.move("ann", v2, "check"); c != 200 {
		t.Fatalf("check: %d %s", c, out)
	}
	active := []byte(docOf(metaOne, `[`+rowA+`]`))
	fs, _ := check(catalogue(t), []byte(none), active)
	if fs == nil { // a stored report always carries a findings list, as the check endpoint writes it
		fs = []finding{}
	}
	rep, err := reportMap(report{Findings: fs, Widening: wideningOf(fs, true)})
	if err != nil {
		t.Fatal(err)
	}
	if got := classify(active, mustJSON(t, none), rep); got != lifecycle.ClassNarrows {
		t.Fatalf("removing a table is %s, not a narrowing", got)
	}
	if got := classify(active, mustJSON(t, none), nil); got != lifecycle.ClassWidens {
		t.Fatalf("a change with no report proves nothing: %s", got)
	}
	l.approve("ann", v2)
	if c, out := l.move("ann", v2, "activate"); c != 200 {
		t.Fatalf("activate: %d %s", c, out)
	}
	if o, g := l.orders("ann", "GET"), l.tags("ann"); o != 403 || g != 403 {
		t.Fatalf("after the table was removed: orders %d, tags %d, both must be closed", o, g)
	}
}

func mustJSON(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// An app with no engine keeps its Go Policy.
func TestEngineAnAppWithNoEngineKeepsItsGoPolicy(t *testing.T) {
	a, err := z0.New([]z0.Interface{Tag{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/tags", nil))
	if w.Code != 200 {
		t.Fatalf("an app with no engine: %d", w.Code)
	}
}
