// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// 18.60 (parts A to D): a seed document carries flows beside tables. A flow is made once at the first install, its definition is saved as a
// version after the tables, and it is put in force only when every resource it calls has a table of that start; else it is a draft.

var seedFlowSchemas = []Interface{Alpha{}, Lobby{}}

// alphaTableEntry is the seed entry of alpha's table, with the extra rows given (a JSON object each).
func alphaTableEntry(rows ...string) string {
	b, _ := json.Marshal(tableOf("[" + strings.Join(append([]string{allowRow}, rows...), ",") + "]"))
	return `{"name":"alphas","resource":"alpha","table":` + string(b) + `}`
}

// flowEntry is the seed entry of the flow name whose one step calls get_<resource>.
func flowEntry(name, resource string) string {
	return fmt.Sprintf(`{"name":%q,"definition":{"trigger":{"type":"%[2]s.create"},"steps":[{"stepId":"a","operationId":"get_%[2]s","parameters":{"id":"$input.id"}}]}}`, name, resource)
}

func seedOf(entries ...string) Option {
	return WithSeed([]byte("[" + strings.Join(entries, ",") + "]"))
}

// startSeeded starts the app of seedFlowSchemas over the database u with the owners given and the options; the error says what the start wrote.
func startSeeded(t *testing.T, u, owners string, opts ...Option) error {
	t.Helper()
	return startSeededOf(t, seedFlowSchemas, u, owners, opts...)
}

// startSeededOf is startSeeded for the schemas given.
func startSeededOf(t *testing.T, schemas []Interface, u, owners string, opts ...Option) error {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, newConfig(opts))
	if a != nil {
		t.Cleanup(a.Close)
	}
	if err != nil {
		return fmt.Errorf("%w %s", err, e.String())
	}
	return nil
}

// serveSeeded starts the app of seedFlowSchemas over the database u as startSeeded does and serves it, every request made by the person owner.
func serveSeeded(t *testing.T, u, owner string, opts ...Option) *httptest.Server {
	t.Helper()
	rs, err := resources(seedFlowSchemas)
	if err != nil {
		t.Fatal(err)
	}
	as := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: owner, Kind: KindPerson})))
		})
	})
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owner), &e, newConfig(append(opts, as)))
	if err != nil {
		t.Fatalf("%v %s", err, e.String())
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return ts
}

func seedFlowDB(t *testing.T) string {
	t.Helper()
	u := scratch(t)
	exec(t, u, seededDDL(t, seedFlowSchemas))
	return u
}

// flowVersions counts the versions of the flow name that are in force ("active": the pointer of the flow) or are not ("draft"), and says
// whether the flow points at one of them.
func flowVersions(t *testing.T, u, name, status string) (n, pointed int) {
	t.Helper()
	q := `SELECT count(*) FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.name = $1 AND (f.active_version_id IS NOT DISTINCT FROM v.id) = ($2 = 'active')`
	return countOf(t, u, q, name, status), countOf(t, u, q+` AND f.active_version_id = v.id`, name, status)
}

// A flow whose calls all have a table of the start goes in force with its tables: the flow points at its version.
func TestASeedFlowGoesInForceWithItsTables(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "reads_alpha", "active"); n != 1 || pointed != 1 {
		t.Errorf("active versions %d, pointed at %d, want 1 and 1", n, pointed)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha'`); n != 1 {
		t.Errorf("flows of the name: %d, want 1", n)
	}
}

