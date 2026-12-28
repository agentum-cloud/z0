// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"errors"
	"strings"
	"testing"
)

// Who wrote a record beside the id of a record: what a save takes of it, in or not_in of one list input either way round, and that it still refuses
// the rest. The answers are judged on PostgreSQL (internal/postgres, stamp_test.go).
// Law: Intersects.save_cases
func TestWhoWroteIsComparedWithAListOfIDsAndNothingElse(t *testing.T) {
	t.Parallel()
	const (
		people  = `{"name":"people","value":{"values":{"resource":"folder","field":"owner_id"}}}`
		ids     = `{"name":"ids","value":{"values":{"resource":"folder","field":"id"}}}`
		up      = `{"name":"up","value":{"path":{"resource":"folder","edge":"parent_id","from":null}}}`
		voters  = `{"name":"voters","value":{"values":{"resource":"folder","field":"created_by"}}}`
		lasts   = `{"name":"lasts","value":{"values":{"resource":"folder","field":"updated_by"}}}`
		names   = `{"name":"names","value":{"values":{"resource":"folder","field":"name"}}}`
		kinds   = `{"name":"kinds","value":{"values":{"resource":"folder","field":"created_kind"}}}`
		vias    = `{"name":"vias","value":{"values":{"resource":"folder","field":"created_via"}}}`
		who     = `{"name":"who","value":{"ref":"$record.created_by"}}`
		at      = `{"name":"at","value":{"ref":"$record.folder_id"}}`
		noInput = `{"field":"id","ne":null}` // a condition that reads no input
		lists   = people + "," + ids + "," + up + "," + voters + "," + lasts + "," + names + "," + kinds + "," + vias + "," + who + "," + at
	)
	d := decl(listEnv(nil))
	d["old"], d["new"] = d[Subject], d[Subject]
	d[actorSlot] = append(d[actorSlot], Field{Name: "via", Kind: "[]string"})
	check := func(inputs, doc string) error {
		in, n, err := parsed("["+inputs+"]", doc)
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		return n.Check(d, in...)
	}
	in := func(field, list string) string { return `{"field":"` + field + `","in":{"ref":"` + list + `"}}` }
	where := func(atom string) string {
		return lists + `,{"name":"n","value":{"count":{"resource":"folder","where":` + atom + `}}}`
	}
	for _, atom := range []string{
		in("created_by", "$input.people"), in("updated_by", "$input.people"), in("created_by", "$input.ids"), in("created_by", "$input.up"),
		in("$old.created_by", "$input.people"), in("$new.updated_by", "$input.people"),
		in("folder_id", "$input.voters"), in("id", "$input.voters"), in("folder_id", "$input.lasts"), in("$old.folder_id", "$input.voters"), in("$input.at", "$input.voters"),
		// as before
		in("created_by", "$input.voters"), in("created_by", "$input.names"), in("created_by", "$actor.via"), in("$actor.id", "$input.voters"),
		`{"field":"folder_id","in":[{"ref":"$actor.id"}]}`, `{"field":"created_by","in":["` + idA + `",{"ref":"$actor.id"}]}`,
	} {
		for _, atom := range []string{atom, strings.Replace(atom, `"in"`, `"not_in"`, 1)} {
			if err := check(lists, atom); err != nil {
				t.Errorf("%s is refused: %v", atom, err)
			}
		}
	}
	for _, atom := range []string{in("created_by", "$input.people"), in("owner_id", "$input.voters"), in("$record.created_by", "$input.people"), in("$record.folder_id", "$input.voters")} {
		if err := check(where(atom), noInput); err != nil {
			t.Errorf("%s in a where is refused: %v", atom, err)
		}
	}
	const says = "in or not_in of a list input"
	for _, c := range []struct{ inputs, doc, says string }{
		{lists, `{"field":"created_by","eq":{"ref":"$new.folder_id"}}`, says},
		{lists, `{"field":"folder_id","eq":{"ref":"$old.created_by"}}`, says},
		{lists, `{"field":"$new.updated_by","ne":{"ref":"$old.folder_id"}}`, says},
		{lists, `{"field":"created_by","in":[{"ref":"$new.folder_id"}]}`, says},
		{lists, `{"field":"folder_id","not_in":["` + idA + `",{"ref":"$old.created_by"}]}`, says},
		{lists, `{"field":"created_by","eq":{"ref":"$input.at"}}`, says},
		{where(`{"field":"created_by","eq":{"ref":"$record.folder_id"}}`), noInput, says},
		{where(`{"field":"owner_id","eq":{"ref":"$record.created_by"}}`), noInput, says},
		{where(`{"field":"created_by","in":[{"ref":"$record.folder_id"}]}`), noInput, says},
		{lists, in("name", "$input.people"), ""},
		{lists, in("created_kind", "$input.people"), ""},
		{lists, in("created_via", "$input.people"), ""},
		{lists, in("$actor.id", "$input.people"), ""},
		{lists, in("$input.who", "$input.people"), ""},
		{lists, in("folder_id", "$input.names"), ""},
		{lists, in("folder_id", "$input.kinds"), ""},
		{lists, in("folder_id", "$input.vias"), ""},
		{lists, in("folder_id", "$actor.via"), ""},
		{lists + `,{"name":"walk","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$input.voters"}}}}`, noInput, ""},
	} {
		err := check(c.inputs, c.doc)
		var e *Error
		if !errors.As(err, &e) || len(e.Faults) != 1 || e.Faults[0].Code != FaultKindMismatch {
			t.Errorf("%s of ...%s: %v, want one %s", c.doc, c.inputs[len(c.inputs)-120:], err, FaultKindMismatch)
			continue
		}
		if told := strings.Contains(e.Faults[0].Detail, says); told != (c.says != "") {
			t.Errorf("%s of ...%s: the refusal is %q, and it speaks of a list input: %v", c.doc, c.inputs[len(c.inputs)-120:], e.Faults[0].Detail, told)
		}
	}
}

