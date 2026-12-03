// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A change the check says widens is activated only when the activation names the code, by a principal the meta rows let acknowledge; an
// ordinary change and a narrowing need nothing.

func TestCheckGateAWideningActivationIsRefusedWithoutItsCodeAndRecordsTheCodeWhenAcknowledged(t *testing.T) {
	l := newLC(t, docOf(ackMeta(1, false), `[`+rowA+`]`))
	v2 := l.propose("ann", docOf(ackMeta(1, false), `[`+rowA+`,`+rowB+`]`)) // rowB admits update: wider
	if code, out := l.move("ann", v2, "check"); code != 200 || !strings.Contains(out, `"widening":"widens"`) {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("ann", v2) != 201 {
		t.Fatal("approve")
	}
	if code, out := l.moveWith("ann", v2, "activate", `{}`); code != 422 || !strings.Contains(out, "widens") {
		t.Fatalf("a widening activated with no acknowledgement: %d %s", code, out)
	}
	if code, _ := l.moveWith("ann", v2, "activate", `{"acknowledge":["may_lock_out"]}`); code != 422 {
		t.Fatal("the acknowledgement of another code cleared a widening")
	}
	if code, out := l.moveWith("bot", v2, "activate", `{"acknowledge":["widens"]}`); code != 422 || !strings.Contains(out, "may not acknowledge") {
		t.Fatalf("an agent acknowledged a widening: %d %s", code, out)
	}
	if l.status(v2) != StatusChecked {
		t.Fatalf("a refused activation changed the version: %s", l.status(v2))
	}
	if code, out := l.moveWith("ann", v2, "activate", `{"acknowledge":["widens"]}`); code != 200 {
		t.Fatalf("a widening acknowledged by a person: %d %s", code, out)
	}
	if got := l.acknowledged(); !reflect.DeepEqual(got, []string{"", "widens"}) {
		t.Fatalf("the trail records the codes: %v", got)
	}
}

func TestCheckGateAnOrdinaryChangeAndANarrowingNeedNoAcknowledgement(t *testing.T) {
	l := newLC(t, docOf(ackMeta(1, false), `[`+rowA+`,`+rowB+`]`))
	for _, c := range []struct{ name, doc string }{ // in order: each is judged against the one before
		{"an ordinary change: words only", docOf(ackMeta(1, false), `[`+rowA+`,`+strings.Replace(rowB, `"title":"B"`, `"title":"B, reworded"`, 1)+`]`)},
		{"a narrowing: a row removed", docOf(ackMeta(1, false), `[`+rowA+`]`)},
		{"an ordinary change again", docOf(ackMeta(1, false), `[`+strings.Replace(rowA, `"title":"A"`, `"title":"A, reworded"`, 1)+`]`)},
	} {
		name, doc := c.name, c.doc
		v := l.propose("ann", doc)
		if code, out := l.move("ann", v, "check"); code != 200 {
			t.Fatalf("%s: check %d %s", name, code, out)
		}
		if l.approve("ann", v) != 201 {
			t.Fatal("approve")
		}
		if code, out := l.moveWith("ann", v, "activate", `{}`); code != 200 {
			t.Fatalf("%s: needs an acknowledgement: %d %s", name, code, out)
		}
	}
	if got := l.acknowledged(); !reflect.DeepEqual(got, []string{"", "", "", ""}) {
		t.Fatalf("the trail records an acknowledgement nobody made: %v", got)
	}
}

func TestCheckGateReadsTheWideningMemberFailClosedAndTheFindingsToo(t *testing.T) {
	st := &state{meta: toMeta(Meta{})}
	finding := func(code string) any { return map[string]any{"code": code, "severity": sevBlocks, "pointer": "/x"} }
	for name, c := range map[string]struct {
		report map[string]any
		blocks bool
	}{
		"pass, no finding":                     {map[string]any{"widening": "pass", "findings": []any{}}, false},
		"narrows, no finding":                  {map[string]any{"widening": "narrows", "findings": []any{}}, false},
		"widens, no finding":                   {map[string]any{"widening": "widens", "findings": []any{}}, true},
		"may_widen, no finding":                {map[string]any{"widening": "may_widen", "findings": []any{}}, true},
		"incomplete, no finding":               {map[string]any{"widening": "incomplete", "findings": []any{}}, true},
		"the member missing":                   {map[string]any{"findings": []any{}}, true},
		"the member unknown":                   {map[string]any{"widening": "fine", "findings": []any{}}, true},
		"the member not a string":              {map[string]any{"widening": 1.0, "findings": []any{}}, true},
		"a forged pass beside a widens":        {map[string]any{"widening": "pass", "findings": []any{finding("widens")}}, true},
		"a forged narrows beside a may_widen":  {map[string]any{"widening": "narrows", "findings": []any{finding("may_widen")}}, true},
		"a forged pass beside an incomplete":   {map[string]any{"widening": "pass", "findings": []any{finding("incomplete")}}, true},
		"widens with the finding named widens": {map[string]any{"widening": "widens", "findings": []any{finding("widens")}}, true},
	} {
		err := gate(st, z0.Request{}, nil, c.report, nil)
		if c.blocks != (err != nil && strings.Contains(err.Error(), "blocked by")) {
			t.Errorf("%s: blocks %v, want %v (%v)", name, err != nil, c.blocks, err)
		}
	}
	// naming the code clears the block (the meta rows then judge who: none lists the move here, so the gate says so)
	err := gate(st, z0.Request{}, nil, map[string]any{"findings": []any{}}, []string{"incomplete"})
	if err == nil || !strings.Contains(err.Error(), "lists policy.acknowledge") {
		t.Fatalf("a missing member named incomplete is not past the block: %v", err)
	}
	if got := blockedBy(map[string]any{"widening": "may_widen", "findings": []any{}}, []string{"may_widen", "widens"}); !reflect.DeepEqual(got, []string{"may_widen"}) {
		t.Fatalf("the trail would record %v", got)
	}
}
