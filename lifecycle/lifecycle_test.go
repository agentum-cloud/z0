// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package lifecycle_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

func rules(need int, apart bool, moves ...string) lifecycle.ClassRule {
	return lifecycle.ClassRule{Need: need, Apart: apart, Moves: moves}
}

func meta(who, personOnly []string, widens lifecycle.ClassRule) lifecycle.Meta {
	all := rules(1, false, "policy.approve", "policy.activate")
	return lifecycle.Meta{Who: who, PersonOnly: personOnly, Classes: map[lifecycle.Class]lifecycle.ClassRule{
		lifecycle.ClassOrdinary: all, lifecycle.ClassNarrows: all, lifecycle.ClassWidens: widens, lifecycle.ClassMeta: all}}
}

func person(a string) lifecycle.Principal { return lifecycle.Principal{Actor: a, Kind: z0.KindPerson} }

func TestLifecycleJudgeTheOneEvaluation(t *testing.T) {
	all := rules(1, false, "policy.approve", "policy.activate")
	m := meta(nil, nil, all)
	bot := lifecycle.Principal{Actor: "bot", Kind: z0.KindAgent}
	viaBot := lifecycle.Principal{Actor: "ann", Via: "bot", Kind: z0.KindPerson}
	apart := meta(nil, nil, rules(1, true, "policy.approve", "policy.activate"))
	personsOnly := meta(nil, []string{"policy.approve"}, all)
	w := []z0.Author{{Actor: "ann", Via: "bot"}}
	for name, tc := range map[string]struct {
		m    lifecycle.Meta
		move string
		mod  string
		p    lifecycle.Principal
		w    []z0.Author
		ok   bool
	}{
		"a person":                       {m, "policy.approve", "policy", person("ann"), nil, true},
		"unknown is refused":             {m, "policy.approve", "policy", lifecycle.Principal{Actor: "x"}, nil, false},
		"system is refused":              {m, "policy.approve", "policy", lifecycle.Principal{Actor: "x", Kind: z0.KindSystem}, nil, false},
		"no actor is refused":            {m, "policy.approve", "policy", lifecycle.Principal{Kind: z0.KindPerson}, nil, false},
		"another module's move":          {m, "settings.approve", "policy", person("ann"), nil, false},
		"a move the class does not list": {meta(nil, nil, rules(1, false, "policy.activate")), "policy.approve", "policy", person("ann"), nil, false},
		"who names the actor":            {meta([]string{"ann"}, nil, all), "policy.approve", "policy", person("ann"), nil, true},
		"who does not name the actor":    {meta([]string{"ann"}, nil, all), "policy.approve", "policy", person("bob"), nil, false},
		"who is empty: no one":           {meta([]string{}, nil, all), "policy.approve", "policy", person("ann"), nil, false},
		"a person-only move, a person":   {personsOnly, "policy.approve", "policy", person("ann"), nil, true},
		"a person-only move, an agent":   {personsOnly, "policy.approve", "policy", bot, nil, false},
		"a person-only move, via agent":  {personsOnly, "policy.approve", "policy", viaBot, nil, false},
		"apart: the writer":              {apart, "policy.approve", "policy", person("ann"), w, false},
		"apart: a stranger":              {apart, "policy.approve", "policy", person("bob"), w, true},
		"apart: the agent of a writer":   {apart, "policy.approve", "policy", lifecycle.Principal{Actor: "bob", Via: "bot", Kind: z0.KindPerson}, w, false},
		"apart is for approving only":    {apart, "policy.activate", "policy", person("ann"), w, true},
	} {
		if got := lifecycle.Judge(tc.m, lifecycle.ClassWidens, tc.move, tc.mod, tc.p, tc.w) == nil; got != tc.ok {
			t.Errorf("%s: allowed %v, want %v", name, got, tc.ok)
		}
	}
}

