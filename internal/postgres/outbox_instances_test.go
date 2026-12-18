// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// Tests of the registry of the instances, z0_outbox_instances (W6-OR, the Go-musts of Instances.lean, numbered as there).

// entry is the handlers and the heartbeat of the instance of s; ok is false when it has no entry.
func (a admin) entry(s *postgres.Store) (handlers []string, beat time.Time, ok bool) {
	a.t.Helper()
	err := a.db.QueryRow(a.t.Context(), `SELECT handlers, beat_at FROM z0_outbox_instances WHERE id = $1::uuid`, s.InstanceForTest()).Scan(&handlers, &beat)
	return handlers, beat, err == nil
}

// claimBy is a claim of handler by a runner of the instance of s, at the Go instant now (the runner's clock; liveness never reads it).
func (a admin) claimBy(s *postgres.Store, runner, handler string, now time.Time) (m model.Message, ok bool) {
	a.t.Helper()
	if err := s.ReadCommitted(a.t.Context(), func(tx model.OutboxTx) (err error) {
		m, ok, err = testdb.Claim(tx, runner, handler, now, time.Minute)
		return err
	}); err != nil {
		a.t.Fatal(err)
	}
	return m, ok
}

// Must 2 (Instances.go_clock_behind_loses): a heartbeat is one upsert whose beat_at is PostgreSQL's now(), never a Go time: it lies between two
// readings of the database's clock around it, and a second beat replaces the handlers and moves beat_at.
func TestTheHeartbeatIsTheDatabaseClock(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	s := a.instance()
	var before, after time.Time
	if err := a.db.QueryRow(t.Context(), `SELECT now()`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := s.Beat(t.Context(), []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT now()`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	hs, beat, ok := a.entry(s)
	if !ok || !slices.Equal(hs, []string{"h1", "h2"}) || beat.Before(before) || beat.After(after) {
		t.Fatalf("the entry after a beat: %v %v (there %v), want [h1 h2] between %v and %v", hs, beat, ok, before, after)
	}
	a.age(s, longDead)
	if err := s.Beat(t.Context(), []string{"h1"}); err != nil {
		t.Fatal(err)
	}
	if hs, again, _ := a.entry(s); !slices.Equal(hs, []string{"h1"}) || !again.After(beat.Add(-longDead)) || again.Before(before) {
		t.Errorf("the entry after a second beat: %v %v, want [h1] and a fresh beat_at", hs, again)
	}
	var n int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox_instances WHERE id = $1::uuid`, s.InstanceForTest()).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d entries of one instance (%v), want 1: the beat is an upsert", n, err)
	}
}

