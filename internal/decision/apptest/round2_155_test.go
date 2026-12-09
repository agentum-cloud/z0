// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A caller with no right to create a version or an approval gets the rule's refusal, whatever the records the hook would have read say.
func TestCreateHooksTellAnOutsiderNothing(t *testing.T) {
	a := newJudged(t)
	ann := `{"all":[{"field":"$actor.id","eq":"ann"},` + actionIn(versionActions) + `]}`
	decisions, tables := a.engineTables(permTable("", row("ann", "allow", ann)))
	a.put(decisions, "ann only", permTable("", row("ann", "allow", `{"all":[{"field":"$actor.id","eq":"ann"},`+actionIn(crud)+`]}`))) // cal may not create a decision
	var d, version string
	a.opened(func() {
		approvals := a.decision("approvals-access", "decision_approval")
		a.want(200, "POST", a.draft(approvals, "seed", permTable("", row("ann", "allow", `{"all":[{"field":"$actor.id","eq":"ann"},`+actionIn(approvalActions)+`]}`)))+"/activate", "")
		d = a.decision("level", "")
		version = strings.TrimPrefix(a.draft(d, "d", levelTable), "/decision_versions/")
	})
	const absent = "44444444-4444-4444-8444-444444444444"
	same := func(path string, bodies ...string) {
		t.Helper()
		first := a.by("cal", 403, "POST", path, bodies[0])
		for _, body := range bodies[1:] {
			got := a.by("cal", 403, "POST", path, body)
			if got["code"] != first["code"] || got["detail"] != first["detail"] || got["decision"] != first["decision"] || got["row"] != first["row"] {
				t.Errorf("%s %s: %v, want %v", path, body, got, first)
			}
		}
		if first["decision"] == nil || first["row"] != "default" {
			t.Errorf("%s: %v is not the refusal of the table", path, first)
		}
		if detail, _ := first["detail"].(string); first["code"] != "forbidden" || strings.Contains(detail, "no such") { // 15.7 S07: no Hook ran
			t.Errorf("%s: %v is not the plain 403", path, first)
		}
	}
	approval := func(id, v string) string { return `{"decision_version_id":"` + id + `","record_version":` + v + `}` }
	same("/decision_approvals", approval(absent, "1"), approval(version, "1"), approval(version, "9"))
	same("/decision_versions", versionOf(absent, levelTable), versionOf(d, levelTable), versionOf(tables, `{"rows":1}`), versionOf(decisions, levelTable))
	newDecision := func(resource string) string { return `{"name":"x-` + resource + `","resource":"` + resource + `"}` }
	same("/decisions", newDecision("nope"), newDecision("level"), newDecision("decision_approval")) // 15.7 sec L1: a resource name is not told to who may not create
	a.want(409, "POST", "/decision_approvals", approval(version, "9"), "stale_record")
	a.want(422, "POST", "/decision_versions", versionOf(absent, levelTable), "no such decision")
}

// evaluate computes nothing for a caller who may not ask it, or may not get what it names: nothing is read and no line says so.
func TestEvaluateAsksBeforeItComputes(t *testing.T) {
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))+","+
		row("hidden", "deny", `{"all":[`+actionIn(`"get"`)+`,{"field":"reason","eq":"hidden"}]}`)))
	var d, empty, hidden string
	a.opened(func() {
		d, empty = a.decision("level", ""), a.decision("empty", "")
		table := `{"hit":"FIRST","inputs":[{"name":"asked","type":"decimal"}],"outputs":[{"name":"n","type":"int"}],
			"rows":[{"key":"asked","when":{"field":"$input.asked","gte":1},"then":{"n":1}}]}`
		hidden = strings.TrimPrefix(a.draft(d, "hidden", table), "/decision_versions/")
	})
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	if status, got := a.evaluated("bot", empty, `{}`); status != 403 {
		t.Errorf("who may not evaluate: %d %v", status, got)
	}
	if status, got := a.evaluated("ann", d, `{"version_id":"`+hidden+`","inputs":{"asked":null}}`); status != 404 {
		t.Errorf("a version the caller cannot get: %d %v", status, got)
	}
	if strings.Contains(log.String(), "undetermined") {
		t.Errorf("the table was computed before the caller was asked:\n%s", log.String())
	}
}

// The scope of evaluate comes from its read (a ReadOp of decision), not from a second list: the built app lists it, a token without it
// is refused and a token with it gets past the scope check.
func TestTheEvaluateScopeComesFromItsRead(t *testing.T) {
	a := newJudgedBy(t, scopedVerify)
	a.engineTables(permTable("", row("editors", "allow", actionIn(`"get","list","create","activate"`))))
	names, err := z0.Scopes([]z0.Interface{Refund{}})
	if err != nil || !slices.Contains(names, "decisions:evaluate") {
		t.Fatalf("scope names: %v %v", names, err)
	}
	var refunds string
	a.opened(func() { refunds = a.decision("refunds-access", "refund") })
	a.put(refunds, "seed", permTable("", row("all", "allow", actionIn(`"get","list","create"`))))
	given := `{"version_id":"` + a.versionOf(refunds) + `","action":"get","record":{}}`
	for tok, want := range map[string]int{"ann~decisions.read~decisions.update~decision_versions.read": 403, "ann~decisions.evaluate~decision_versions.read": 200} {
		if status, text, _ := send(t, tok, "POST", a.url+"/decisions/"+refunds+"/evaluate", given); status != want {
			t.Errorf("%s: %d %s, want %d", tok, status, text, want)
		}
	}
}
