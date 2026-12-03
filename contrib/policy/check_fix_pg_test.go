// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

func populationOfPresent(ps ...lifecycle.Present) Population {
	return func(context.Context) ([]lifecycle.Present, error) { return ps, nil }
}

// four classes that list approve and activate only, with acknowledging kept to persons who act for themselves.
const metaNoAckMove = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]},
 "narrows":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]},
 "widens":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]},
 "meta":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]}},"person_only":["policy.acknowledge"]}`

func TestCheckFixAnAgentCannotAcknowledgeWhenNoClassListsTheMove(t *testing.T) {
	l := newLC(t, docOf(metaNoAckMove, `[`+rowA+`]`))
	setPopulation(t, populationOfPresent(person("ann"), lifecycle.Present{Actor: "bot", Via: "ann", Kind: z0.KindAgent}, person("bob"), person("cat")))
	v2 := l.propose("ann", docOf(ackMeta(3, true), `[`+rowA+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 || !strings.Contains(out, "may_lock_out") {
		t.Fatalf("check: %d", code)
	}
	if l.approve("ann", v2) != 201 {
		t.Fatal("approve")
	}
	for _, tok := range []string{"bot", "ann"} {
		code, out := l.moveWith(tok, v2, "activate", `{"acknowledge":["may_lock_out"]}`)
		if code != 422 || !strings.Contains(out, "lists policy.acknowledge") {
			t.Fatalf("%s acknowledged with no class listing the move: %d %s", tok, code, out)
		}
	}
	if l.status(v2) != StatusChecked || !reflect.DeepEqual(l.acknowledged(), []string{""}) {
		t.Fatalf("a refused acknowledgement changed something: %s %v", l.status(v2), l.acknowledged())
	}
}

func TestCheckFixTheReportDoesNotDependOnWhoWroteTheVersion(t *testing.T) {
	l := newLC(t, docOf(ackMeta(1, true), `[`+rowA+`]`))
	setPopulation(t, populationOfPresent(person("ann"), person("bob"), person("cat")))
	// Ann drafts, Bob checks (a write of the version), Cat approves and activates: the writers grew, the report did not change
	v2 := l.propose("ann", docOf(ackMeta(1, true), `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("bob", v2, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("cat", v2) != 201 {
		t.Fatal("approve")
	}
	if code, out := l.move("cat", v2, "activate"); code != 200 {
		t.Fatalf("the ordinary flow cannot be activated: %d %s", code, out)
	}
}

func TestCheckFixARollbackIsNotALockOutBecauseOthersWroteTheVersion(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	setPopulation(t, populationOfPresent(person("ann"), person("bob"), person("cat")))
	twoApart := ackMeta(2, true)
	v2, code := l.ship("ann", docOf(twoApart, `[`+rowA+`]`), "ann")
	if code != 200 {
		t.Fatalf("v2: %d", code)
	}
	// Bob writes v3, Ann and Cat approve it, Cat activates it: v2 is retired by Cat's step, and Ann and Cat are among its writers
	if _, code := l.ship("bob", docOf(twoApart, `[`+rowA+`,`+rowB+`]`), "ann", "cat"); code != 200 {
		t.Fatalf("v3: %d", code)
	}
	if l.status(v2) != StatusRetired {
		t.Fatalf("v2: %s", l.status(v2))
	}
	if code, out := l.move("bob", v2, "check"); code != 200 {
		t.Fatalf("a document that was in force a minute ago locks out: %d %s", code, out)
	}
}

func TestCheckFixTheAuditProbeStillLocksOutAtTheCheck(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	setPopulation(t, populationOfPresent(person("ann"), lifecycle.Present{Actor: "ai7", Via: "ann", Kind: z0.KindAgent}))
	v := l.propose("ann", docOf(ackMeta(1, true), `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 422 || !strings.Contains(out, "lock_out") {
		t.Fatalf("Ana and her AI under four eyes: %d %s", code, out)
	}
	if l.status(v) != StatusDraft || (l.reportOf(v) != "" && l.reportOf(v) != "null") {
		t.Fatalf("a refused check stored something: %s", l.status(v))
	}
}

func TestCheckFixOnlyTheFindingsTheReportHasAreAcknowledgedAndRecorded(t *testing.T) {
	l := newLC(t, docOf(ackMeta(1, false), `[`+rowA+`]`))
	v2 := l.propose("ann", docOf(ackMeta(1, false), `[`+strings.Replace(rowA, `"title":"A"`, `"title":"A, reworded"`, 1)+`]`)) // words only: nothing to acknowledge
	if code, out := l.move("ann", v2, "check"); code != 200 || strings.Contains(out, `"code":"may_lock_out"`) {
		t.Fatalf("check: %d", code)
	}
	if l.approve("ann", v2) != 201 {
		t.Fatal("approve")
	}
	// the agent may not acknowledge, but the report has nothing to acknowledge: the activation is not refused for it and the trail records nothing
	if code, out := l.moveWith("bot", v2, "activate", `{"acknowledge":["may_lock_out"]}`); code != 200 {
		t.Fatalf("a clean activation was refused for an acknowledgement it did not need: %d %s", code, out)
	}
	if got := l.acknowledged(); !reflect.DeepEqual(got, []string{"", ""}) {
		t.Fatalf("the trail records a finding the report did not have: %v", got)
	}
}

func TestCheckFixAnActivationWithAPopulationThatChangedAfterTheCheckIsRefused(t *testing.T) {
	for name, pop := range map[string]Population{
		"errors":      func(context.Context) ([]lifecycle.Present, error) { return nil, errors.New("down") },
		"empty":       func(context.Context) ([]lifecycle.Present, error) { return nil, nil },
		"only one":    populationOfPresent(person("ann")),
		"only an AI":  populationOfPresent(lifecycle.Present{Actor: "bot", Kind: z0.KindAgent}),
		"two persons": populationOfPresent(person("ann"), person("bob")),
	} {
		l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
		v := l.propose("ann", docOf(ackMeta(2, true), `[`+rowA+`]`))
		if code, out := l.move("ann", v, "check"); code != 200 {
			t.Fatalf("%s: check with a good population: %d %s", name, code, out)
		}
		if l.approve("ann", v) != 201 {
			t.Fatal("approve")
		}
		setPopulation(t, pop)
		if code, _ := l.moveWith("ann", v, "activate", `{"acknowledge":["may_lock_out"]}`); code == 200 {
			t.Fatalf("%s: activated with a population that the document locks out", name)
		}
		if l.status(v) != StatusChecked {
			t.Fatalf("%s: a refused activation changed the version: %s", name, l.status(v))
		}
	}
}

func TestCheckFixTheCheckAndTheActivationAgreeOnTheLockOut(t *testing.T) {
	cases := map[string]struct {
		m      lifecycle.Meta
		people []lifecycle.Present
	}{
		"clean":                 {runMeta(2, true, nil, nil), []lifecycle.Present{person("ann"), person("bob"), person("cat")}},
		"may lock out":          {runMeta(3, true, nil, nil), []lifecycle.Present{person("ann"), {Actor: "bot", Via: "ann", Kind: z0.KindAgent}, person("bob"), person("cat")}},
		"locks out":             {runMeta(2, true, nil, nil), []lifecycle.Present{person("ann"), person("bob")}},
		"nobody":                {runMeta(1, false, nil, nil), nil},
		"not apart, one person": {runMeta(1, false, nil, nil), []lifecycle.Present{person("ann")}},
		"who absent":            {runMeta(1, false, []string{"zed"}, nil), []lifecycle.Present{person("ann")}},
	}
	for name, c := range cases {
		fs := lockOutFindings(c.m, c.people)
		if lifecycle.LockOut(c.m, module, c.people) == nil != (len(fs) == 0) {
			t.Fatalf("%s: LockOut says %v, the check says %v", name, lifecycle.LockOut(c.m, module, c.people), fs)
		}
	}
}

func TestCheckFixBlockedByKeepsOnlyTheBlockingCodesTheReportHas(t *testing.T) {
	f := func(code, sev string) any { return map[string]any{"code": code, "severity": sev} }
	rep := map[string]any{"findings": []any{f("widens", sevBlocks), f("narrows", sevInforms), f("lock_out", sevRefuses)}}
	if got := blockedBy(rep, []string{"may_lock_out", "widens", "narrows", "lock_out"}); !reflect.DeepEqual(got, []string{"widens"}) {
		t.Fatalf("%v", got)
	}
	if got := blockedBy(map[string]any{"findings": []any{}}, []string{"may_lock_out"}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}