// A flow that calls a resource no table of the start rules is saved as a draft: the owner activates it once the table is there.
func TestASeedFlowCallingAnUnseededResourceIsADraft(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_lobby", "lobby"))); err != nil {
		t.Fatal(err)
	}
	if n, _ := flowVersions(t, u, "reads_lobby", "draft"); n != 1 {
		t.Errorf("draft versions %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_lobby", "active"); n != 0 {
		t.Errorf("active versions %d, want 0: the start put in force a flow whose table is not seeded", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_lobby' AND active_version_id IS NOT NULL`); n != 0 {
		t.Errorf("the flow points at a version: %d", n)
	}
}

// A table of the same start names the flow by its name and stores the id the flow was minted with.
func TestASeedTableNamesASeedFlowByName(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	named := `{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"reads_alpha"}},"then":{"effect":"allow"}}`
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(named), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	id := oneText(t, u, `SELECT id FROM flows WHERE name = 'reads_alpha'`)
	if n := namesOf(t, u, id); n != 1 {
		t.Errorf("active tables that hold the id of the flow: %d, want 1", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE "table"::text LIKE '%reads_alpha%'`); n != 0 {
		t.Errorf("a version keeps the name of a flow: %d", n)
	}
}

// A seed flow whose step computes a decision table by its name: the seed's own read of the table is core's step, which no rule judges, so the
// flow goes in force with the table the same start made.
func TestASeedFlowWithADecisionStepGoesInForce(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	check := `{"name":"checks","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"alphas"},"requestBody":{"action":"get"}}]}}`
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), check)); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "checks", "active"); n != 1 || pointed != 1 {
		t.Errorf("active versions %d, pointed at %d, want 1 and 1", n, pointed)
	}
}

// versionsOfAlpha counts the versions of alpha's permission table that are in force ("active") or are not ("draft"), "" for every one.
func versionsOfAlpha(t *testing.T, u, status string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = 'alpha' AND ($1 = '' OR (d.active_version_id IS NOT DISTINCT FROM v.id) = ($1 = 'active'))`, status)
}

// A later seed, with the flow changed, never makes a second flow of the name: the owners' next start keeps the id and the version in force and
// saves the new definition as a draft of the same flow, once.
func TestALaterSeedIsADraftOfTheSameFlow(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	id := oneText(t, u, `SELECT id FROM flows WHERE name = 'reads_alpha'`)
	active := oneText(t, u, `SELECT active_version_id::text FROM flows WHERE name = 'reads_alpha'`)
	later := strings.Replace(flowEntry("reads_alpha", "alpha"), `"stepId":"a"`, `"stepId":"b"`, 1)
	if err := startSeeded(t, u, "bob", seedOf(alphaTableEntry(), later)); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha' AND id::text = $1 AND active_version_id::text = $2`, id, active); n != 1 {
		t.Errorf("the flow's id or the version in force changed")
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows`); n != 1 {
		t.Errorf("flows: %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "active"); n != 1 {
		t.Errorf("active versions %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("draft versions %d, want 1: the later definition", n)
	}
	// A second start of the same seed adds nothing; nor does a hand-over to carol, which re-offers nothing: a hand-over leaves the flow's draft
	// as it is, and a decision draft it discards counts as the owners' discard (not offered again until the seed changes; 18.60 review, F2).
	for _, owners := range []string{"bob", "carol"} {
		if err := startSeeded(t, u, owners, seedOf(alphaTableEntry(), later)); err != nil {
			t.Fatal(err)
		}
		if n := countOf(t, u, `SELECT count(*) FROM flow_versions`); n != 2 {
			t.Errorf("after the start of %s: %d flow versions, want 2", owners, n)
		}
	}
	// F23: the draft is a version like any other. An owner activates it on the flow (RT98: the flow's pointer, one write) and a record its trigger
	// watches starts a run of it, which ends completed.
	ts := serveSeeded(t, u, "carol")
	draft := oneText(t, u, `SELECT v.id::text FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.active_version_id::text IS DISTINCT FROM v.id::text`)
	_, h, _ := hdo(t, "GET", ts.URL+"/flows/"+id, "")
	if code, _, b := hdo(t, "POST", ts.URL+"/flows/"+id+"/activate", `{"active_version_id":"`+draft+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatalf("activate the draft: %d %s", code, b)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE id::text = $1 AND active_version_id::text = $2`, id, draft); n != 1 {
		t.Fatalf("the flow does not point at the draft")
	}
	if code, _, b := hdo(t, "POST", ts.URL+"/alphas", `{"n":"x"}`); code != 201 {
		t.Fatalf("create an alpha: %d %s", code, b)
	}
	eventually(t, "a run of the activated draft is completed", func() bool {
		return countOf(t, u, `SELECT count(*) FROM flow_runs WHERE flow_version_id::text = $1 AND status = 'completed'`, draft) == 1
	})
}

