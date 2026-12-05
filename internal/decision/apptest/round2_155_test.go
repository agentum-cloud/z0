// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// A caller with no right to create a version or an approval gets the rule's refusal, whatever the records the hook would have read say.
func TestCreateHooksTellAnOutsiderNothing(t *testing.T) {
	a := newJudged(t)
	ann := `{"all":[{"field":"$actor.id","eq":"ann"},` + actionIn(versionActions) + `]}`
	decisions, tables := a.engineTables(permTable("", row("ann", "allow", ann)))
	var d, version string
	a.opened(func() {
		approvals := a.decision("approvals-access", "decision_approval")
		a.want(200, "POST", a.draft(approvals, "seed", permTable("", row("ann", "allow", `{"all":[{"field":"$actor.id","eq":"ann"},`+actionIn(crud)+`]}`)))+"/activate", "")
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
	}
	approval := func(id, v string) string { return `{"decision_version_id":"` + id + `","record_version":` + v + `}` }
	same("/decision_approvals", approval(absent, "1"), approval(version, "1"), approval(version, "9"))
	same("/decision_versions", versionOf(absent, levelTable), versionOf(d, levelTable), versionOf(tables, `{"rows":1}`), versionOf(decisions, levelTable))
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

// The draft contract types a $actor and $request slot as the judge does: from the one list of the facts.
func TestSlotKindsAreTheFactsOwn(t *testing.T) {
	e := &decision.Evaluator{res: Resource{Name: "value table"}}
	env := decision.FactsOf(e.req, e.res, e.cr).env(e.res)
	for _, slot := range []string{"actor", "request"} {
		for _, f := range env.Slots[slot].Fields {
			if got := e.kindOf(map[string]any{"ref": "$" + slot + "." + f.Name}, nil); got != f.Kind {
				t.Errorf("$%s.%s: %s, the judge has %s", slot, f.Name, got, f.Kind)
			}
		}
	}
}

// A declared action is in the catalogue with its scope for every schema, not for Decision alone.
func TestCatalogueReadsScopeActions(t *testing.T) {
	cat, err := appOf([]z0.Interface{Printed{}, Decision{}})
	if err != nil {
		t.Fatal(err)
	}
	for resource, action := range map[string]string{"printed": "print", "decision": "evaluate"} {
		r := cat.Resources[resource]
		if !slices.Contains(r.Actions, action) || !slices.Contains(r.Scopes, map[string]string{"printed": "printeds", "decision": "decisions"}[resource]+":"+action) {
			t.Errorf("%s: actions %v, scopes %v, want %s", resource, r.Actions, r.Scopes, action)
		}
	}
}

type Printed struct{ z0.Schema }

func (Printed) Fields() []z0.Field     { return []z0.Field{z0.String("title")} }
func (Printed) ScopeActions() []string { return []string{"print"} }