// Must 5 (Instances.unfenced_claim_never_orphan, the fence runsLive): a runner claims only while its own instance is live and runs the handler.
// With its beat B and a second old it claims nothing and the row is unchanged, though another live instance runs the handler; with a fresh beat
// that does not name the handler, nothing; after a beat that names it, it claims.
func TestAClaimIsFencedByItsOwnLiveInstance(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, ids := a.rows("pending", "h")
	was := a.snap(ids[0])
	a.age(a.st, model.InstanceLive+time.Second)
	a.instance("h") // another instance runs "h": it does not open the fence of this one
	if _, ok := a.claimBy(a.st, "r1", "h", time.Now().Add(time.Hour)); ok || a.snap(ids[0]) != was {
		t.Fatalf("a claim of an instance whose beat is B and a second old took the row (%v) or changed it", ok)
	}
	if err := a.st.Beat(t.Context(), []string{"g"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.claimBy(a.st, "r1", "h", time.Now().Add(time.Hour)); ok || a.snap(ids[0]) != was {
		t.Fatalf("a claim of h by an instance that runs g took the row (%v) or changed it", ok)
	}
	if err := a.st.Beat(t.Context(), []string{"g", "h"}); err != nil {
		t.Fatal(err)
	}
	if m, ok := a.claimBy(a.st, "r1", "h", time.Now().Add(time.Hour)); !ok || m.Attempts != 1 || m.ClaimedBy != "r1" {
		t.Errorf("a claim after a beat that names h: %+v %v, want the row at attempt 1", m, ok)
	}
}

// Must 6 (Instances.live_instance_keeps_row, per_instance_orphan_loses, orphan_within_bound, start_guard_never_orphan): the orphan is the
// deployment's. A {h1, h2} and B {h1}: a pending h2 row is 409 whichever instance serves the discard (B does not run h2, but A does); with A's beat
// long past B the same discard by B deletes it, though the row was written after B's first beat; with no live instance and a lease that ends in
// the future the discard is 409 and keeps claimed_by, attempts and claimed_until.
func TestTheOrphanIsTheDeployments(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.age(a.st, longDead) // the admin's own instance is out of the way
	ia, ib := a.instance("h1", "h2"), a.instance("h1")
	_, ids := a.rows("pending", "h2")
	was := a.snap(ids[0])
	for name, s := range map[string]*postgres.Store{"A": ia, "B": ib, "an instance with no entry": a.instance()} {
		if err := s.Discard(t.Context(), a.judged(ids[0])); !errors.Is(err, postgres.ErrOutboxNotDead) || a.snap(ids[0]) != was {
			t.Errorf("discard of a row of h2 that A runs, served by %s: %v, want ErrOutboxNotDead and the row kept", name, err)
		}
	}
	a.age(ia, longDead)
	if err := ib.Discard(t.Context(), a.judged(ids[0])); err != nil || a.statusOf(ids[0]) != "gone" {
		t.Errorf("discard of the row of h2 once A is not live: %v, now %s, want it deleted", err, a.statusOf(ids[0]))
	}
	_, held := a.rows("claimed", "h2") // claimed by r1 until an hour from now
	was = a.snap(held[0])
	if err := ib.Discard(t.Context(), a.judged(held[0])); !errors.Is(err, postgres.ErrOutboxNotDead) || a.snap(held[0]) != was {
		t.Errorf("discard of a row of h2 inside its lease with no live instance of h2: %v, want ErrOutboxNotDead and the claim kept (%s)", err, a.snap(held[0]))
	}
}

// Must 7 (Instances.restart_changed_set): A runs {h1, h2} and restarts as A' with {h1}. After a graceful stop (Leave) a pending h2 row is
// discarded at once and an h1 row is 409; after a crash (no Leave) the h2 row is 409 until A's last beat is past B, then deleted.
func TestARestartWithAnotherHandlerSet(t *testing.T) {
	t.Parallel()
	for _, graceful := range []bool{true, false} {
		a := newAdmin(t)
		a.age(a.st, longDead)
		ia := a.instance("h1", "h2")
		_, h1 := a.rows("pending", "h1")
		_, h2 := a.rows("pending", "h2")
		if graceful {
			if err := ia.Leave(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, _, ok := a.entry(ia); ok {
				t.Fatalf("the entry of A is there after its Leave")
			}
		}
		next := a.instance("h1") // A', a fresh process
		if err := next.Discard(t.Context(), a.judged(h1[0])); !errors.Is(err, postgres.ErrOutboxNotDead) {
			t.Errorf("graceful %v: discard of a pending h1 row, which A' runs: %v, want ErrOutboxNotDead", graceful, err)
		}
		if !graceful {
			if err := next.Discard(t.Context(), a.judged(h2[0])); !errors.Is(err, postgres.ErrOutboxNotDead) {
				t.Errorf("after a crash: discard of the h2 row while A's beat is fresh: %v, want ErrOutboxNotDead", err)
			}
			a.age(ia, longDead)
		}
		if err := next.Discard(t.Context(), a.judged(h2[0])); err != nil || a.statusOf(h2[0]) != "gone" {
			t.Errorf("graceful %v: discard of the h2 row that no live instance runs: %v, now %s", graceful, err, a.statusOf(h2[0]))
		}
	}
}

// Must 8 (Instances.dead_claim_released, taken_once): a row claimed by a runner of an instance whose beat is long past B, its lease over: that
// instance's runner claims nothing, a runner of a live instance that runs the handler takes it (one more attempt, its own claimed_by, a lease from
// its claim); and with no live instance of the handler the discard deletes such a row.
func TestADeadInstancesClaimIsReleased(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.age(a.st, longDead)
	dead := a.instance("h")
	_, ids := a.rows("claimed", "h") // claimed by r1, attempts 3
	a.expire(ids[0])
	a.age(dead, longDead)
	now := time.Now()
	if _, ok := a.claimBy(dead, "r-dead", "h", now); ok {
		t.Fatalf("a runner of an instance that is not live claimed the row")
	}
	live := a.instance("h")
	m, ok := a.claimBy(live, "r-live", "h", now)
	if !ok || m.Attempts != 4 || m.ClaimedBy != "r-live" || m.ClaimedUntil.Sub(now.Add(time.Minute)).Abs() > time.Millisecond {
		t.Fatalf("the claim of a live instance: %+v %v, want attempt 4, claimed by r-live until %v", m, ok, now.Add(time.Minute))
	}
	_, other := a.rows("claimed", "h")
	a.expire(other[0])
	a.age(live, longDead)
	if err := a.st.Discard(t.Context(), a.judged(other[0])); err != nil || a.statusOf(other[0]) != "gone" {
		t.Errorf("discard of an expired claim of h with no live instance of h: %v, now %s", err, a.statusOf(other[0]))
	}
}

// Must 10: claimSQL is the one statement of the repository that writes claimed_until other than to NULL (so every future lease is fenced by a
// live instance; an extend of a lease, if one is built, carries the same fence). Every non-test Go file from the repository's root is read: the
// root package, internal, the contribs and the examples.
func TestOnlyTheClaimWritesAFutureLease(t *testing.T) {
	t.Parallel()
	set := regexp.MustCompile(`claimed_until\s*=\s*([^\s,)]+)`)
	var future []string
	n := 0
	err := filepath.WalkDir(filepath.Join("..", ".."), func(f string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules"):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go"):
			return nil
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		n++
		for _, m := range set.FindAllStringSubmatch(string(b), -1) {
			if m[1] != "NULL" {
				future = append(future, f+": "+m[0])
			}
		}
		return nil
	})
	if err != nil || n < 100 {
		t.Fatalf("read %d Go files from the root (%v): the walk missed the repository", n, err)
	}
	if len(future) != 1 || !strings.Contains(postgres.ClaimSQLForTest(), "claimed_until = $2") || !strings.Contains(postgres.ClaimSQLForTest(), "beat_at >= now()") {
		t.Errorf("the statements that write claimed_until other than NULL: %v, want the one of claimSQL, fenced", future)
	}
}

// Must 11 (Instances.purge_keeps_live): the prune deletes the entries whose beat is older than K, one statement, and keeps the others, an entry
// that is no longer live but younger than K included.
func TestThePruneDeletesOnlyEntriesOlderThanK(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	old, stale := a.instance("h"), a.instance("h")
	a.age(old, model.InstanceKeep+time.Minute)
	a.age(stale, model.InstanceLive+time.Minute)
	var n int
	if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) { n, err = tx.PruneInstances(); return err }); err != nil || n != 1 {
		t.Fatalf("the prune deleted %d entries (%v), want 1", n, err)
	}
	for s, want := range map[*postgres.Store]bool{old: false, stale: true, a.st: true} {
		if _, _, ok := a.entry(s); ok != want {
			t.Errorf("the entry of %s is there %v after the prune, want %v", s.InstanceForTest(), ok, want)
		}
	}
}
