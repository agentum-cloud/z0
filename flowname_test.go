// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// 19.1: a flow named in a table ({"flow": name}) is resolved wherever a table judges, the start's own judging by the seed tables included (S2),
// and on the stamps of a record (S3).

// startBadger starts the app of Mailing with the plugin badger and the seed entries on the database u, with the owners given ("" for none),
// and closes it; the error says what the start wrote.
func startBadger(t *testing.T, u, owners string, entries ...string) error {
	t.Helper()
	c := newConfig(badgerOpts(entries...))
	rs, err := c.resources([]Interface{Mailing{}})
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, c)
	if a != nil {
		a.Close()
	}
	if err != nil {
		return fmt.Errorf("%w %s", err, e.String())
	}
	return nil
}

// S2: a seed table with a row naming a seed flow is in force at the first start, holding the flow's id, and the start's own judging by the seed
// tables (the seed record here, made as the plugin) reads it resolved: the row that does not name the flow admits the record. With no owner
// and with one (the two first installs of Declare).
func TestASeedTableNamingAFlowJudgesTheFirstInstall(t *testing.T) {
	t.Parallel()
	flowGets := `{"key":"flow-gets","when":{"all":[{"field":"$actor.id","in":[{"flow":"reads_badge"}]},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	entries := []string{badgeTable(flowGets, badgerCreates), badgeRecord, flowEntry("reads_badge", "seed_badge")}
	for name, owners := range map[string]string{"no owner": "", "an owner": "ann"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := pgDB(t, []Interface{Mailing{}}, badgerOpts(entries...)...)
			if err := startBadger(t, u, owners, entries...); err != nil {
				t.Fatalf("the first install: %v", err)
			}
			if got := badgeCodes(t, u); len(got) != 1 || got[0] != "A-1" {
				t.Errorf("the seed record: %v, want [A-1]", got)
			}
			if n := namesOf(t, u, oneText(t, u, `SELECT id::text FROM flows WHERE name = 'reads_badge'`)); n != 1 {
				t.Errorf("tables in force holding the flow's id: %d, want 1", n)
			}
		})
	}
}

// S2: a seed row that names a flow no seed makes stops the first install: the save of the seed table refuses it (unknown_flow, the version
// Hook's resolve, internal/decision/decisions.go, spec Check), so nothing is made. The start's own judging never reads such a table as open:
// a name it cannot resolve keeps the table closed (TestShippedTableNamingAFlow in internal/decision).
func TestASeedRowNamingAnUnknownFlowStopsTheInstall(t *testing.T) {
	t.Parallel()
	deny := `{"key":"not-nope","when":{"all":[{"field":"$actor.id","eq":{"flow":"nope"}},{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}`
	entries := []string{badgeTable(deny, badgerCreates), badgeRecord}
	u := pgDB(t, []Interface{Mailing{}}, badgerOpts(entries...)...)
	err := startBadger(t, u, "", entries...)
	if err == nil || !strings.Contains(err.Error(), "unknown_flow") || !strings.Contains(err.Error(), "seed_badge") {
		t.Fatalf("the start: %v, want refused with unknown_flow naming seed_badge", err)
	}
	if got := badgeCodes(t, u); len(got) != 0 {
		t.Errorf("the refused install made %v", got)
	}
}

// S3: rows name the flow that wrote a record on its stamps, created_by eq {"flow"} and $old.created_by in [{"flow"}]: they match the
// remittance the flow's run wrote, and neither one a service client wrote nor one a person wrote (RT107 L6: created_kind eq service matched
// every service client).
func TestARowNamesTheFlowThatWroteARecord(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("refunds", cbDef(cbRemit1))
		svcReads := `{"key":"svc-reads","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
		activate(t, w.app, "", Chargeback{}, "["+strings.Join(append(chargebackBase(fid), svcReads), ",")+"]")
		activate(t, w.app, "", Remittance{}, `[`+
			`{"key":"run-kept","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"created_by","eq":{"flow":"refunds"}}]},"then":{"effect":"deny"}},`+
			`{"key":"run-frozen","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$old.created_by","in":["nobody",{"flow":"refunds"}]}]},"then":{"effect":"deny"}},`+
			`{"key":"anyone","when":{"field":"$request.kind","in":["person","service"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(vid)
		cb := w.chargeback("bob:person", 5)
		if got := w.ends(w.theRun(fid)); got != fl.RunCompleted {
			t.Fatalf("the run: %s", got)
		}
		for _, who := range []string{"svc:service", "ann:person"} {
			if code, _, b := w.as(who, "POST", "/remittances", `{"chargeback_id":"`+cb+`","amount":2}`); code != 201 {
				t.Fatalf("%s makes a remittance: %d %s", who, code, b)
			}
		}
		by := map[string]string{} // the remittance by who wrote it
		for _, r := range w.remittances() {
			by[r["created_by"].(string)] = "/remittances/" + r["id"].(string)
		}
		if len(by) != 3 || by[fid] == "" {
			t.Fatalf("the remittances by writer: %v", by)
		}
		try := func(method, path, body string) (int, string) {
			t.Helper()
			code, _, b := w.as("ann:person", method, path, body, "If-Match", w.etag(path))
			var out struct{ Row string }
			_ = json.Unmarshal([]byte(b), &out)
			return code, out.Row
		}
		if code, row := try("PATCH", by[fid], `{"amount":3}`); code != 403 || row != "run-frozen" {
			t.Errorf("a patch of the run's remittance: %d %q, want 403 run-frozen", code, row)
		}
		if code, row := try("DELETE", by[fid], ""); code != 403 || row != "run-kept" {
			t.Errorf("a delete of the run's remittance: %d %q, want 403 run-kept", code, row)
		}
		for _, who := range []string{"svc", "ann"} {
			if code, row := try("PATCH", by[who], `{"amount":3}`); code != 200 {
				t.Errorf("a patch of %s's remittance: %d %q, want 200", who, code, row)
			}
			if code, row := try("DELETE", by[who], ""); code != 204 {
				t.Errorf("a delete of %s's remittance: %d %q, want 204", who, code, row)
			}
		}
	})
}
