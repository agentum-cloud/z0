// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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

// person_not_direct and handler_alone: an atom scan of each allow row warns at save, and saves the table.
func TestTheRowWarnings(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{warnItem})
	person := `{"field":"$request.kind","eq":"person"}`
	direct := `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`
	del := `{"field":"$request.action","eq":"delete"}`
	for name, c := range map[string]struct {
		then, when, want string
	}{
		"person on a delete":              {"allow", `{"all":[` + person + `,` + del + `]}`, WarnPersonNotDirect},
		"person on every action":          {"allow", person, WarnPersonNotDirect},
		"person in a list on a delete":    {"allow", `{"all":[{"field":"$request.kind","in":["agent","person"]},` + del + `]}`, WarnPersonNotDirect},
		"person on an erase":              {"allow", `{"all":[` + person + `,{"field":"$request.action","eq":"erase"}]}`, WarnPersonNotDirect},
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
		if c.want != "" && len(got.Warnings) > 0 && got.Warnings[0].Field != "/rows/0/when" {
			t.Errorf("%s: the pointer is %q", name, got.Warnings[0].Field)
		}
	}
}

// person_not_direct on an action: a row that allows kind person an action declared HighImpact warns as on a delete; the same action
// not declared so warns nothing.
func TestAHighImpactActionWarnsAsADelete(t *testing.T) {
	t.Parallel()
	for _, high := range []bool{true, false} {
		res := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "status", Type: model.String}},
			Actions: []model.Action{{Name: "approve", Field: "status", From: []string{"new"}, To: "approved", HighImpact: high}}}
		got, err := CheckDecisionTable(AppOf([]model.Resource{res}), "item",
			oneRow("allow", `{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"approve"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if warned := slices.Contains(codes(got), WarnPersonNotDirect); warned != high {
			t.Errorf("high impact %v: warns %v", high, codes(got))
		}
	}
}

// $request.scopes names the scopes of the app's resources: one of them saves, a name that is none is refused as unknown.
func TestARowNamesTheScopesOfTheApp(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{warnItem})
	names := cat.ScopeNames()
	if len(names) == 0 || !slices.IsSorted(names) {
		t.Fatalf("the scope names of the app: %v", names)
	}
	for _, name := range names {
		if _, err := CheckDecisionTable(cat, "item", oneRow("allow", `{"field":"$request.scopes","has":"`+name+`"}`)); err != nil {
			t.Errorf("the scope %s: %v", name, err)
		}
	}
	var ce *condition.Error
	if _, err := CheckDecisionTable(cat, "item", oneRow("allow", `{"field":"$request.scopes","has":"nope:read"}`)); !errors.As(err, &ce) || ce.Faults[0].Code != FaultUnknownName {
		t.Errorf("a scope that is none: %v", err)
	}
}

// reads_hidden (z0-laws MaskWrite, write_declassify): a row that may judge a patch or an update and reads a field ($old.f,
// $new.f or f) that a get row of the same table leaves out of its fields warns, and so does a get row that reads a field its own fields leave
// out; the table saves. A field every get row shows, a create row and a table whose get rows list no fields warn nothing.
func TestARowThatReadsAFieldTheTableCanHideWarns(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}, {Name: "vip", Type: model.Bool}}}
	cat := AppOf([]model.Resource{res})
	table := func(rows ...string) []byte {
		for i := range rows {
			rows[i] = strings.Replace(rows[i], `{`, fmt.Sprintf(`{"key":"r%d",`, i), 1)
		}
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			strings.Join(rows, ",") + `]}`)
	}
	act := func(a string) string { return `{"field":"$request.action","in":[` + a + `]}` }
	row := func(effect, when, fields string) string {
		then := `"effect":"` + effect + `"`
		if fields != "" {
			then += `,"fields":` + fields
		}
		return `{"when":` + when + `,"then":{` + then + `}}`
	}
	getTitle := row("allow", act(`"get","list"`), `["title"]`)
	for name, c := range map[string]struct {
		rows []string
		want string // the pointer warned, "" for none
	}{
		"$old in a patch row":            {[]string{getTitle, row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"$old.vip","eq":false}]}`, "")}, "/rows/1/when"},
		"$new in an update row":          {[]string{getTitle, row("deny", `{"all":[`+act(`"update"`)+`,{"field":"$new.vip","eq":true}]}`, "")}, "/rows/1/when"},
		"the field in a patch row":       {[]string{getTitle, row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"vip","eq":false}]}`, "")}, "/rows/1/when"},
		"a get row on what it hides":     {[]string{row("allow", `{"all":[`+act(`"get","list"`)+`,{"field":"vip","eq":false}]}`, `["title"]`)}, "/rows/0/when"},
		"a shown field in a patch row":   {[]string{getTitle, row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"title","eq":"t"}]}`, "")}, ""},
		"a create row":                   {[]string{getTitle, row("allow", `{"all":[`+act(`"create"`)+`,{"field":"$new.vip","eq":false}]}`, "")}, ""},
		"a get row on what it shows":     {[]string{row("allow", `{"all":[`+act(`"get","list"`)+`,{"field":"vip","eq":false}]}`, `["title","vip"]`)}, ""},
		"no get row hides":               {[]string{row("allow", act(`"get","list"`), ""), row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"$old.vip","eq":false}]}`, "")}, ""},
		"no get row at all":              {[]string{row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"$old.vip","eq":false}]}`, "")}, ""},
		"another get row shows it again": {[]string{getTitle, row("allow", act(`"get"`), ""), row("allow", `{"all":[`+act(`"patch"`)+`,{"field":"$old.vip","eq":false}]}`, "")}, "/rows/2/when"},
	} {
		got, err := CheckDecisionTable(cat, "item", table(c.rows...))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var at []string
		for _, w := range got.Warnings {
			if w.Code == WarnReadsHidden {
				at = append(at, w.Field)
			}
		}
		if want := []string{c.want}; c.want == "" && at != nil || c.want != "" && !slices.Equal(at, want) {
			t.Errorf("%s: reads_hidden at %v, want %q", name, at, c.want)
		}
	}
}

