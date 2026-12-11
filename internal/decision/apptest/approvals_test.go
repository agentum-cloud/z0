// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// The approvals of 18.21: the rows of ApprovalsSeed do what core's Hook did (stale version) and more (writers, one eye for each account).

const stale = `"row":"stale-version"`

// approveAt is tok's approval of version at the record_version at, which they may not have read.
func (a seededApp) approveAt(tok string, status int, version string, at any, texts ...string) {
	a.t.Helper()
	a.by(tok, status, "POST", "/decision_approvals", fmt.Sprintf(`{"decision_version_id":%q,"record_version":%v}`, version, at), texts...)
}

// versionRows adds rows to the table of the versions in force (as fourEyes does with its file).
func (a seededApp) versionRows(rows ...string) {
	a.t.Helper()
	d := a.decisionOf("decision_version")
	var table map[string]any
	if err := json.Unmarshal([]byte(a.text(`SELECT "table"::text FROM decision_versions WHERE decision_id::text = $1 AND status = 'active'`, d)), &table); err != nil {
		a.t.Fatal(err)
	}
	for _, r := range rows {
		var row any
		if err := json.Unmarshal([]byte(r), &row); err != nil {
			a.t.Fatal(err)
		}
		table["rows"] = append(table["rows"].([]any), row)
	}
	b, _ := json.Marshal(table)
	a.want(200, "POST", "/decision_versions/"+a.version("ann", d, string(b))+"/activate", "")
}

// stale_row_refuses, stale_story: a version below, above, missing, discarded by the API and discarded by a declaration, is 403 stale-version.
func TestAnApprovalOfAnotherVersionIsRefusedByTheRow(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	d := a.decision("level", "")
	v := a.version("svc", d, levelTable)
	a.edit("svc", v, 200) // the content is now version 2
	a.approveAt("bob", 403, v, 1, stale)
	a.approveAt("bob", 403, v, 3, stale)
	a.approveAt("bob", 403, "44444444-4444-4444-8444-444444444444", 1, stale)
	a.approveAt("bob", 201, v, 2)

	// the API's discard sets the status and leaves the version live: the row tests the status too
	w := a.version("svc", d, levelTable)
	a.by("svc", 200, "POST", "/decision_versions/"+w+"/discard", "")
	a.approve("bob", 403, w, stale)

	// a declaration of another set of owners discards every draft
	x := a.version("svc", d, levelTable)
	a.start("ann", "bob", "svc", "cal")
	if got := a.text(`SELECT status FROM decision_versions WHERE id::text = $1`, x); got != "discarded" {
		t.Fatalf("after a declaration the draft is %s", got)
	}
	a.approve("bob", 403, x, stale)
}

// stale_story: who may create an approval is told the same of a missing version and of a stale one.
func TestAnApprovalOfAMissingVersionAnswersAsAStaleOne(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	v := a.version("svc", a.decision("level", ""), levelTable)
	a.edit("svc", v, 200)
	answer := func(version string) map[string]any {
		return a.by("bob", 403, "POST", "/decision_approvals", fmt.Sprintf(`{"decision_version_id":%q,"record_version":1}`, version))
	}
	missing, old := answer("44444444-4444-4444-8444-444444444444"), answer(v)
	for _, k := range []string{"code", "detail", "decision", "row"} {
		if missing[k] != old[k] {
			t.Errorf("%s: %v for a missing version, %v for a stale one", k, missing[k], old[k])
		}
	}
	if missing["row"] != "stale-version" || strings.Contains(fmt.Sprint(missing), "no such") {
		t.Errorf("not the row: %v", missing)
	}
}

// approval_binds_content: an edit after an approval leaves it behind, so the activation that wants it is refused.
func TestAnEditAfterAnApprovalVoidsIt(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	a.fourEyes()
	v := a.version("ann", a.decision("level", ""), levelTable)
	a.approve("bob", 201, v)
	a.edit("ann", v, 200)
	a.by("ann", 403, "POST", "/decision_versions/"+v+"/activate", "", `"row":"another-must-approve"`)
	a.approve("bob", 201, v)
	a.by("ann", 200, "POST", "/decision_versions/"+v+"/activate", "")
}

// The count and the write share one transaction: an approval racing an edit is accepted before it or refused after it, and one the
// edit overtook is never stored for the new content.
func TestAnApprovalRacingAnEditNeverCountsForTheEdit(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	d := a.decision("level", "")
	for round := range 50 {
		v := a.version("svc", d, levelTable)
		var wg sync.WaitGroup
		var approved, edited int
		var body string
		wg.Go(func() {
			approved, body, _ = send(t, "bob", "POST", a.url+"/decision_approvals", fmt.Sprintf(`{"decision_version_id":%q,"record_version":1}`, v))
		})
		wg.Go(func() {
			edited, _, _ = send(t, "svc", "PATCH", a.url+"/decision_versions/"+v, `{"reason":"edited"}`, "If-Match", `"1"`)
		})
		wg.Wait()
		if edited != 200 || (approved != 201 && !(approved == 403 && strings.Contains(body, stale))) {
			t.Fatalf("round %d: edit %d, approval %d %s", round, edited, approved, body)
		}
		if n := a.text(`SELECT count(*)::text FROM decision_approvals WHERE decision_version_id::text = $1 AND record_version = 2`, v); n != "0" {
			t.Fatalf("round %d: %s approvals of the content of the edit", round, n)
		}
		if n := a.text(`SELECT count(*)::text FROM decision_approvals WHERE decision_version_id::text = $1`, v); (n == "1") != (approved == 201) {
			t.Fatalf("round %d: %s stored, the answer was %d", round, n, approved)
		}
	}
}

