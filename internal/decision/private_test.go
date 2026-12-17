// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The table of a Private resource reads the principal and the request alone (SetWrite P1a Go-must 3): a get or a list row, a row that reads a
// field of the record (bare, $record, $old through a ref), $request.writers, an input and a field a row gives are refused at save, and a delete
// row on the actor, the kind and the action, a literal or a ref to the principal, saves. No table reads a Private resource in an input; an input
// of a resource the app does not have is refused too.
// Law: SetWrite.privateKid_of_fieldBlind
// Law: SetWrite.field_rule_once_breaks
func TestAPrivateTableReadsThePrincipalAlone(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	key := model.Resource{Name: "item_key", Plural: "item_keys", Private: true, NoRestore: true, Fields: []model.Field{
		{Name: "item_id", Type: model.Ref, Target: "item", Cascade: true}, {Name: "label", Type: model.String, Optional: true}}}
	cat := AppOf([]model.Resource{item, key})
	const outputs = `"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"}`
	table := func(inputs, rows string) []byte {
		return []byte(`{"hit":"PRIORITY",` + inputs + outputs + `,"rows":[` + rows + `]}`)
	}
	row := func(when string) string { return `{"key":"r","when":` + when + `,"then":{"effect":"allow"}}` }
	for name, c := range map[string]struct {
		resource string
		tbl      []byte
		want     string // "" when it saves
	}{
		"a get row":          {"item_key", table("", row(`{"field":"$request.action","eq":"get"}`)), "get"},
		"a list row":         {"item_key", table("", row(`{"field":"$request.action","in":["list","delete"]}`)), "list"},
		"a field":            {"item_key", table("", row(`{"field":"label","eq":"x"}`)), "Private"},
		"a field of $record": {"item_key", table("", row(`{"field":"$record.label","eq":"x"}`)), "Private"},
		"a ref to $old":      {"item_key", table("", row(`{"field":"$actor.id","eq":{"ref":"$old.created_by"}}`)), "Private"},
		"the writers":        {"item_key", table("", row(`{"field":"$request.writers","has":"x"}`)), "Private"},
		"an input":           {"item_key", table(`"inputs":[{"name":"n","value":{"count":{"resource":"item"}}}],`, row(`{"field":"$input.n","gt":0}`)), "Private"},
		"a field given": {"item_key", []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"r","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow","fields":["label"]}}]}`), "Private"},
		"the principal":                  {"item_key", table("", row(`{"all":[{"field":"$request.action","eq":"delete"},{"field":"$actor.id","eq":"n-ann"},{"field":"$request.kind","eq":"person"}]}`)), ""},
		"a ref to the principal":         {"item_key", table("", row(`{"field":"$request.handler","eq":{"ref":"$actor.id"}}`)), ""},
		"an input of a Private resource": {"item", table(`"inputs":[{"name":"n","value":{"count":{"resource":"item_key"}}}],`, row(`{"field":"$input.n","gt":0}`)), "Private"},
		"an input of no resource":        {"item", table(`"inputs":[{"name":"n","value":{"count":{"resource":"nope"}}}],`, row(`{"field":"$input.n","gt":0}`)), `the app has no resource "nope"`},
	} {
		_, err := CheckDecisionTable(cat, c.resource, c.tbl)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
