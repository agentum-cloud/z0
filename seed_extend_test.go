// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// S1 (19.4): a seed entry marked "extend": true appends its inputs and rows to the table another entry (a plugin's, a module's) or core seeds
// for its resource, instead of being refused as a second table of it.

// extendEntry is the seed entry name, marked extend, that adds the rows given to the table of resource.
func extendEntry(name, resource string, rows ...string) string {
	return fmt.Sprintf(`{"name":%q,"resource":%q,"extend":true,"table":{"rows":[%s]}}`, name, resource, strings.Join(rows, ","))
}

// listRow is the allow row key that lets a list through.
func listRow(key string) string {
	return `{"key":"` + key + `","when":{"field":"$request.action","eq":"list"},"then":{"effect":"allow"}}`
}

// tableOfIn is the row keys (a JSON array) and the reason of the version of resource's table that is in force ("active") or the newest that is
// not ("draft").
func tableOfIn(t *testing.T, u, resource, status string) (keys, reason string) {
	t.Helper()
	q := `FROM decisions d JOIN decision_versions v ON v.decision_id::text = d.id::text WHERE d.resource = '` + resource + `' AND ` +
		map[string]string{"active": `v.id::text = d.active_version_id::text`, "draft": `v.id::text IS DISTINCT FROM d.active_version_id::text`}[status] +
		` ORDER BY v.created_at DESC LIMIT 1`
	return oneText(t, u, `SELECT jsonb_path_query_array(v."table"::jsonb, '$.rows[*].key')::text `+q), oneText(t, u, `SELECT coalesce(v.reason, '') `+q)
}