// A flow has no list input (its input is a slot of its own), and a CHECK has none, so their refusals do not send anybody to one.
func TestAFlowAndACheckAreToldOfNoListInput(t *testing.T) {
	t.Parallel()
	d := decl(listEnv(nil))
	d["old"], d[InputSlot] = d[Subject], d[Subject]
	for _, doc := range []string{`{"field":"$input.created_by","eq":{"ref":"$input.folder_id"}}`, `{"field":"created_by","eq":{"ref":"$old.folder_id"}}`,
		`{"field":"folder_id","in":[{"ref":"$old.created_by"}]}`, `{"field":"folder_id","in":[{"ref":"$old.created_by"},{"+":[1,2]}]}`} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Check(d); err == nil || !strings.Contains(err.Error(), FaultKindMismatch) || strings.Contains(err.Error(), "list input") {
			t.Errorf("%s: %v, want a %s that speaks of no list input", doc, err, FaultKindMismatch)
		}
	}
	n, err := ParseNode([]byte(`{"field":"created_by","eq":{"ref":"$record.folder_id"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecordNode(n, d[Subject]); err == nil || !strings.Contains(err.Error(), FaultKindMismatch) || strings.Contains(err.Error(), "list input") {
		t.Errorf("a CHECK: %v, want a %s that speaks of no list input", err, FaultKindMismatch)
	}
}

// Who wrote a record beside a list of texts is compared as it is: an agent whose name has a capital is one the request came through.
// Law: Intersects.lower_everywhere_changes
func TestWhoWroteBesideTextsIsComparedAsItIs(t *testing.T) {
	t.Parallel()
	e := env(nil, nil, nil)
	e.Slots[actorSlot] = Slot{Fields: []Field{{Name: "id", Kind: "string"}, {Name: "via", Kind: "[]string"}}, Rec: map[string]any{"id": "ann", "via": []string{"Agent"}}}
	for by, want := range map[string]bool{"Agent": true, "agent": false} {
		if got, err := judge(t, `{"field":"created_by","in":{"ref":"$actor.via"}}`, e, map[string]any{"created_by": by}); err != nil || got != want {
			t.Errorf("a record of %q, made through Agent: %v %v, want %v", by, got, err, want)
		}
	}
}
