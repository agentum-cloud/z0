// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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

// D1, D3, D8, D9 (roles.md test 9, cases 1, 3 and 4: an actor-id owner without identity): the first boot declares ann and puts core's eight
// tables in force for her beside the app's own; a restart with the same set, in another order or with blanks, writes nothing; bob's set
// hands over: the eight tables name bob, none names ann, and the app's table stays as it was. The stored form is pinned.
func TestAnActorIdOwnerWithoutIdentity(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	if n := namesOf(t, u, "ann"); n != 8 {
		t.Fatalf("tables naming ann after the first boot: %d, want 8", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Fatalf("versions after the first boot: %d, want core's eight and the app's one", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["ann"]' AND length(owners_key) = 64`); n != 1 {
		t.Fatalf("the declaration of ann is not stored as [\"ann\"] with its key")
	}
	mustStart(t, u, " ann , ann,").Close() // D3: the same set
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Errorf("versions after a restart: %d, want 9", n)
	}
	mustStart(t, u, "bob,ann").Close()
	mustStart(t, u, "ann,bob").Close() // D1: another order is the same set
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 2 {
		t.Errorf("owner rows: %d, want [ann] and [ann,bob]", n)
	}
	mustStart(t, u, "bob").Close() // D8: the hand-over
	if n := namesOf(t, u, "bob"); n != 8 {
		t.Errorf("tables naming bob: %d, want 8", n)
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
	if n := namesOf(t, u, "bob"); n != 8 {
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
// decision_approval lets only dev approve; ann, the owner, rewrites it through the API to let every request through; bob is declared. Ann's
// approval is then refused (403 before the read of the draft, which core's table no longer lets her see), so is bob's, and the table in
// force is the app seed's, not ann's.
func TestAHandOverPutsTheAppSeedOfACoreResourceBack(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	appApprovals := WithSeed([]byte(`[{"name":"the-apps-approvals","resource":"decision_approval","table":{"hit":"PRIORITY",` +
		`"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"dev-approves","when":{"all":[` +
		`{"field":"$request.action","in":["get","list","create"]},{"field":"$actor.id","eq":"dev"}]},"then":{"effect":"allow"}}]}}]`))
	as := func(a *App, who string, fn func(Tx) error) error {
		return Do(a.Context(t.Context()), As(Principal{Actor: who, Kind: KindPerson}), fn)
	}
	a := mustStart(t, u, "ann", appApprovals)
	approvals := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'decision_approval'`)
	var edit string
	if err := as(a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": approvals, "table": tableOf("[" + allowRow + "]"), "reason": "ann's edit"})
		edit, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := as(a, "ann", func(tx Tx) error { _, err := tx.Action("decision_version", edit, "activate", nil); return err }); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a = mustStart(t, u, "bob", appApprovals)
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var draft string
	var draftVersion any
	if err := as(a, "bob", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		draft, draftVersion = v["id"].(string), v["version"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := as(a, "ann", func(tx Tx) error {
		_, err := tx.Create("decision_approval", map[string]any{"decision_version_id": draft, "record_version": draftVersion})
		return err
	}); !errors.Is(err, ErrForbidden) {
		t.Errorf("ann's approval after the hand-over: %v, want ErrForbidden", err)
	}
	// bob reads the draft, so his approval shows which table judges it: ann's would let it through, the app's lets only dev approve
	if err := as(a, "bob", func(tx Tx) error {
		_, err := tx.Create("decision_approval", map[string]any{"decision_version_id": draft, "record_version": draftVersion})
		return err
	}); !errors.Is(err, ErrForbidden) {
		t.Errorf("bob's approval after the hand-over: %v, want ErrForbidden (the app's table, not ann's edit)", err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'decision_approval' `+
		`AND v.status = 'active' AND v."table"::text LIKE '%dev-approves%'`); n != 1 {
		t.Errorf("active tables of decision_approval from the app's seed: %d, want 1", n)
	}
}

// The seeds emit their outbox events (18.22): a handler on decision_version gets the versions the first boot put in force.
func TestASeedEmitsItsOutboxEvent(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	got := make(chan Event, 32)
	_, opt := WithHandler(Handler{Name: "seen", Resources: []string{"decision_version"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		got <- e
		return nil
	}})
	mustStart(t, u, "ann", opt)
	creates := 0
	for deadline := time.After(20 * time.Second); creates < 9; {
		select {
		case e := <-got:
			if e.Op == OpCreate {
				creates++
			}
		case <-deadline:
			t.Fatalf("the handler got %d creates of decision_version, want 9", creates)
		}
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
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Errorf("versions: %d, want 9", n)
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

// D4: a declaration that acts retires every pending approval. Cat's draft of alpha's table needs two approvals by others than its creator
// (a table in force for decision_version, put there by bob). Ann approves it under the first set; the set of bob, cat and dan is declared,
// which withdraws ann's approval; bob's approval is then the only one, so the draft does not activate, and dan's makes two.
func TestADeclarationRetiresPendingApprovals(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	as := func(a *App, who string, fn func(Tx) error) error {
		return Do(a.Context(t.Context()), As(Principal{Actor: who, Kind: KindPerson}), fn)
	}
	a := mustStart(t, u, "ann,cat,dan")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var draft string
	var draftVersion any
	if err := as(a, "cat", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		draft, draftVersion = v["id"].(string), v["version"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	approve := func(a *App, who string) error {
		return as(a, who, func(tx Tx) error {
			_, err := tx.Create("decision_approval", map[string]any{"decision_version_id": draft, "record_version": draftVersion})
			return err
		})
	}
	if err := approve(a, "ann"); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_approvals WHERE deleted_at IS NULL`); n != 1 {
		t.Fatalf("live approvals before: %d", n)
	}
	a = mustStart(t, u, "bob,cat,dan")
	if n := countOf(t, u, `SELECT count(*) FROM decision_approvals WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("live approvals after the declaration of bob: %d, want 0", n)
	}
	// the table in force for decision_version now: an activation needs two approvals of the version by others than its creator
	needsTwo := tableOf(`[{"key":"needs-two","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$input.others","lt":2}]},"then":{"effect":"deny"}},` +
		`{"key":"owners","when":{"field":"$actor.id","in":["bob","cat","dan"]},"then":{"effect":"allow"}}]`)
	needsTwo["inputs"] = json.RawMessage(`[{"name":"others","value":{"count":{"resource":"decision_approval","where":{"all":[` +
		`{"field":"decision_version_id","eq":{"ref":"$record.id"}},{"field":"record_version","eq":{"ref":"$old.version"}},{"field":"created_by","ne":{"ref":"$record.created_by"}}]}}}}]`)
	rule := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'decision_version'`)
	var tableVersion string
	if err := as(a, "bob", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": rule, "table": needsTwo})
		tableVersion, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := as(a, "bob", func(tx Tx) error { _, err := tx.Action("decision_version", tableVersion, "activate", nil); return err }); err != nil {
		t.Fatal(err)
	}
	activate := func() error {
		return as(a, "bob", func(tx Tx) error { _, err := tx.Action("decision_version", draft, "activate", nil); return err })
	}
	if err := approve(a, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := activate(); err == nil {
		t.Fatal("bob's approval alone activated the draft: ann's approval of before the declaration still counted")
	}
	if err := approve(a, "dan"); err != nil {
		t.Fatal(err)
	}
	if err := activate(); err != nil {
		t.Errorf("two approvals of the new owners did not activate the draft: %v", err)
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
