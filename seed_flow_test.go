// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
	rs, err := resources(seedFlowSchemas)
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

func seedFlowDB(t *testing.T) string {
	t.Helper()
	u := scratch(t)
	exec(t, u, seededDDL(t, seedFlowSchemas))
	return u
}

// flowVersions counts the versions of the flow name with the status, and says whether the flow points at one of them.
func flowVersions(t *testing.T, u, name, status string) (n, pointed int) {
	t.Helper()
	q := `SELECT count(*) FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.name = $1 AND v.status = $2`
	return countOf(t, u, q, name, status), countOf(t, u, q+` AND f.active_version_id = v.id::text`, name, status)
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

// A later seed, with the flow changed, never makes a second flow of the name: the hand-over of the owners keeps the id and the version in force.
// (The new draft of the later definition is part E.)
func TestALaterSeedIsADraftOfTheSameFlow(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	id := oneText(t, u, `SELECT id FROM flows WHERE name = 'reads_alpha'`)
	active := oneText(t, u, `SELECT active_version_id FROM flows WHERE name = 'reads_alpha'`)
	later := strings.Replace(flowEntry("reads_alpha", "alpha"), `"stepId":"a"`, `"stepId":"b"`, 1)
	if err := startSeeded(t, u, "bob", seedOf(alphaTableEntry(), later)); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha' AND id::text = $1 AND active_version_id = $2`, id, active); n != 1 {
		t.Errorf("the flow's id or the version in force changed")
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows`); n != 1 {
		t.Errorf("flows: %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "active"); n != 1 {
		t.Errorf("active versions %d, want 1", n)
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
