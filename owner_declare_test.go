// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// 18.2b: the deploy declares the owners (Z0_OWNER, else WithDecisionTables), once per set, at the first step of the start; nothing operates.
// Each test names the item of the PostgreSQL list of the Lean law L3 (z0-laws Kinds.lean, D1 to D9) it carries. Core alone: owners are actor ids.

// ownerStart starts the app of initSchemas over the database u with Z0_OWNER=owners and the options given (no seed of its own), and says
// what it wrote on stderr. The app is closed with the test.
func ownerStart(t *testing.T, u, owners string, opts ...Option) (*App, string, error) {
	t.Helper()
	rs, err := resources(initSchemas)
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, newConfig(opts))
	if a != nil {
		t.Cleanup(a.Close)
	}
	return a, e.String(), err
}

// mustStart is ownerStart that fails the test on an error, with the app's own table (Alpha) as its seed.
func mustStart(t *testing.T, u, owners string, opts ...Option) *App {
	t.Helper()
	a, errs, err := ownerStart(t, u, owners, append(allowAllSeed(initSchemas), opts...)...)
	if err != nil {
		t.Fatalf("start with %q: %v %s", owners, err, errs)
	}
	return a
}

// oneText is the one text the query answers.
func oneText(t *testing.T, u, query string) (s string) {
	t.Helper()
	c, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(t.Context(), query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

// namesOf counts the active versions whose table names id.
func namesOf(t *testing.T, u, id string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions WHERE status = 'active' AND deleted_at IS NULL AND "table"::text LIKE $1`, `%"`+id+`"%`)
}

// D1, D3, D8, D9 (roles.md test 9, cases 1, 3 and 4: an actor-id owner without identity): the first boot declares ann and puts core's seven
// tables in force for her beside the app's own; a restart with the same set, in another order or with blanks, writes nothing; bob's set
// hands over: the seven tables name bob, none names ann, and the app's table stays as it was. The stored form is pinned.
func TestAnActorIdOwnerWithoutIdentity(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	if n := namesOf(t, u, "ann"); n != 7 {
		t.Fatalf("tables naming ann after the first boot: %d, want 7", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 8 {
		t.Fatalf("versions after the first boot: %d, want core's seven and the app's one", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["ann"]' AND length(owners_key) = 64`); n != 1 {
		t.Fatalf("the declaration of ann is not stored as [\"ann\"] with its key")
	}
	mustStart(t, u, " ann , ann,").Close() // D3: the same set
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 8 {
		t.Errorf("versions after a restart: %d, want 8", n)
	}
	mustStart(t, u, "bob,ann").Close()
	mustStart(t, u, "ann,bob").Close() // D1: another order is the same set
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 2 {
		t.Errorf("owner rows: %d, want [ann] and [ann,bob]", n)
	}
	mustStart(t, u, "bob").Close() // D8: the hand-over
	if n := namesOf(t, u, "bob"); n != 7 {
		t.Errorf("tables naming bob: %d, want 7", n)
	}
	if n := namesOf(t, u, "ann"); n != 0 {
		t.Errorf("tables naming ann after the hand-over: %d", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 1 {
		t.Errorf("versions of the app's own table: %d, want 1 (D9)", n)
	}
	_, errs, err := ownerStart(t, u, "ann", allowAllSeed(initSchemas)...) // D3: an old replica writes nothing and says so
	if err != nil || !strings.Contains(errs, "not the last") {
		t.Errorf("old replica: %v %q", err, errs)
	}
	if n := namesOf(t, u, "bob"); n != 7 {
		t.Errorf("an old replica changed the tables: %d name bob", n)
	}
}

// The developer's seed wins over core's default (RULINGS 18.2b phase 1b): a WithSeed that opens the flow table keeps it after the
// declaration; core puts in force the seven it was not given a table for.
func TestAnAppSeedOfACoreResourceWinsOverCore(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	for range 2 { // the first boot, and a hand-over to the same owner and another: the app's table stays
		mustStart(t, u, "ann", withOpenFlowRules("flow")).Close()
		mustStart(t, u, "ann,bob", withOpenFlowRules("flow")).Close()
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'flow' AND v.status = 'active' AND v."table"::text LIKE '%"ann"%'`); n != 0 {
		t.Errorf("active flow tables naming the owners: %d, want 0 (the app's allow-all stays)", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'flow' AND v.status = 'active'`); n != 1 {
		t.Errorf("active flow tables: %d, want the app's one", n)
	}
}

// A hand-over puts the app's seed table of a core resource back in force (RULINGS 18.2b, "Hand-over and the app's seed"): the app's table of
// flow lets only dev read; ann, the owner, rewrites it through the API to let every request through; bob is declared. The table in force of
// flow is then the app seed's again, not ann's edit, and ann's version is retired.
func TestAHandOverPutsTheAppSeedOfACoreResourceBack(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	appFlows := WithSeed([]byte(`[{"name":"the-apps-flows","resource":"flow","table":{"hit":"PRIORITY",` +
		`"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"dev-reads","when":{"all":[` +
		`{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"dev"}]},"then":{"effect":"allow"}}]}}]`))
	as := func(a *App, who string, fn func(Tx) error) error {
		return Do(a.Context(t.Context()), As(Principal{Actor: who, Kind: KindPerson}), fn)
	}
	a := mustStart(t, u, "ann", appFlows)
	flows := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'flow'`)
	var edit string
	if err := as(a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": flows, "table": tableOf("[" + allowRow + "]"), "reason": "ann's edit"})
		edit, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := as(a, "ann", func(tx Tx) error { _, err := tx.Action("decision_version", edit, "activate", nil); return err }); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND status = 'active' AND reason = $2`, flows, "ann's edit"); n != 1 {
		t.Fatalf("ann's edit is in force before the hand-over: %d", n)
	}
	a.Close()
	mustStart(t, u, "bob", appFlows).Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND status = 'active' AND "table"::text LIKE '%dev-reads%'`, flows); n != 1 {
		t.Errorf("active tables of flow from the app's seed: %d, want 1", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND status = 'active' AND reason = $2`, flows, "ann's edit"); n != 0 {
		t.Errorf("ann's edit of flow after the hand-over: %d active, want 0 (the app's table, not ann's edit)", n)
	}
}

// The seeds emit their outbox events (18.22): a handler on decision_version gets the versions the first boot put in force.
func TestASeedEmitsItsOutboxEvent(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	got := make(chan Event, 32)
	_, opt := plugHandler(Handler{Name: "seen", Resources: []string{"decision_version"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		got <- e
		return nil
	}})
	mustStart(t, u, "ann", opt)
	creates := 0
	for deadline := time.After(20 * time.Second); creates < 8; {
		select {
		case e := <-got:
			if e.Op == OpCreate {
				creates++
			}
		case <-deadline:
			t.Fatalf("the handler got %d creates of decision_version, want 8", creates)
		}
	}
}

// seenBy is a handler on the two decision resources and a wait for n of the events it gets, as "resource/op/action" (the outbox does not keep
// the order across rows, so a test compares sets and counts).
func seenBy() (Option, func(t *testing.T, n int) []string) {
	got := make(chan Event, 256)
	_, opt := WithHandler(Handler{Name: "seen", Resources: []string{"decision", "decision_version"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		got <- e
		return nil
	}})
	return opt, func(t *testing.T, n int) []string {
		t.Helper()
		var out []string
		for deadline := time.After(20 * time.Second); len(out) < n; {
			select {
			case e := <-got:
				out = append(out, e.Resource+"/"+string(e.Op)+"/"+e.Action)
			case <-deadline:
				t.Fatalf("the handler got %d events, want %d: %v", len(out), n, out)
			}
		}
		return out
	}
}

// 18.46 (Lean seed line 5): the seed puts a table in force through the versions' own life, so its outbox events are the API's: a first boot
// makes, for each table, the create of the decision and of its version, the activation of the version and the pointer of the decision; a
// hand-over adds the retirement of the version before. The same activation through the API makes the same events (its create of the draft
// included), so the sets are equal.
func TestASeedActivationEmitsTheAPIEvents(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	opt, next := seenBy()
	a := mustStart(t, u, "ann", opt)
	count := map[string]int{}
	for _, e := range next(t, 32) { // 8 tables
		count[e]++
	}
	for _, k := range []string{"decision/create/", "decision_version/create/", "decision_version/patch/activate", "decision/patch/"} {
		if count[k] != 8 {
			t.Errorf("first boot: %d events %s, want 8 (all: %v)", count[k], k, count)
		}
	}
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	as := func(fn func(Tx) error) {
		t.Helper()
		if err := Do(a.Context(t.Context()), As(Principal{Actor: "ann", Kind: KindPerson}), fn); err != nil {
			t.Fatal(err)
		}
	}
	var draft string
	as(func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]"), "reason": "api"})
		draft, _ = v["id"].(string)
		return err
	})
	as(func(tx Tx) error { _, err := tx.Action("decision_version", draft, "activate", nil); return err })
	api := map[string]bool{}
	for _, e := range next(t, 4) {
		api[e] = true
	}
	a.Close()
	opt2, next2 := seenBy()
	mustStart(t, u, "bob", opt2) // the hand-over: core's seven tables put back, each retiring the version before
	handover := map[string]bool{}
	for _, e := range next2(t, 28) {
		handover[e] = true
	}
	if len(api) != 4 || len(handover) != 4 {
		t.Fatalf("the API's events %v, the hand-over's %v: want four kinds each", api, handover)
	}
	for k := range api {
		if !handover[k] {
			t.Errorf("the API makes %s and the seed's hand-over does not: %v", k, handover)
		}
	}
}