// write_after_decided: a vendor bill moves new -> submitted -> approved -> paid, and cancel leaves new and
// submitted. A row staff-writes that allows update and patch at every state lets the bill's writer change the amount after the approver's vote;
// the save warns that row, at the sinks paid and cancelled, and the table still saves; a delete row is warned as well. A row that names
// the status ($old.status or status, which a write finds; $new.status when the status is Strict: a write leaves it as it is), deny rows for the
// same writes that keep every sink of their state, one row alone or one per sink (as approved-bill-kept is; beside an atom on the flag too),
// a deny row that holds on that write at every state (no delete at all, or a row with no when), a create row, a row whose top-level conjunct
// names a handler and the actions (a move of the status, or of another field) warn nothing. $new.status of a status that is not Strict, a handler
// inside an any or under a not, and deny rows that leave one sink of their state open on that write (the action in one
// branch and the sinks in another, a null), that hold for some callers and read no state, or whose state has no sink (the flag), are warned.
func TestAWriteAllowedAfterTheDecidingStateWarns(t *testing.T) {
	t.Parallel()
	bill := model.Resource{Name: "vendor_bill", Plural: "vendor_bills", Fields: []model.Field{{Name: "amount", Type: model.Decimal},
		{Name: "status", Type: model.String, Enum: []string{"new", "submitted", "approved", "paid", "cancelled"}, Strict: true},
		{Name: "flag", Type: model.String, Enum: []string{"none", "held"}}},
		Actions: []model.Action{{Name: "submit", Field: "status", From: []string{"new"}, To: "submitted"},
			{Name: "approve", Field: "status", From: []string{"submitted"}, To: "approved"},
			{Name: "pay", Field: "status", From: []string{"approved"}, To: "paid"},
			{Name: "cancel", Field: "status", From: []string{"new", "submitted"}, To: "cancelled"},
			{Name: "hold", Field: "flag", From: []string{"none"}, To: "held"}, {Name: "release", Field: "flag", From: []string{"held"}, To: "none"}}}
	loose := bill // its status is not Strict: a patch moves it, so $new.status reads what the write leaves, not the stored state (status is judged on both)
	loose.Name, loose.Plural, loose.Fields = "loose_bill", "loose_bills", slices.Clone(bill.Fields)
	loose.Fields[1].Strict = false
	cat := AppOf([]model.Resource{bill, loose})
	cat.Handlers = []string{"finance"}
	table := func(rows ...string) []byte {
		for i := range rows {
			rows[i] = strings.Replace(rows[i], `{`, fmt.Sprintf(`{"key":"r%d",`, i), 1)
		}
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}`)
	}
	act := func(a string) string { return `{"field":"$request.action","in":[` + a + `]}` }
	staff := `{"field":"$request.kind","eq":"person"}`
	allowRow := func(when string) string { return `{"when":` + when + `,"then":{"effect":"allow"}}` }
	denyRow := func(when string) string { return `{"when":` + when + `,"then":{"effect":"deny"}}` }
	before := `{"field":"$old.status","in":["new","submitted"]}`
	kept := denyRow(`{"all":[` + act(`"update","patch"`) + `,{"field":"$old.status","in":["approved","paid","cancelled"]}]}`)
	handler := `{"field":"$request.handler","eq":"finance"}`
	for name, c := range map[string]struct {
		rows  []string
		want  string // the pointer warned, "" for none
		loose bool   // the table is loose_bill's
	}{
		"staff-writes at every state":       {[]string{allowRow(`{"all":[` + act(`"create","update","patch"`) + `,` + staff + `]}`)}, "/rows/0/when", false},
		"a row with no when":                {[]string{`{"then":{"effect":"allow"}}`}, "/rows/0", false},
		"a delete row":                      {[]string{allowRow(`{"all":[` + act(`"delete"`) + `,` + staff + `]}`)}, "/rows/0/when", false},
		"an action on another field":        {[]string{allowRow(act(`"hold"`))}, "", false},
		"the row names the states before":   {[]string{allowRow(`{"all":[` + act(`"update","patch"`) + `,` + before + `]}`)}, "", false},
		"the row names the status":          {[]string{allowRow(`{"all":[` + act(`"delete"`) + `,{"field":"status","eq":"new"}]}`)}, "", false},
		"$new.status of a Strict status":    {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"field":"$new.status","eq":"new"}]}`)}, "", false},
		"$new.status of a loose status":     {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"field":"$new.status","eq":"new"}]}`)}, "/rows/0/when", true},
		"status of a loose status":          {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"field":"status","eq":"new"}]}`)}, "", true},
		"a deny by a loose status":          {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"status","in":["paid","cancelled"]}]}`)}, "", true},
		"a deny by a loose $new.status":     {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$new.status","in":["paid","cancelled"]}]}`)}, "/rows/0/when", true},
		"no delete at all, beside a freeze": {[]string{allowRow(act(`"update","patch","delete"`)), denyRow(act(`"delete"`)), kept}, "", false},
		"a deny with no when":               {[]string{allowRow(act(`"patch"`)), `{"then":{"effect":"deny"}}`}, "", false},
		"no delete by an agent":             {[]string{allowRow(act(`"delete"`)), denyRow(`{"all":[` + act(`"delete"`) + `,{"field":"$request.kind","eq":"agent"}]}`)}, "/rows/0/when", false},
		"$old.status of a loose status":     {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"new"}]}`)}, "", true},
		"a deny row keeps it":               {[]string{allowRow(`{"all":[` + act(`"create","update","patch"`) + `,` + staff + `]}`), kept}, "", false},
		"a deny at the sinks beside a flag": {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","in":["paid","cancelled"]},{"field":"$old.flag","eq":"held"}]}`)}, "", false},
		"a deny at no sink":                 {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"new"}]}`)}, "/rows/0/when", false},
		"a deny that misses one sink":       {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"paid"}]}`)}, "/rows/0/when", false},
		"a deny on a state with no sink":    {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.flag","eq":"held"}]}`)}, "/rows/0/when", false},
		"a deny under a not at every sink":  {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"not":` + before + `}]}`)}, "", false},
		"two deny rows split the sinks": {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"paid"}]}`),
			denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"cancelled"}]}`)}, "", false},
		"the action and the state in separate branches": {[]string{allowRow(act(`"patch"`)), denyRow(`{"any":[{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":"new"}]},` +
			`{"all":[` + act(`"update"`) + `,{"field":"$old.status","in":["paid","cancelled"]}]}]}`)}, "/rows/0/when", false},
		"a deny at a null status":           {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"patch"`) + `,{"field":"$old.status","eq":null}]}`)}, "/rows/0/when", false},
		"a create row":                      {[]string{allowRow(act(`"create","get","list"`))}, "", false},
		"a handler's row":                   {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,` + handler + `]}`)}, "", false},
		"a handler alone":                   {[]string{allowRow(handler)}, "", false},
		"a handler inside an any":           {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"any":[` + handler + `,` + staff + `]}]}`)}, "/rows/0/when", false},
		"a handler under a not":             {[]string{allowRow(`{"all":[` + act(`"patch"`) + `,{"not":` + handler + `}]}`)}, "/rows/0/when", false},
		"the moves of the status":           {[]string{allowRow(act(`"submit","approve","pay","cancel"`))}, "", false},
		"a deny row on another write keeps": {[]string{allowRow(act(`"patch"`)), denyRow(`{"all":[` + act(`"update"`) + `,{"field":"$old.status","eq":"paid"}]}`)}, "/rows/0/when", false},
	} {
		res := "vendor_bill"
		if c.loose {
			res = "loose_bill"
		}
		got, err := CheckDecisionTable(cat, res, table(c.rows...))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var at []string
		for _, w := range got.Warnings {
			if w.Code == WarnWriteAfterDecided {
				at = append(at, w.Field)
				if !strings.Contains(w.Detail, "a write allowed after the deciding state") || !strings.Contains(w.Detail, "cancelled, paid") {
					t.Errorf("%s: the detail %q", name, w.Detail)
				}
			}
		}
		if want := []string{c.want}; c.want == "" && at != nil || c.want != "" && !slices.Equal(at, want) {
			t.Errorf("%s: write_after_decided at %v, want %q", name, at, c.want)
		}
	}
}

// Patchable (what a flow save's expect_unreachable asks): whether an allow row of the table in force may judge a patch by a run of the
// flow (its id, a service), the request a call of an action past its From is judged as. An action-only table answers no, and so does a
// person's edit (staff-writes, in g1 below) and a patch row of another flow; a row of a patch that holds for
// the run, beside the rows of the action or in one of them, or a row of every action, yes (a patch row apart for the flow is no
// false warning); a deny row on a patch no, nor a row of an anonymous caller or of a handler; a row that cannot be bound yes (nothing said); with no
// table in force, a closed one, or a read that fails, nothing is in force and the save says nothing. g1 is a fiscal_period table of the ERP example with the inputs dropped and the flows' ids written in: lockFlow is the flow that locks.
func TestPatchableReadsTheTableInForce(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "status", Type: model.String, Enum: []string{"open", "closing", "locked"}}},
		Actions: []model.Action{{Name: "start_close", Field: "status", From: []string{"open"}, To: "closing"},
			{Name: "lock", Field: "status", From: []string{"closing"}, To: "locked"}}}
	j := New([]model.Resource{res}, nil, Options{})
	g1 := `{"key":"staff-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","in":["person","agent"]}]},"then":{"effect":"allow"}},` +
		`{"key":"staff-writes","when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"staff-closes","when":{"all":[{"field":"$request.action","in":["start_close","lock"]},{"field":"$request.kind","eq":"person"},` +
		`{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}},` +
		`{"key":"close","when":{"all":[{"field":"$actor.id","eq":"0b6c3f1e-6a4e-4d5b-9b1a-3c2d1e0f9a81"},{"field":"$request.action","in":["get","list","start_close"]}]},"then":{"effect":"allow"}},` +
		`{"key":"lock","when":{"all":[{"field":"$actor.id","eq":"5d2e7a90-1c3b-4f6e-8a7d-2b9c0e4f6a13"},{"field":"$request.action","in":["get","lock"]}]},"then":{"effect":"allow"}}`
	table := func(rows string) map[string]map[string]any {
		return map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": json.RawMessage(
			`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}`)}}
	}
	d := map[string]map[string]any{"d": {"id": "d-id", "name": "d", "active_version_id": "v1"}}
	const lockFlow, closeFlow = "5d2e7a90-1c3b-4f6e-8a7d-2b9c0e4f6a13", "0b6c3f1e-6a4e-4d5b-9b1a-3c2d1e0f9a81"
	lockPatches := inForceReads{d, table(strings.Replace(g1, `"in":["get","lock"]`, `"in":["get","lock","patch"]`, 1))}
	apart := `{"key":"a","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"lock"}]},"then":{"effect":"allow"}},` +
		`{"key":"p","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`
	for name, c := range map[string]struct {
		rd             model.Reader
		flow           string
		patch, inForce bool
		err            bool
	}{
		"no table in force":          {noRecords{}, lockFlow, false, false, false},
		"a read that fails":          {failedReads{}, lockFlow, false, false, true},
		"a closed table":             {inForceReads{d, table(`{"key":"r","when":{"field":"dropped","eq":1},"then":{"effect":"allow"}}`)}, lockFlow, false, false, false},
		"the action alone":           {inForceReads{d, table(`{"key":"r","when":{"field":"$request.action","eq":"lock"},"then":{"effect":"allow"}}`)}, lockFlow, false, true, false},
		"a deny of a patch":          {inForceReads{d, table(`{"key":"r","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"deny"}}`)}, lockFlow, false, true, false},
		"a patch row of lock":        {inForceReads{d, table(`{"key":"r","when":{"field":"$request.action","in":["lock","patch"]},"then":{"effect":"allow"}}`)}, lockFlow, true, true, false},
		"a row of every action":      {inForceReads{d, table(`{"key":"r","when":{"field":"status","eq":"open"},"then":{"effect":"allow"}}`)}, lockFlow, true, true, false},
		"a patch row alone":          {inForceReads{d, table(`{"key":"r","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"allow"}}`)}, lockFlow, true, true, false},
		"a patch row apart":          {inForceReads{d, table(apart)}, lockFlow, true, true, false},
		"a person's patch row":       {inForceReads{d, table(strings.ReplaceAll(apart, `"service"`, `"person"`))}, lockFlow, false, true, false},
		"a signed-in caller's patch": {inForceReads{d, table(strings.ReplaceAll(apart, `{"field":"$request.kind","eq":"service"}`, `{"field":"$actor.present","eq":true}`))}, lockFlow, true, true, false},
		"the period's table":         {inForceReads{d, table(g1)}, lockFlow, false, true, false},
		"the same, lock patches":     {lockPatches, lockFlow, true, true, false},
		"lock patches, another flow": {lockPatches, closeFlow, false, true, false},
		// a run is no visitor and comes through no handler
		"an anonymous caller's patch": {inForceReads{d, table(strings.ReplaceAll(apart, `{"field":"$request.kind","eq":"service"}`, `{"field":"$request.anonymous","eq":true}`))}, lockFlow, false, true, false},
		"a handler's patch":           {inForceReads{d, table(strings.ReplaceAll(apart, `{"field":"$request.kind","eq":"service"}`, `{"field":"$request.handler","eq":"z0_identity"}`))}, lockFlow, false, true, false},
		// a row the run's facts cannot bind (a flow id that is no text) says nothing, as a warning never refuses
		"a bind fault": {inForceReads{d, table(`{"key":"r","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"status","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`)}, "bad\xff", true, true, false},
	} {
		patch, inForce, err := j.Patchable(c.rd, "w", c.flow)
		if patch != c.patch || inForce != c.inForce || (err != nil) != c.err {
			t.Errorf("%s: patch %v, in force %v, %v; want %v, %v", name, patch, inForce, err, c.patch, c.inForce)
		}
	}
}