const writerRow = `{"key":"a-writer-does-not-activate","when":{"all":[{"field":"$request.action","in":["activate"]},` +
	`{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}]},"then":{"effect":"deny"}}`

// item 2: a move reads the writers the commit stored: whoever wrote the version, directly or through an agent, does not activate it.
func TestWritersAreReadOnAMove(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "bot")
	a.versionRows(writerRow)
	v := a.version("bobviabot", a.decision("level", ""), levelTable)
	a.by("bot", 403, "POST", "/decision_versions/"+v+"/activate", "", `"row":"a-writer-does-not-activate"`) // the agent behind the writer
	a.by("bob", 403, "POST", "/decision_versions/"+v+"/activate", "", `"row":"a-writer-does-not-activate"`)
	a.by("ann", 200, "POST", "/decision_versions/"+v+"/activate", "")
}

// agg_chain_twin: neither the writer, nor the agent they acted through, nor a person who acts through the writer approves.
func TestAWriterCannotApproveThroughAnAgent(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "bot")
	const writer = `"row":"a-writer-does-not-approve"`
	v := a.version("ann", a.decision("level", ""), levelTable)
	a.approve("ann", 403, v, writer)
	a.approve("bobviaann", 403, v, writer) // bob, through the writer's account
	a.approve("bob", 201, v)

	w := a.version("bobviabot", a.decision("other", ""), levelTable) // written by bob through the agent bot
	a.approve("bot", 403, w, writer)
	a.approve("bob", 403, w, writer)
	a.approve("annviabot", 403, w, writer) // through the agent that wrote
	a.approve("ann", 201, w)
}

// by_actor_counts_two, H1: one account approves once, whatever the order: an agent in its own name and then for a person, for two people,
// and a person and then the agent.
func TestOneAgentCountsOnceForTwoPeople(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "bot", "svc")
	d := a.decision("level", "")
	const one = `"row":"one-eye-per-account"`
	v := a.version("svc", d, levelTable) // X for P1, then X for P2
	a.approve("bobviabot", 201, v)
	a.approve("annviabot", 403, v, one)
	a.approve("ann", 201, v)

	v = a.version("svc", d, levelTable) // X in its own name, then X for P2
	a.approve("bot", 201, v)
	a.approve("bobviabot", 403, v, one)
	a.approve("bob", 201, v) // a direct approval does not shut the next approver (the empty chain, never NULL)

	v = a.version("svc", d, levelTable) // P1 through X, then X in its own name
	a.approve("bobviabot", 201, v)
	a.approve("bot", 403, v, one)
}

// null_chain_closes, N1: no actor is no approval; a row of an approval with no actor closes the count, one with no chain reads as direct.
func TestAnApprovalWithNoActorOrNoChain(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	v := a.version("svc", a.decision("level", ""), levelTable)
	a.by("", 401, "POST", "/decision_approvals", fmt.Sprintf(`{"decision_version_id":%q,"record_version":1}`, v))
	insert := func(by string) {
		t.Helper()
		if _, err := a.db.Exec(context.Background(), `INSERT INTO decision_approvals (id, version, created_at, updated_at, created_by, record_version, decision_version_id)
			VALUES (gen_random_uuid(), 1, now(), now(), nullif($1, ''), 1, $2)`, by, v); err != nil {
			t.Fatal(err)
		}
	}
	insert("cal") // made by cal with no chain recorded (NULL): direct
	a.approve("bob", 201, v)
	insert("") // made by no one: nothing is known of whose it is, so nobody approves
	a.approve("ann", 403, v)
}

// the lead's ruling after the Lean review: an approval made before a version is retired does not count when it is activated again,
// and one of that content is refused (retire is a patch: it bumps the version the row compares).
func TestAnApprovalBeforeARetireDoesNotCountAtReactivation(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	a.fourEyes()
	d := a.decision("level", "")
	activate := func(v string, status int, texts ...string) {
		t.Helper()
		a.by("ann", status, "POST", "/decision_versions/"+v+"/activate", "", texts...)
	}
	v := a.version("ann", d, levelTable)
	a.approve("bob", 201, v)
	activate(v, 200)
	w := a.version("ann", d, levelTable)
	a.approve("bob", 201, w)
	activate(w, 200) // retires v
	activate(v, 403, `"row":"another-must-approve"`)
	a.approveAt("bob", 403, v, 1, stale)
}

// table_swap_breaks (lead's ruling M1): core does not require the stale-version row: a table of approvals without it is put in force, and a
// shipped one with it is the shape ApprovalsSeed has.
func TestATableWithoutTheStaleRowIsAccepted(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	v := a.version("svc", a.decision("level", ""), levelTable)
	a.approveAt("bob", 403, v, 9, stale)
	own := a.version("ann", a.decisionOf("decision_approval"), permTable("", row("owners", "allow", actionIn(`"get","list","create","delete"`))))
	a.want(200, "POST", "/decision_versions/"+own+"/activate", "")
	a.approveAt("bob", 201, v, 9)
}