// F22: a start with no owner, after the first one, offers a changed seed as a draft of the table in force (the no-owner branch of Declare calls
// patchSeed; the mutant that skips it leaves no draft), once: the same seed again adds none.
func TestALaterStartWithNoOwnerOffersTheChangedSeed(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	extra := `{"key":"one","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`
	if err := startSeeded(t, u, "", seedOf(alphaTableEntry())); err != nil {
		t.Fatal(err)
	}
	active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`)
	for range 2 {
		if err := startSeeded(t, u, "", seedOf(alphaTableEntry(extra))); err != nil {
			t.Fatal(err)
		}
		if n, all := versionsOfAlpha(t, u, "draft"), versionsOfAlpha(t, u, ""); n != 1 || all != 2 {
			t.Fatalf("a later start with no owner: %d drafts, %d versions, want 1 and 2", n, all)
		}
	}
	if now := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`); now != active {
		t.Errorf("the version in force changed: %s, was %s", now, active)
	}
}

// A later seed table is a draft of the table in force; one already saved is not offered again until the seed changes again.
func TestALaterSeedTableIsADraft(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	start := func(owners string, rows ...string) {
		t.Helper()
		if err := startSeeded(t, u, owners, seedOf(alphaTableEntry(rows...))); err != nil {
			t.Fatal(err)
		}
	}
	extra := func(key string) string {
		return `{"key":"` + key + `","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`
	}
	start("ann")
	active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`)
	start("ann")
	if n := versionsOfAlpha(t, u, ""); n != 1 {
		t.Fatalf("a restart of the same seed: %d versions, want 1", n)
	}
	start("ann", extra("one"))
	start("ann", extra("one"))
	if n := versionsOfAlpha(t, u, "draft"); n != 1 {
		t.Fatalf("the changed seed: %d drafts, want 1 (and not two after a second start)", n)
	}
	if now := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`); now != active {
		t.Errorf("the version in force changed: %s, was %s", now, active)
	}
	start("bob", extra("one")) // RT98: a version is never discarded; the draft of this stored form is a version still, and is not offered again
	if n, all := versionsOfAlpha(t, u, "draft"), versionsOfAlpha(t, u, ""); n != 1 || all != 2 {
		t.Errorf("a patch offered again: %d drafts, %d versions, want 1 and 2", n, all)
	}
	start("bob", extra("two"))
	if n := versionsOfAlpha(t, u, "draft"); n != 2 {
		t.Errorf("a seed changed again: %d drafts, want 2 (the first and the new)", n)
	}
}

// A flow the owner renamed is not the seed's any more: the name is the key, so the next start makes a flow of the seed's name again, as a draft,
// and leaves the renamed one as it was.
func TestASeedFlowRenamedByItsOwnerIsMintedAgain(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	seed := seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `UPDATE flows SET name = 'mine' WHERE name = 'reads_alpha'`)
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "mine", "active"); n != 1 || pointed != 1 {
		t.Errorf("the renamed flow: active %d, pointed %d, want 1 and 1", n, pointed)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("the new flow of the seed's name: %d drafts, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "active"); n != 0 {
		t.Errorf("the new flow is in force: %d", n)
	}
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows`); n != 2 {
		t.Errorf("flows after a third start: %d, want 2", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("drafts of the new flow after a third start: %d, want 1", n)
	}
}

// A hand-over completes over a seed flow the owners renamed. A seed table names the flow, and the owner lookup's resolve writes the resource that
// table rules (as identity's makes a user), judged by the seed's own tables: the flow of the seed's name is made again before the resolve, so the
// table holds and the resolve is not refused. The renamed flow stays as it is.
// Law: Kinds.handover_ignores_edits
func TestAHandOverOverARenamedSeedFlowCompletes(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	named := `{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"reads_alpha"}},"then":{"effect":"allow"}}`
	opts := func() []Option { // each start registers the lookup's handler anew
		return append(lookupOf(func(tx Tx, key string) (string, error) {
			_, err := tx.Create("alpha", map[string]any{"n": key})
			return "id-" + key, err
		}), seedOf(alphaTableEntry(named), flowEntry("reads_alpha", "alpha")))
	}
	if err := startSeeded(t, u, "ann", opts()...); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `UPDATE flows SET name = 'mine' WHERE name = 'reads_alpha'`)
	if err := startSeeded(t, u, "bob", opts()...); err != nil {
		t.Fatalf("the hand-over to bob: %v", err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM alphas WHERE n = 'bob'`); n != 1 {
		t.Errorf("the resolve of bob wrote %d alphas, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("the flow of the seed's name: %d drafts, want 1", n)
	}
	if n, pointed := flowVersions(t, u, "mine", "active"); n != 1 || pointed != 1 {
		t.Errorf("the renamed flow: active %d, pointed %d, want 1 and 1", n, pointed)
	}
}