// failedReads is a Reader whose every read fails.
type failedReads struct{}

func (failedReads) Get(string, string) (map[string]any, bool, error) {
	return nil, false, errors.New("the read failed")
}
func (failedReads) List(string, int, ...model.Cond) ([]map[string]any, error) {
	return nil, errors.New("the read failed")
}

// unknown_handler: the handler names are the catalogue's. A version that names one no handler registers is refused at save, as an
// unknown scope is (the same fault, at the same pointer); a registered name saves; a version in force whose handler left the code keeps its
// resource open and is said at start.
//
//testhygiene:serial slog.SetDefault: it reads the process log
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
	if scope := fault(err); typo.Code != scope.Code || typo.Code != FaultUnknownName || typo.Field != "/rows/0/when/all/0/eq" || scope.Field != "/rows/0/when/all/0/has" || !strings.Contains(typo.Detail, "z0_identty") {
		t.Errorf("the typo's fault %+v is not the unknown scope's shape %+v", typo, scope)
	}
	if _, err := checkVersionTable(cat, parent, rec(handler("z0_identity"))); err != nil {
		t.Errorf("a registered name: %v", err)
	}

	// in force, then the handler leaves the code: the next start keeps the resource open and says unknown_handler once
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
	if n := strings.Count(logs.String(), "unknown_handler: item"); n != 1 || !strings.Contains(logs.String(), "z0_identity") {
		t.Errorf("%d warnings at start, want one naming the handler: %s", n, logs.String())
	}
}
