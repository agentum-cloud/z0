// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
)

func tableOf(t *testing.T, doc string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func stubFlows(name string) (string, bool) {
	if name == "a" || name == "b" {
		return "id-" + name, true
	}
	return "", false
}

func rowWhen(when string) string {
	return `{"rows":[{"key":"r","when":` + when + `,"then":{"effect":"allow"}}]}`
}

func TestFlowRefPlaces(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ in, want string }{
		"id eq":      {`{"field":"$actor.id","eq":{"flow":"a"}}`, `{"field":"$actor.id","eq":"id-a"}`},
		"id ne":      {`{"field":"$actor.id","ne":{"flow":"a"}}`, `{"field":"$actor.id","ne":"id-a"}`},
		"id in":      {`{"field":"$actor.id","in":[{"flow":"a"},"x",{"flow":"b"}]}`, `{"field":"$actor.id","in":["id-a","x","id-b"]}`},
		"id not_in":  {`{"field":"$actor.id","not_in":[{"flow":"b"}]}`, `{"field":"$actor.id","not_in":["id-b"]}`},
		"via has":    {`{"field":"$actor.via","has":{"flow":"a"}}`, `{"field":"$actor.via","has":"id-a"}`},
		"via lacks":  {`{"field":"$actor.via","lacks":{"flow":"b"}}`, `{"field":"$actor.via","lacks":"id-b"}`},
		"in a group": {`{"all":[{"field":"x","eq":1},{"any":[{"field":"$actor.id","eq":{"flow":"a"}}]}]}`, `{"all":[{"field":"x","eq":1},{"any":[{"field":"$actor.id","eq":"id-a"}]}]}`},
		// S3 (19.1): the stamps, on the record, as stored and as a write leaves it
		"created_by eq":          {`{"field":"created_by","eq":{"flow":"a"}}`, `{"field":"created_by","eq":"id-a"}`},
		"updated_by in":          {`{"field":"updated_by","in":[{"flow":"a"},{"flow":"b"}]}`, `{"field":"updated_by","in":["id-a","id-b"]}`},
		"$old.created_by ne":     {`{"field":"$old.created_by","ne":{"flow":"b"}}`, `{"field":"$old.created_by","ne":"id-b"}`},
		"$old.updated_by eq":     {`{"field":"$old.updated_by","eq":{"flow":"a"}}`, `{"field":"$old.updated_by","eq":"id-a"}`},
		"$new.created_by not_in": {`{"field":"$new.created_by","not_in":[{"flow":"a"}]}`, `{"field":"$new.created_by","not_in":["id-a"]}`},
		"$new.updated_by eq":     {`{"field":"$new.updated_by","eq":{"flow":"b"}}`, `{"field":"$new.updated_by","eq":"id-b"}`},
	} {
		got, fs, changed := resolveFlowRefs(tableOf(t, rowWhen(c.in)), stubFlows)
		if len(fs) != 0 || !changed {
			t.Errorf("%s: faults %v, changed %v", name, fs, changed)
		}
		if want := tableOf(t, rowWhen(c.want)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	// a table with no name is the same table, unchanged
	plain := tableOf(t, rowWhen(`{"field":"$actor.id","eq":"x"}`))
	if got, fs, changed := resolveFlowRefs(plain, stubFlows); changed || len(fs) != 0 || !reflect.DeepEqual(got, plain) {
		t.Errorf("plain table: %v %v %v", got, fs, changed)
	}
}

func TestFlowRefMisplaced(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ doc, ptr string }{
		"other field":     {rowWhen(`{"field":"owner_id","eq":{"flow":"a"}}`), "/rows/0/when/eq"},
		"gt on a stamp":   {rowWhen(`{"field":"created_by","gt":{"flow":"a"}}`), "/rows/0/when/gt"},
		"gt on id":        {rowWhen(`{"field":"$actor.id","gt":{"flow":"a"}}`), "/rows/0/when/gt"},
		"eq on via":       {rowWhen(`{"field":"$actor.via","eq":{"flow":"a"}}`), "/rows/0/when/eq"},
		"in on via":       {rowWhen(`{"field":"$actor.via","in":[{"flow":"a"}]}`), "/rows/0/when/in/0"},
		"in inputs":       {`{"inputs":[{"flow":"a"}],"rows":[]}`, "/inputs/0"},
		"in then":         {`{"rows":[{"key":"r","then":{"effect":{"flow":"a"}}}]}`, "/rows/0/then/effect"},
		"not a string":    {rowWhen(`{"field":"$actor.id","eq":{"flow":1}}`), "/rows/0/when/eq"},
		"a second member": {rowWhen(`{"field":"$actor.id","eq":{"flow":"a","x":1}}`), "/rows/0/when/eq"},
		"in a list of in": {rowWhen(`{"field":"$actor.id","in":[{"flow":"a","x":1}]}`), "/rows/0/when/in/0"},
	} {
		_, fs, _ := resolveFlowRefs(tableOf(t, c.doc), stubFlows)
		want := []condition.Fault{{Field: c.ptr, Code: FaultFlowRefMisplaced}}
		if len(fs) != 1 || fs[0].Field != want[0].Field || fs[0].Code != want[0].Code {
			t.Errorf("%s: %v, want %v", name, fs, want)
		}
	}
}

// An absent flow and one the caller may not read are one answer: the same code, pointer and detail.
func TestUnknownFlowOneCode(t *testing.T) {
	t.Parallel()
	doc := tableOf(t, rowWhen(`{"field":"$actor.id","eq":{"flow":"hidden"}}`))
	_, absent, _ := resolveFlowRefs(doc, func(string) (string, bool) { return "", false })
	_, unreadable, _ := resolveFlowRefs(doc, stubFlows) // stubFlows knows neither: the lookup says no for both
	if len(absent) != 1 || !reflect.DeepEqual(absent, unreadable) || absent[0].Code != FaultUnknownFlow || absent[0].Field != "/rows/0/when/eq" {
		t.Errorf("absent %v, unreadable %v", absent, unreadable)
	}
}