// A flow name given twice, in two documents, stops the start (exit 2) naming both entries; a table of the same name is no clash.
func TestASeedFlowNameGivenTwice(t *testing.T) {
	t.Parallel()
	a, b := seedOf(flowEntry("same", "alpha")), seedOf(flowEntry("same", "lobby"))
	_, err := pgNew(t, seedFlowSchemas, a, b)
	if err == nil || !strings.Contains(err.Error(), `"same"`) || !strings.Contains(err.Error(), "WithSeed 1") || !strings.Contains(err.Error(), "WithSeed 2") {
		t.Fatalf("the start: %v", err)
	}
	var o, e syncBuffer
	if code := run(t.Context(), []string{"serve"}, pgEnv(t, seedFlowSchemas), nil, &o, &e, seedFlowSchemas, a, b); code != 2 || !strings.Contains(e.String(), "WithSeed") {
		t.Errorf("exit %d, %q", code, e.String())
	}
	if _, err := pgNew(t, seedFlowSchemas, seedOf(flowEntry("alphas", "alpha")), seedOf(alphaTableEntry())); err != nil {
		t.Errorf("a flow and a table of one name: %v", err)
	}
}

// A flow of the seed that calls, in its undo or in an each, a resource no table of the start rules is a draft as well as one whose step does.
func TestASeedFlowCallingAnUnseededResourceInUndoOrEachIsADraft(t *testing.T) {
	t.Parallel()
	for name, step := range map[string]string{
		"compensate": `{"stepId":"a","operationId":"get_alpha","parameters":{"id":"$input.id"},"compensate":{"operationId":"get_lobby","parameters":{"id":"00000000-0000-4000-8000-000000000001"}}}`, // an alpha's id is no lobby's (wrong_target)
		"each":       `{"stepId":"e","each":{"operationId":"list_lobbies"},"steps":[{"stepId":"p","operationId":"get_lobby","parameters":{"id":"$item.id"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := seedFlowDB(t)
			flow := `{"name":"f","definition":{"trigger":{"type":"alpha.create"},"steps":[` + step + `]}}`
			if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flow)); err != nil {
				t.Fatal(err)
			}
			if n, _ := flowVersions(t, u, "f", "draft"); n != 1 {
				t.Errorf("draft versions %d, want 1", n)
			}
			if n, _ := flowVersions(t, u, "f", "active"); n != 0 {
				t.Errorf("active versions %d, want 0: the start put in force a flow that calls an unseeded resource", n)
			}
		})
	}
}

// What the owners do with their data never stops a later start: a seed flow names a decision table, the owners rename it or delete it, and the
// next start of the same seed still comes up, with no new draft and the flow's version in force unchanged.
func TestAnOwnerEditNeverStopsALaterStart(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{
		"rename": `UPDATE decisions SET name = 'renamed' WHERE name = 'alphas'`,
		"delete": `UPDATE decisions SET deleted_at = now() WHERE name = 'alphas'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := seedFlowDB(t)
			check := `{"name":"checks","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"alphas"},"requestBody":{"action":"get"}}]}}`
			seed := seedOf(alphaTableEntry(), check)
			if err := startSeeded(t, u, "ann", seed); err != nil {
				t.Fatal(err)
			}
			active := oneText(t, u, `SELECT active_version_id::text FROM flows WHERE name = 'checks'`)
			exec(t, u, edit)
			if err := startSeeded(t, u, "ann", seed); err != nil {
				t.Fatalf("the start after the edit: %v", err)
			}
			if n := countOf(t, u, `SELECT count(*) FROM flow_versions`); n != 1 {
				t.Errorf("flow versions %d, want 1: no new draft", n)
			}
			if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'checks' AND active_version_id::text = $1`, active); n != 1 {
				t.Errorf("the version in force of the flow changed")
			}
		})
	}
}