// draftsOf counts the versions of resource's table that are not in force.
func draftsOf(t *testing.T, u, resource string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = $1 AND v.id::text IS DISTINCT FROM d.active_version_id::text`, resource)
}

// S1-a: an extend merges onto the table another WithSeed gives (a plugin's: its own WithSeed) and onto core's own (flow_run's, for the
// owners): the table in force holds the base's rows, then the extend's, and the reason of its version names the extend's entry and rows.
func TestS1aExtendMergesOntoAPluginOrCoreTable(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	ext := seedOf(extendEntry("more-alphas", "alpha", listRow("lists"), listRow("lists-too")), extendEntry("more-runs", "flow_run", listRow("run-lists")),
		extendEntry("last-alphas", "alpha", listRow("lists-last")))
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry()), ext); err != nil {
		t.Fatal(err)
	}
	for res, want := range map[string][2]string{
		"alpha":    {`["all", "lists", "lists-too", "lists-last"]`, `; rows added by the seed entries "more-alphas" (2 rows), "last-alphas" (1 row)`},
		"flow_run": {`["owners", "engine", "run-lists"]`, `; rows added by the seed entry "more-runs" (1 row)`},
	} {
		if keys, reason := tableOfIn(t, u, res, "active"); keys != want[0] || !strings.HasPrefix(reason, "put in force by the start") || !strings.Contains(reason, want[1]) {
			t.Errorf("%s in force: rows %s, reason %q; want rows %s and a reason naming %q", res, keys, reason, want[0], want[1])
		}
	}
}

// S1-c, at start: an extend of a resource that no entry and not core seeds stops the start; an app's unmarked entry of core's resource still
// replaces core's owner table whole.
func TestS1cExtendWithNoBaseStopsAndAnAppEntryReplacesCore(t *testing.T) {
	t.Parallel()
	if _, err := pgNew(t, seedFlowSchemas, seedOf(extendEntry("more-lobbies", "lobby", listRow("lists")))); err == nil ||
		!strings.Contains(err.Error(), `extends the table of "lobby", which no entry and not core seeds`) {
		t.Errorf("an extend with no base: %v", err)
	}
	u := seedFlowDB(t)
	runs, _ := json.Marshal(tableOf("[" + allowRow + "]"))
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), `{"name":"runs","resource":"flow_run","table":`+string(runs)+`}`)); err != nil {
		t.Fatal(err)
	}
	if keys, _ := tableOfIn(t, u, "flow_run", "active"); keys != `["all"]` {
		t.Errorf("flow_run in force: rows %s, want the app's alone", keys)
	}
}

// S1-d: at the first install the merged table is in force; a later start of the same seed adds nothing, and one whose extend changed saves
// the new merged table once as a draft (its reason naming the extend) and leaves the table in force, on a plugin's table and on core's.
// L3: a later start that drops every extend offers the base table alone, once, by the same rule on a plugin's table and on core's.
func TestS1dFirstInstallInForceLaterStartDraft(t *testing.T) {
	t.Parallel()
	for res, base := range map[string]string{"alpha": `"all"`, "flow_run": `"owners", "engine"`} {
		t.Run(res, func(t *testing.T) {
			t.Parallel()
			u := seedFlowDB(t)
			start := func(row string) {
				t.Helper()
				if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry()), seedOf(extendEntry("more", res, listRow(row)))); err != nil {
					t.Fatal(err)
				}
			}
			start("one")
			if keys, _ := tableOfIn(t, u, res, "active"); keys != `[`+base+`, "one"]` {
				t.Fatalf("in force at the first install: %s", keys)
			}
			active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = '`+res+`'`)
			start("one")
			if n := draftsOf(t, u, res); n != 0 {
				t.Errorf("a later start of the same seed: %d drafts, want none", n)
			}
			start("two")
			start("two")
			if n := draftsOf(t, u, res); n != 1 {
				t.Errorf("a changed extend: %d drafts, want 1 (and not two after a second start)", n)
			}
			if keys, reason := tableOfIn(t, u, res, "draft"); keys != `[`+base+`, "two"]` || !strings.Contains(reason, `; rows added by the seed entry "more" (1 row)`) {
				t.Errorf("the draft: rows %s, reason %q", keys, reason)
			}
			for range 2 { // every extend dropped
				if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry())); err != nil {
					t.Fatal(err)
				}
			}
			if n := draftsOf(t, u, res); n != 2 {
				t.Errorf("every extend dropped: %d drafts, want 2 (and not three after a second start)", n)
			}
			if keys, reason := tableOfIn(t, u, res, "draft"); keys != `[`+base+`]` || strings.Contains(reason, "rows added") {
				t.Errorf("the draft with no extend: rows %s, reason %q", keys, reason)
			}
			if now := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = '`+res+`'`); now != active {
				t.Errorf("the version in force changed: %s, was %s", now, active)
			}
		})
	}
}

// L4: the hand-over with an extend of core's table, over the starts with the owners "", ann, bob, ann, bob. With no owner core's table of
// flow_run is not in force, its extend with it; ann's set puts it in force with the extend's row, naming ann; bob's puts it back naming bob
// alone; ann's set again (declared before, not the last) and bob's again change nothing. No start saves a draft: the one version not in force
// is the older set's.
func TestS1HandOverWithAnExtend(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	versions := func() int {
		t.Helper()
		return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = 'flow_run'`)
	}
	for i, c := range []struct {
		owners, names string
		versions      int
	}{{"", "", 0}, {"ann", "ann", 1}, {"bob", "bob", 2}, {"ann", "bob", 2}, {"bob", "bob", 2}} {
		if err := startSeeded(t, u, c.owners, seedOf(alphaTableEntry()), seedOf(extendEntry("more-runs", "flow_run", listRow("run-lists")))); err != nil {
			t.Fatalf("start %d (%q): %v", i, c.owners, err)
		}
		if n := versions(); n != c.versions {
			t.Errorf("start %d (%q): %d versions of flow_run's table, want %d", i, c.owners, n, c.versions)
		}
		if c.names == "" {
			continue
		}
		if keys, _ := tableOfIn(t, u, "flow_run", "active"); keys != `["owners", "engine", "run-lists"]` {
			t.Errorf("start %d (%q): flow_run in force: rows %s", i, c.owners, keys)
		}
		table := oneText(t, u, `SELECT v."table"::text FROM decisions d JOIN decision_versions v ON v.id::text = d.active_version_id::text WHERE d.resource = 'flow_run'`)
		if other := map[string]string{"ann": "bob", "bob": "ann"}[c.names]; !strings.Contains(table, `"`+c.names+`"`) || strings.Contains(table, `"`+other+`"`) {
			t.Errorf("start %d (%q): flow_run in force names %s, want %s alone", i, c.owners, table, c.names)
		}
	}
}