// Apart holds for the confirm of a setting as for the approval of a version: the confirmer is none of the proposers; a reject and an activation
// are not asked apart.
func TestLifecycleApartHoldsForAConfirm(t *testing.T) {
	moves := []string{"settings.confirm", "settings.reject"}
	m := lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{lifecycle.ClassOrdinary: rules(1, true, moves...)}}
	w := []z0.Author{{Actor: "ann"}}
	for name, tc := range map[string]struct {
		move string
		p    lifecycle.Principal
		ok   bool
	}{
		"the proposer confirms": {"settings.confirm", person("ann"), false},
		"a stranger confirms":   {"settings.confirm", person("bob"), true},
		"the proposer rejects":  {"settings.reject", person("ann"), true},
	} {
		if got := lifecycle.Judge(m, lifecycle.ClassOrdinary, tc.move, "settings", tc.p, w) == nil; got != tc.ok {
			t.Errorf("%s: allowed %v, want %v", name, got, tc.ok)
		}
	}
	if lifecycle.Judge(m, lifecycle.ClassOrdinary, "settings.confirm", "policy", person("bob"), w) == nil {
		t.Error("a settings move was judged as a decision of the policy module")
	}
}

func TestLifecycleConfirmationsCountDistinctActors(t *testing.T) {
	m := meta(nil, nil, rules(2, false, "policy.approve", "policy.activate"))
	as := []lifecycle.Approval{person("ann"), {Actor: "ann", Via: "bot", Kind: z0.KindPerson}, person("bob"), {Actor: "x"}}
	if got := lifecycle.Confirmations(m, lifecycle.ClassWidens, "policy", as, nil); got != 2 {
		t.Fatalf("%d, want 2 (ann twice counts once, an unknown kind never)", got)
	}
	if lifecycle.Need(meta(nil, nil, rules(0, false)), lifecycle.ClassWidens) != 1 {
		t.Fatal("a class that needs 0 still needs an approval")
	}
}

func TestLifecycleLockOutCountsWhoCanDecide(t *testing.T) {
	people := []lifecycle.Present{person("ann"), person("bob"), {Actor: "bot", Kind: z0.KindAgent}}
	ok := rules(2, false, "policy.approve", "policy.activate")
	if err := lifecycle.LockOut(meta(nil, nil, ok), "policy", people); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]lifecycle.Meta{
		"need more than present": meta(nil, nil, rules(4, false, "policy.approve", "policy.activate")),
		"apart takes one more":   meta(nil, nil, rules(3, true, "policy.approve", "policy.activate")),
		"persons only":           meta(nil, []string{"policy.approve"}, rules(3, false, "policy.approve", "policy.activate")),
		"who names no one":       meta([]string{"zed"}, nil, ok),
		"no move activates":      meta(nil, nil, rules(1, false, "policy.approve")),
		"no move approves":       meta(nil, nil, rules(1, false, "policy.activate")),
	} {
		if lifecycle.LockOut(m, "policy", people) == nil {
			t.Errorf("%s: the lock-out was not found", name)
		}
	}
	if lifecycle.LockOut(meta(nil, nil, ok), "policy", nil) == nil {
		t.Error("nobody present")
	}
}