// 18.46 (D5, Lean seed line 4): the Needs of a handler run inside the activation of a seed table, in the transaction of the declaration: a
// seed that leaves a Need unmet is refused with the whole start, and no owner row is left.
func TestASeedThatLeavesANeedUnmetIsRefusedAtItsActivation(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	_, opt := WithHandler(Handler{Name: "needy", Needs: []Need{{"alpha", OpCreate}}, Func: func(context.Context, http.Handler, Event) error { return nil }})
	getOnly := WithSeed([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"reads","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", getOnly, opt); err == nil {
		t.Fatalf("the start went on with a Need unmet: %s", errs)
	}
	if n := countOf(t, u, `SELECT (SELECT count(*) FROM z0_owner) + (SELECT count(*) FROM decisions)`); n != 0 {
		t.Errorf("a refused start wrote %d rows", n)
	}
}

// 18.46 (Lean seed line 3): the version's check runs on a seed, so a table that warns carries its warnings as the API's save of it would.
func TestASeededVersionIsStampedByItsCheck(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	_, opt := WithHandler(Handler{Name: "seen", Func: func(context.Context, http.Handler, Event) error { return nil }})
	warns := WithSeed([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"h","when":{"field":"$request.handler","eq":"seen"},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", warns, opt); err != nil {
		t.Fatalf("%v %s", err, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha' AND v.warnings::text LIKE '%handler_alone%'`); n != 1 {
		t.Errorf("seed versions of alpha carrying handler_alone: %d, want 1", n)
	}
}

// 18.46 (Lean seed line 2): the step mark of the declaration is made by engine.SeedDirect alone, and nothing outside core's declaration calls it
// (an app, a module or a Hook has no path to it).
func TestNoAppPathReachesSeedDirect(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{"internal/engine/handle.go": true, "internal/decision/decisions_seed.go": true}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || allowed[filepath.ToSlash(p)] {
			return err
		}
		src, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(src), "SeedDirect") {
			t.Errorf("%s names SeedDirect: only core's declaration makes the step mark", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// D2: a start whose tables fail the check writes no owner row (and nothing else).
func TestARefusedStartWritesNoOwnerRow(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	bad := WithSeed([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"x","when":{"field":"no_such_field","eq":1},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", bad); err == nil {
		t.Fatalf("the start went on: %s", errs)
	}
	if n := countOf(t, u, `SELECT (SELECT count(*) FROM z0_owner) + (SELECT count(*) FROM decisions)`); n != 0 {
		t.Errorf("a refused start wrote %d rows", n)
	}
}

// D2 (F8), core's version of roles.md test 6: two starts of one new set on one empty database write one row and one version per table.
func TestOwnerStartsTogetherWriteOnce(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = ownerStart(t, u, "ann", allowAllSeed(initSchemas)...) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 1 {
		t.Errorf("owner rows: %d", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 8 {
		t.Errorf("versions: %d, want 8", n)
	}
}

// D6: no resource answers for the owner table, as an owner asks.
func TestNoRouteAnswersForTheOwnerTable(t *testing.T) {
	t.Parallel()
	a := mustStart(t, initDB(t), "ann")
	for _, p := range []string{"/z0_owner", "/z0_owners", "/owners", "/owner"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(WithActor(t.Context(), "ann"), http.MethodGet, p, nil)
		r.Host = "localhost"
		a.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
}

// D6: the commands that wrote the tables or the settings outside the API are gone.
func TestTheForceCommandsAreGone(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"policy", "force-activate"}, {"settings", "force"}} {
		if code, _, errs := do(t, envOf(), initSchemas, args...); code != 2 || !strings.Contains(errs, "unknown command") {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
}

// D4 (18.21): a declaration that acts discards every draft version, so no approval of a draft counts after it: the draft stays a row (its id is
// never reused), is no longer a draft, and cannot be activated. Control: a draft activates without a declaration. The RESIDUAL is pinned: an
// approval of a RETIRED version, made at its current version, still counts when that version is activated again (docs/deferred.md).
func TestADeclarationVoidsAnEarlierApproval(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Alpha{}, DecisionApproval{}}
	u := scratch(t)
	exec(t, u, seededDDL(t, schemas))
	start := func(owners string) *App {
		t.Helper()
		rs, err := resources(schemas)
		if err != nil {
			t.Fatal(err)
		}
		var e syncBuffer
		a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, newConfig(allowAllSeed(schemas)))
		if err != nil {
			t.Fatalf("start with %q: %v %s", owners, err, e.String())
		}
		t.Cleanup(a.Close)
		return a
	}
	as := func(a *App, who string, fn func(Tx) error) error {
		return Do(a.Context(t.Context()), As(Principal{Actor: who, Kind: KindPerson}), fn)
	}
	a := start("ann,cat,dan")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	draftOf := func(a *App) (id string, version any) {
		t.Helper()
		if err := as(a, "cat", func(tx Tx) error {
			v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
			id, version = v["id"].(string), v["version"]
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id, version
	}
	move := func(a *App, who, id, action string) error {
		return as(a, who, func(tx Tx) error { _, err := tx.Action("decision_version", id, action, nil); return err })
	}
	approve := func(a *App, who, id string, version any) {
		t.Helper()
		if err := as(a, who, func(tx Tx) error {
			_, err := tx.Create("decision_approval", map[string]any{"decision_version_id": id, "record_version": version})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	first := oneText(t, u, `SELECT id::text FROM decision_versions WHERE decision_id::text = '`+alpha+`' AND status = 'active'`)
	control, _ := draftOf(a)
	if err := move(a, "ann", control, "activate"); err != nil { // no declaration between: the draft activates; the first version is retired
		t.Fatalf("control: a draft with no declaration did not activate: %v", err)
	}
	var retiredVersion any
	if err := as(a, "ann", func(tx Tx) error {
		v, _, err := tx.Get("decision_version", first)
		retiredVersion = v["version"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	approve(a, "ann", first, retiredVersion) // the RESIDUAL: an approval of a retired version at its current version
	draft, draftVersion := draftOf(a)
	approve(a, "ann", draft, draftVersion)
	a.Close()

	a = start("bob,cat,dan") // the declaration
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id::text = $1 AND status = 'discarded' AND deleted_at IS NULL`, draft); n != 1 {
		t.Errorf("the draft after the declaration: %d rows discarded and kept, want 1 (its id is never reused)", n)
	}
	if err := move(a, "bob", draft, "activate"); err == nil {
		t.Error("the draft with ann's approval activated after the declaration")
	}
	// bob's table: an activation needs one approval of the version at the version activated
	needsOne := tableOf(`[{"key":"needs-one","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$input.approvals","lt":1}]},"then":{"effect":"deny"}},` +
		`{"key":"owners","when":{"field":"$actor.id","in":["bob","cat","dan"]},"then":{"effect":"allow"}}]`)
	needsOne["inputs"] = json.RawMessage(`[{"name":"approvals","value":{"count":{"resource":"decision_approval","where":{"all":[` +
		`{"field":"decision_version_id","eq":{"ref":"$record.id"}},{"field":"record_version","eq":{"ref":"$old.version"}}]}}}}]`)
	rule := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'decision_version'`)
	var tableVersion string
	if err := as(a, "bob", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": rule, "table": needsOne})
		tableVersion, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := move(a, "bob", tableVersion, "activate"); err != nil {
		t.Fatal(err)
	}
	if d2, _ := draftOf(a); move(a, "bob", d2, "activate") == nil { // control of the residual: a version with no approval is refused
		t.Error("a version with no approval activated")
	}
	if err := move(a, "bob", first, "activate"); err != nil { // the residual: ann's approval of before the declaration counts
		t.Errorf("RESIDUAL changed: an approval of a retired version at its current version no longer counts at re-activation: %v", err)
	}
}

// D7, D9 (core alone): the owner's API edit of the app's table stays in force across a restart of the same set and across a hand-over.
func TestAHandOverLeavesTheSeedAndAPITables(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "ann")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var edited string
	if err := Do(a.Context(t.Context()), As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]"), "reason": "ann's edit"})
		if err != nil {
			return err
		}
		edited, _ = v["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(a.Context(t.Context()), As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error {
		_, err := tx.Action("decision_version", edited, "activate", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	for _, owners := range []string{"ann", "bob"} {
		mustStart(t, u, owners).Close()
		if got := oneText(t, u, `SELECT active_version_id FROM decisions WHERE resource = 'alpha'`); got != edited {
			t.Errorf("after the start of %s the version in force of alpha is %s, want ann's edit %s", owners, got, edited)
		}
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 2 {
		t.Errorf("versions of alpha: %d, want the seed's and ann's", n)
	}
}

// ownerAs runs fn as the person who in a.
func ownerAs(t *testing.T, a *App, who string, fn func(Tx) error) error {
	t.Helper()
	return Do(a.Context(t.Context()), As(Principal{Actor: who, Kind: KindPerson}), fn)
}

// D8 (core): at the hand-over the old owner's management writes end: ann made a draft before; after bob is declared she can no longer create
// a version, activate her draft, or create a decision or a flow, and bob can.
func TestAnOldOwnerLosesManagementAtTheHandOver(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "ann")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var draft string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		draft, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a = mustStart(t, u, "bob")
	for name, fn := range map[string]func(Tx) error{
		"create a version": func(tx Tx) error {
			_, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
			return err
		},
		"activate her draft": func(tx Tx) error { _, err := tx.Action("decision_version", draft, "activate", nil); return err },
		"create a decision":  func(tx Tx) error { _, err := tx.Create("decision", map[string]any{"name": "ann-made"}); return err },
		"create a flow":      func(tx Tx) error { _, err := tx.Create("flow", map[string]any{"name": "ann-flow"}); return err },
	} {
		// her own draft is one she may no longer read, so it is a record that is not there for her: the same answer as a person is given
		if err := ownerAs(t, a, "ann", fn); !errors.Is(err, ErrForbidden) && (name != "activate her draft" || !errors.Is(err, ErrNotFound)) {
			t.Errorf("ann after the hand-over, %s: %v, want ErrForbidden", name, err)
		}
	}
	if err := ownerAs(t, a, "bob", func(tx Tx) error {
		_, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		return err
	}); err != nil {
		t.Errorf("bob's create of a version: %v", err)
	}
}

// Roles test 5: a start of the old set (an old replica) writes nothing and warns; bob, still the owner, hands back through the API: a new
// table of decision that names ann, activated by bob, after which ann creates a decision and bob does not.
func TestAnOldReplicaChangesNothingAndTheOwnerHandsBack(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	a := mustStart(t, u, "bob")
	if _, errs, err := ownerStart(t, u, "ann", allowAllSeed(initSchemas)...); err != nil || !strings.Contains(errs, "not the last") {
		t.Fatalf("old replica: %v %q", err, errs)
	}
	if b, n := namesOf(t, u, "bob"), namesOf(t, u, "ann"); b != 7 || n != 0 {
		t.Fatalf("after the old replica: %d tables name bob, %d name ann", b, n)
	}
	rule := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'decision'`)
	back := tableOf(`[{"key":"owners","when":{"field":"$actor.id","in":["ann"]},"then":{"effect":"allow"}}]`)
	var handed string
	if err := ownerAs(t, a, "bob", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": rule, "table": back})
		handed, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatalf("bob writes the table that hands back: %v", err)
	}
	if err := ownerAs(t, a, "bob", func(tx Tx) error { _, err := tx.Action("decision_version", handed, "activate", nil); return err }); err != nil {
		t.Fatalf("bob activates it: %v", err)
	}
	create := func(name string) func(Tx) error {
		return func(tx Tx) error { _, err := tx.Create("decision", map[string]any{"name": name}); return err }
	}
	if err := ownerAs(t, a, "ann", create("by-ann")); err != nil {
		t.Errorf("ann after the hand-back: %v", err)
	}
	if err := ownerAs(t, a, "bob", create("by-bob")); !errors.Is(err, ErrForbidden) {
		t.Errorf("bob after the hand-back: %v, want ErrForbidden", err)
	}
}

// F3: the declaration is the first committed step of a start. A start refused after it (here a WithStart error) keeps the row and the
// hand-over; the redeploy of the same set then writes nothing.
func TestARefusedStartAfterTheDeclarationKeepsIt(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	refuse := plugStart(func(context.Context) error { return errors.New("the start is refused") })
	if _, _, err := ownerStart(t, u, "bob", append(allowAllSeed(initSchemas), refuse)...); err == nil {
		t.Fatal("the start went on")
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 2 {
		t.Errorf("owner rows after the refused start: %d, want ann's and bob's", n)
	}
	if n := namesOf(t, u, "bob"); n != 7 {
		t.Errorf("tables naming bob: %d, want 7", n)
	}
	before := countOf(t, u, `SELECT count(*) FROM decision_versions`)
	mustStart(t, u, "bob").Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != before {
		t.Errorf("the redeploy wrote %d versions", n-before)
	}
}

// F5: the order of the declarations is the database's clock, not the process's: two rows written in turn, the second newer, whatever their ids
// (the first has the larger id, which broke a tie of at), so the first is not the last when it is declared again.
func TestTheNewestDeclarationIsOrderedByTheDatabaseClock(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "") // no owner: the table exists and holds no row
	st := a.store.(*postgres.Store)
	declare := func(id, key string) (last bool) {
		t.Helper()
		if err := st.Do(t.Context(), func(tx model.Tx) (err error) {
			_, last, err = tx.DeclareOwners(model.OwnerRow{ID: id, Owners: `["x"]`, OwnersKey: key})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return last
	}
	first, second := "ffffffff-ffff-4fff-8fff-ffffffffffff", "00000000-0000-4000-8000-000000000000"
	if !declare(first, "k1") || !declare(second, "k2") {
		t.Fatal("a row that was written is the last one when it is written")
	}
	if declare(first, "k1") {
		t.Error("the first set, declared again after the second, is the last one: the order is not the clock of the database")
	}
}

// F6: the reason of each version a declaration puts in force names the declaration, its owners_key and its request id.
func TestTheSeedVersionNamesItsDeclaration(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v, z0_owner o WHERE position(o.owners_key in v.reason) > 0 AND position(o.request_id in v.reason) > 0`); n != 8 {
		t.Errorf("versions whose reason names the declaration: %d, want 8", n)
	}
}
