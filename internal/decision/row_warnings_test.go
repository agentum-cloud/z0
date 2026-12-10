// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// warnItem is a resource whose delete is high impact.
var warnItem = model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}},
	HighImpact: []model.Op{model.OpDelete}}

// oneRow is a permission table of one row, effect then, when when.
func oneRow(then, when string) []byte {
	return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"r","when":` + when + `,"then":{"effect":"` + then + `"}}]}`)
}

// codes are the codes of the warnings of t.
func codes(t DecisionTable) (out []string) {
	for _, w := range t.Warnings {
		out = append(out, w.Code)
	}
	return out
}

// person_not_direct and handler_alone (18.4a, RT82): an atom scan of each allow row warns at save, and saves the table.
func TestTheRowWarnings(t *testing.T) {
	cat := AppOf([]model.Resource{warnItem})
	person := `{"field":"$request.kind","eq":"person"}`
	direct := `{"field":"$actor.direct","eq":true}`
	del := `{"field":"$request.action","eq":"delete"}`
	for name, c := range map[string]struct {
		then, when, want string
	}{
		"person on a delete":              {"allow", `{"all":[` + person + `,` + del + `]}`, WarnPersonNotDirect},
		"person on every action":          {"allow", person, WarnPersonNotDirect},
		"person in a list on a delete":    {"allow", `{"all":[{"field":"$request.kind","in":["agent","person"]},` + del + `]}`, WarnPersonNotDirect},
		"person direct on a delete":       {"allow", `{"all":[` + person + `,` + direct + `,` + del + `]}`, ""},
		"person on a create":              {"allow", `{"all":[` + person + `,{"field":"$request.action","eq":"create"}]}`, ""},
		"a deny row on a person":          {"deny", `{"all":[` + person + `,` + del + `]}`, ""},
		"agent on a delete":               {"allow", `{"all":[{"field":"$request.kind","eq":"agent"},` + del + `]}`, ""},
		"handler alone":                   {"allow", `{"field":"$request.handler","eq":"z0_mod"}`, WarnHandlerAlone},
		"handler with its actions":        {"allow", `{"all":[{"field":"$request.handler","eq":"z0_mod"},{"field":"$request.action","in":["create","patch"]}]}`, ""},
		"a deny row on the handler alone": {"deny", `{"field":"$request.handler","eq":"z0_mod"}`, ""},
	} {
		got, err := CheckDecisionTable(cat, "item", oneRow(c.then, c.when))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w := strings.Join(codes(got), ","); w != c.want {
			t.Errorf("%s: warns %q, want %q", name, w, c.want)
		}
		if c.want != "" && len(got.Warnings) > 0 && got.Warnings[0].Pointer != "/rows/0/when" {
			t.Errorf("%s: the pointer is %q", name, got.Warnings[0].Pointer)
		}
	}
}

// handler_unknown (RT83 A3): the handler names are the catalogue's. A version that names one no handler registers is refused at save, as an
// unknown scope is (the same fault, at the same pointer); a registered name saves; a version in force whose handler left the code keeps its
// resource open and is said at start.
func TestAnUnknownHandlerIsRefusedAtSaveAndWarnedAtStart(t *testing.T) {
	cat := AppOf([]model.Resource{warnItem})
	cat.Handlers = []string{"z0_flow", "z0_identity"}
	rec := func(when string) map[string]any {
		var table any
		if err := json.Unmarshal(oneRow("allow", when), &table); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"table": table}
	}
	parent := map[string]any{"resource": "item"}
	handler := func(name string) string {
		return `{"all":[{"field":"$request.handler","eq":"` + name + `"},{"field":"$request.action","eq":"create"}]}`
	}
	fault := func(err error) condition.Fault {
		var ce *condition.Error
		if !errors.As(err, &ce) || len(ce.Faults) != 1 {
			t.Fatalf("not one fault: %v", err)
		}
		return ce.Faults[0]
	}
	_, err := checkVersionTable(cat, parent, rec(handler("z0_identty")))
	typo := fault(err)
	_, err = checkVersionTable(cat, parent, rec(`{"all":[{"field":"$request.scopes","has":"nope:read"},{"field":"$request.action","eq":"create"}]}`))
	if scope := fault(err); typo.Code != scope.Code || typo.Code != FaultUnknownName || typo.Field != scope.Field || !strings.Contains(typo.Detail, "z0_identty") {
		t.Errorf("the typo's fault %+v is not the unknown scope's shape %+v", typo, scope)
	}
	if _, err := checkVersionTable(cat, parent, rec(handler("z0_identity"))); err != nil {
		t.Errorf("a registered name: %v", err)
	}

	// in force, then the handler leaves the code: the next start keeps the resource open and says handler_unknown once
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	j := New([]model.Resource{warnItem}, nil, Options{Handlers: []string{"z0_flow"}})
	table := rec(handler("z0_identity"))["table"]
	if p := j.compiled("item", table); p == nil || p.Closed != "" {
		t.Fatalf("the resource is closed: %+v", p)
	}
	j.compiled("item", table)
	if n := strings.Count(logs.String(), "handler_unknown: item"); n != 1 || !strings.Contains(logs.String(), "z0_identity") {
		t.Errorf("%d warnings at start, want one naming the handler: %s", n, logs.String())
	}
}

// A handler that was renamed (Handler.Renamed): a table in force that still names the old name is warned with the fix, the new name and the
// steps; a name that was never a handler's gets none.
func TestAStoredTableWithAHandlersOldNameIsToldTheNewName(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	j := New([]model.Resource{warnItem}, nil, Options{Handlers: []string{"identity"}, Renamed: map[string]string{"z0_identity": "identity"}})
	var table any
	body := `{"all":[{"field":"$request.handler","eq":"z0_identity"},{"field":"$request.action","eq":"create"}]}`
	if err := json.Unmarshal(oneRow("allow", body), &table); err != nil {
		t.Fatal(err)
	}
	j.compiled("item", table)
	if got := logs.String(); !strings.Contains(got, "handler_unknown: item") || !strings.Contains(got, `renamed to \"identity\": save a new version of the table of item with the name replaced, and activate it`) {
		t.Errorf("no fix in the warning: %s", got)
	}
	logs.Reset()
	if err := json.Unmarshal(oneRow("allow", strings.Replace(body, "z0_identity", "z0_other", 1)), &table); err != nil {
		t.Fatal(err)
	}
	j.compiled("item", table)
	if got := logs.String(); !strings.Contains(got, "z0_other") || strings.Contains(got, "renamed to") {
		t.Errorf("a name no handler had: %s", got)
	}
}