func TestLifecycleClassifyFailsClosedToWidening(t *testing.T) {
	is := func(c lifecycle.Class, ok bool) lifecycle.Classifier {
		return func(_, _ []byte) (lifecycle.Class, bool) { return c, ok }
	}
	for name, tc := range map[string]struct {
		f    lifecycle.Classifier
		want lifecycle.Class
	}{
		"no classifier":   {nil, lifecycle.ClassWidens},
		"a proof":         {is(lifecycle.ClassNarrows, true), lifecycle.ClassNarrows},
		"no proof":        {is(lifecycle.ClassNarrows, false), lifecycle.ClassWidens},
		"a stray class":   {is("free", true), lifecycle.ClassWidens},
		"a meta change":   {is(lifecycle.ClassMeta, true), lifecycle.ClassMeta},
		"an ordinary one": {is(lifecycle.ClassOrdinary, true), lifecycle.ClassOrdinary},
	} {
		if got := lifecycle.Classify(tc.f, nil, nil); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestLifecycleTrailHashCoversEveryFieldButTheChain(t *testing.T) {
	base := lifecycle.TrailRow{Seq: 1, Version: "v", From: "f", Kind: "activate", Actor: "ann", ActorKind: "person", Via: "bot", Digest: "d", ReportDigest: "r", Reason: "why", RequestID: "q"}
	sum := base.Sum("")
	for name, mut := range map[string]func(r *lifecycle.TrailRow){
		"seq": func(r *lifecycle.TrailRow) { r.Seq = 2 }, "version": func(r *lifecycle.TrailRow) { r.Version = "w" }, "from": func(r *lifecycle.TrailRow) { r.From = "g" },
		"kind": func(r *lifecycle.TrailRow) { r.Kind = "rollback" }, "actor": func(r *lifecycle.TrailRow) { r.Actor = "bob" },
		"actor kind": func(r *lifecycle.TrailRow) { r.ActorKind = "agent" }, "via": func(r *lifecycle.TrailRow) { r.Via = "" },
		"digest": func(r *lifecycle.TrailRow) { r.Digest = "e" }, "report digest": func(r *lifecycle.TrailRow) { r.ReportDigest = "s" },
		"reason": func(r *lifecycle.TrailRow) { r.Reason = "x" }, "request id": func(r *lifecycle.TrailRow) { r.RequestID = "z" },
		"acknowledged": func(r *lifecycle.TrailRow) { r.Acknowledged = "may_lock_out" },
	} {
		r := base
		mut(&r)
		if r.Sum("") == sum {
			t.Errorf("a change of %s leaves the hash", name)
		}
	}
	if base.Sum("p") == sum {
		t.Error("the chain is not in the hash")
	}
	a := base
	a.Hash = a.Sum("")
	b := lifecycle.TrailRow{Seq: 2, Version: "w", Kind: "activate", PrevHash: a.Hash}
	b.Hash = b.Sum(a.Hash)
	if err := lifecycle.VerifyTrail([]lifecycle.TrailRow{a, b}); err != nil {
		t.Fatal(err)
	}
	a.Reason = "changed"
	if lifecycle.VerifyTrail([]lifecycle.TrailRow{a, b}) == nil {
		t.Fatal("a changed row was not found")
	}
	if lifecycle.VerifyTrail([]lifecycle.TrailRow{b}) == nil {
		t.Fatal("a trail that starts at a row that names a hash was not found")
	}
}

// Completable is the lock-out of this change: its writers are known, so the ones that act through them are them. LockOutWith asks, besides,
// whether one more present principal as its writer would leave a class short.
func TestLifecycleCompletableCountsTheWritersThroughTheirChains(t *testing.T) {
	two := func(apart bool) lifecycle.Meta {
		cr := lifecycle.ClassRule{Need: 1, Moves: []string{"policy.approve", "policy.activate"}}
		w := lifecycle.ClassRule{Need: 2, Apart: apart, Moves: cr.Moves}
		return lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{lifecycle.ClassOrdinary: cr, lifecycle.ClassNarrows: cr, lifecycle.ClassWidens: w, lifecycle.ClassMeta: cr}}
	}
	ann := lifecycle.Present{Actor: "ann", Kind: z0.KindPerson}
	bob := lifecycle.Present{Actor: "bob", Kind: z0.KindPerson}
	botForAnn := lifecycle.Present{Actor: "bot", Via: "ann", Kind: z0.KindAgent}
	writers := []z0.Author{{Actor: "ann"}}
	if err := lifecycle.Completable(two(true), "policy", []lifecycle.Present{ann, botForAnn}, writers); err == nil {
		t.Error("an agent that acts for the writer was counted as a second approver")
	}
	if err := lifecycle.Completable(two(true), "policy", []lifecycle.Present{ann, bob}, writers); err == nil {
		t.Error("two approvers apart from the writer, one present")
	}
	if err := lifecycle.Completable(two(false), "policy", []lifecycle.Present{ann, bob}, writers); err != nil {
		t.Errorf("not apart: %v", err)
	}
	three := []lifecycle.Present{ann, bob, {Actor: "cat", Kind: z0.KindPerson}}
	if err := lifecycle.Completable(two(true), "policy", three, writers); err != nil {
		t.Errorf("bob and cat complete it: %v", err)
	}
	if err := lifecycle.LockOutWith(two(true), "policy", three, writers); err == nil {
		t.Error("one more writer (bob) leaves cat alone: the next change may lock out")
	}
	if err := lifecycle.LockOutWith(two(true), "policy", append(three, lifecycle.Present{Actor: "dan", Kind: z0.KindPerson}), writers); err != nil {
		t.Errorf("three apart from the writer survive one more: %v", err)
	}
	if err := lifecycle.LockOut(two(true), "policy", []lifecycle.Present{ann, bob}); err == nil {
		t.Error("LockOut is LockOutWith with no writer: a writer of the next change still leaves one approver")
	}
}
