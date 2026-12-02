// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/lifecycle"
)

// Only the writer of a pending change withdraws it: a person the rows admit (who) cannot clear someone else's change by discarding it.
func TestLifecycleOnlyTheWriterWithdraws(t *testing.T) {
	l := newLC(t, docOf(metaWho, `[`+rowA+`]`))
	v := l.propose("ann", docOf(metaWho, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if code, _ := l.move("bob", v, "discard"); code != 403 {
		t.Fatalf("a member of who discarded another's checked change: %d", code)
	}
	if l.status(v) != StatusChecked {
		t.Fatalf("status %s", l.status(v))
	}
	d := l.propose("ann", docOf(metaWho, `[`+rowA+`,`+rowD+`]`))
	if code, _ := l.move("bob", d, "discard"); code != 403 {
		t.Fatalf("a member of who discarded another's draft: %d", code)
	}
	if code, out := l.move("ann", v, "discard"); code != 200 {
		t.Fatalf("the writer withdrew: %d %s", code, out)
	}
}

// An approval made in a world that has since changed never comes back: A in force, v checked and approved, B in force, A in force again by a
// rollback: v's report is stale, a re-check gives a new digest, and the old approval counts for nothing.
func TestLifecycleAnOldApprovalDoesNotReviveAfterARollback(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("bob", v) != 201 {
		t.Fatal("approve")
	}
	digest := func() string {
		var s string
		if err := l.db.QueryRow(context.Background(), `SELECT report_digest FROM policy_versions WHERE id = $1`, v).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	d0 := digest()
	v1 := l.head()
	if _, code := l.ship("ann", docOf(metaOne, `[`+rowA+`,`+rowD+`]`), "ann"); code != 200 { // B in force
		t.Fatalf("B: %d", code)
	}
	if code, out := l.move("ann", v1, "check"); code != 200 { // the rollback to A
		t.Fatalf("re-check of A: %d %s", code, out)
	}
	if l.approve("ann", v1) != 201 {
		t.Fatal("approve the rollback")
	}
	if code, out := l.move("ann", v1, "activate"); code != 200 || l.head() != v1 {
		t.Fatalf("rollback: %d %s", code, out)
	}
	if code, _ := l.move("ann", v, "activate"); code == 200 {
		t.Fatal("v activated on a report made before two activations")
	}
	_, _, etag := l.get("ann", "/policy_versions/"+v)
	if code, out := l.do("ann", "PATCH", "/policy_versions/"+v, `{}`, "If-Match", etag); code != 200 { // a re-check of a checked version
		t.Fatalf("re-check: %d %s", code, out)
	}
	if digest() == d0 {
		t.Fatal("the same report digest after the version in force came back: an old approval is alive again")
	}
	if code, _ := l.move("ann", v, "activate"); code == 200 {
		t.Fatal("v activated on an approval of an older digest")
	}
}

// To approve a draft, a discarded version or the active one is a refusal every time, never a server error.
func TestLifecycleApprovingWhatIsNotCheckedIsAlwaysARefusal(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	draft := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	gone := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowD+`]`))
	if code, _ := l.move("ann", gone, "discard"); code != 200 {
		t.Fatal("discard")
	}
	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		for _, id := range []string{draft, gone, l.head()} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, _ := l.do("ann", "POST", "/policy_approvals", `{"policy_version_id":"`+id+`","reason":"r"}`)
				mu.Lock()
				codes[c]++
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	if len(codes) != 1 || codes[403] != 300 {
		t.Fatalf("answers: %v", codes)
	}
}

// A population that is missing, wrong or empty never lets a change in; a second, different one is refused at setup.
func TestLifecycleThePopulationFailsClosedAndIsWiredOnce(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	next := docOf(metaOne, `[`+rowA+`,`+rowB+`]`)
	for name, f := range map[string]Population{
		"an error": func(context.Context) ([]lifecycle.Present, error) { return nil, errors.New("down") },
		"empty":    func(context.Context) ([]lifecycle.Present, error) { return nil, nil },
	} {
		setPopulation(t, f)
		if _, code := l.ship("ann", next, "ann"); code == 200 {
			t.Fatalf("activated with a population that is %s", name)
		}
	}
	setPopulation(t, func(context.Context) ([]lifecycle.Present, error) { return people() })
	if err := WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return nil, nil }); err == nil {
		t.Fatal("a second app counted other people")
	}
	if _, code := l.ship("ann", next, "ann"); code != 200 {
		t.Fatalf("a refused attempt changed the population: %d", code)
	}
}

// The seed needs an empty head and an empty trail: a head emptied by hand is refused by the database, and with the trigger off the seed
// still finds the trail.
func TestLifecycleTheSeedNeedsAnEmptyTrailToo(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	if _, err := l.db.Exec(ctx, `UPDATE policy_head SET active_id = NULL`); err == nil {
		t.Fatal("a head that names a version was emptied")
	}
	for _, q := range []string{`ALTER TABLE policy_head DISABLE TRIGGER USER`, `UPDATE policy_head SET active_id = NULL`, `ALTER TABLE policy_head ENABLE TRIGGER USER`} {
		if _, err := l.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := Seed(ctx, tx, []byte(docOf(metaOne, `[`+rowA+`]`)), "again"); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("the seed over a history: %v", err)
	}
}

// The head's copy of the chain follows every trail row written (by hand too), and a re-check after each activation has a digest of its own.
func TestLifecycleTheReportDigestChangesAfterEveryActivation(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	digest := func() string {
		_, _, etag := l.get("ann", "/policy_versions/"+v)
		if code, out := l.do("ann", "PATCH", "/policy_versions/"+v, `{}`, "If-Match", etag); code != 200 {
			t.Fatalf("re-check: %d %s", code, out)
		}
		var s string
		if err := l.db.QueryRow(ctx, `SELECT report_digest FROM policy_versions WHERE id = $1`, v).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	seen := map[string]bool{digest(): true}
	one := l.head()
	for _, doc := range []string{docOf(metaOne, `[`+rowA+`,`+rowD+`]`), docOf(metaOne, `[`+rowA+`]`)} {
		if _, code := l.ship("ann", doc, "ann"); code != 200 {
			t.Fatalf("activate: %d", code)
		}
		d := digest()
		if seen[d] {
			t.Fatal("a re-check after an activation has a digest an earlier check had")
		}
		seen[d] = true
	}
	if code, _ := l.move("ann", one, "check"); code != 200 { // the rollback to the first version: the version in force is an earlier one again
		t.Fatal("re-check of the first version")
	}
	l.approve("ann", one)
	if code, out := l.move("ann", one, "activate"); code != 200 {
		t.Fatalf("rollback: %d %s", code, out)
	}
	if d := digest(); seen[d] {
		t.Fatal("the digest after a rollback is one of an earlier world")
	}
	// a trail row written by hand moves the head's copy at once
	if _, err := l.db.Exec(ctx, `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id)
		SELECT gen_random_uuid(), 1, now(), now(), 'activate', 'by hand', 'op', id FROM policy_versions WHERE status = 'retired' LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	var head, last string
	if err := l.db.QueryRow(ctx, `SELECT trail_hash, (SELECT hash FROM policy_activations ORDER BY seq DESC LIMIT 1) FROM policy_head`).Scan(&head, &last); err != nil || head == "" || head != last {
		t.Fatalf("the head's copy of the chain %q is not the last trail row %q (%v)", head, last, err)
	}
}
