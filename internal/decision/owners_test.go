// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// ownersIn is a store whose permission table of item is table and whose owners are ids, as z0_owner keeps them; read counts how often they are read.
type ownersIn struct {
	table, ids string
	err        error
	read       int
}

func (o *ownersIn) Get(resource, id string) (map[string]any, bool, error) {
	var t any
	if resource != model.ResDecisionVersion {
		return nil, false, nil
	}
	err := json.Unmarshal([]byte(o.table), &t)
	return map[string]any{"id": id, "decision_id": "d", "table": t}, true, err
}

func (o *ownersIn) List(resource string, _ int, _ ...model.Cond) ([]map[string]any, error) {
	if resource != model.ResDecision {
		return nil, nil
	}
	return []map[string]any{{"id": "d", "name": "items", "active_version_id": "v"}}, nil
}

func (o *ownersIn) OwnerIDs() (string, error) { o.read++; return o.ids, o.err }

// noOwners is a store with no way to say who owns.
type noOwners struct{ model.Reader }

func ownersTable(rows string) string {
	return `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}`
}

// $actor.owner is TRUE exactly when the actor's id is in the set in force, FALSE for any other and for no actor, and NULL when there is an actor and
// the set cannot be read: then an allow row on it grants nothing and a deny row on it refuses, whichever way it is written (Sources.owner_exact,
// owner_unreadable_closed). One judge answers them all, so its plan of the table is the kept one: nothing of an answer is in it.
func TestWhetherTheActorIsAnOwner(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	j := New([]model.Resource{item}, nil, Options{})
	cell := func(v string) string { return `{"field":"$actor.owner","eq":` + v + `}` }
	const all = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	allowing := func(v string) string {
		return ownersTable(`{"key":"r","when":{"all":[{"field":"$request.action","eq":"list"},` + cell(v) + `]},"then":{"effect":"allow"}}`)
	}
	denying := func(v string) string {
		return ownersTable(all + `,{"key":"r","when":` + cell(v) + `,"then":{"effect":"deny"}}`)
	}
	const yes, no, unknown = "true", "false", "unknown"
	for name, c := range map[string]struct {
		store *ownersIn
		req   model.Request
		is    string
	}{
		"an owner":                    {&ownersIn{ids: `["ann","bob"]`}, model.Request{Actor: "bob", Kind: "person"}, yes},
		"her agent":                   {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "ann", Via: "bot", Kind: "agent"}, yes},
		"another":                     {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "bob", Kind: "person"}, no},
		"a longer id":                 {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "anna", Kind: "person"}, no},
		"another case":                {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "Ann", Kind: "person"}, no},
		"an agent an owner is behind": {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "bot", Via: "ann", Kind: "agent"}, no},
		"a run of a flow":             {&ownersIn{ids: `["ann"]`}, model.Request{Actor: "flow-id", Via: "ann", Kind: "service"}, no},
		"no declaration":              {&ownersIn{}, model.Request{Actor: "ann", Kind: "person"}, no},
		"no actor":                    {&ownersIn{ids: `["ann"]`, err: errors.New("never read")}, model.Request{Handler: "h"}, no},
		"a set that is no list":       {&ownersIn{ids: `{"ann":1}`}, model.Request{Actor: "ann", Kind: "person"}, unknown},
		"a set that is null":          {&ownersIn{ids: `null`}, model.Request{Actor: "ann", Kind: "person"}, unknown},
		"a set cut short":             {&ownersIn{ids: `["ann"`}, model.Request{Actor: "ann", Kind: "person"}, unknown},
	} {
		c.req.Resource, c.req.Op, c.req.At = "item", model.OpList, time.Now()
		for _, v := range []string{"true", "false"} {
			for table, want := range map[string]bool{allowing(v): c.is == v, denying(v): c.is != v && c.is != unknown} {
				c.store.table = table
				d, err := j.Rules("item")(context.Background(), c.store, c.req)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if d.Allowed != want {
					t.Errorf("%s: allowed %v, want %v by %s", name, d.Allowed, want, table)
				}
				if undetermined := !d.Allowed && d.Why.Undecided; c.is == unknown && !undetermined {
					t.Errorf("%s: the refusal is decided (%+v), want one that says the row could not be judged by %s", name, d.Why, table)
				}
			}
		}
	}
	// a table that does not read it does not ask, and a failed read is the read's own error, never an answer
	quiet := &ownersIn{table: ownersTable(all), err: errors.New("never read")}
	req := model.Request{Resource: "item", Op: model.OpList, Actor: "ann", Kind: "person", At: time.Now()}
	if d, err := j.Rules("item")(context.Background(), quiet, req); err != nil || !d.Allowed || quiet.read != 0 {
		t.Errorf("a table that does not read it: %+v %v after %d reads", d, err, quiet.read)
	}
	broken := &ownersIn{table: allowing("true"), err: errors.New("the read failed")}
	if d, err := j.Rules("item")(context.Background(), broken, req); !errors.Is(err, broken.err) || d.Allowed {
		t.Errorf("a read that failed: %+v %v", d, err)
	}
	if d, err := j.Rules("item")(context.Background(), noOwners{&ownersIn{table: allowing("true")}}, req); err != nil || d.Allowed || !d.Why.Undecided {
		t.Errorf("a store that cannot say: %+v %v", d, err)
	}
}

// Every place of a table reads it: a row inside an any and a not, an input of its own and the where of an input's count, a value beside a field. In
// each the owner is told from another.
func TestAnyPlaceOfATableReadsTheOwner(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}, {Name: "closed", Type: model.Bool}}}
	cat := AppOf([]model.Resource{item})
	row := func(when string) string { return `{"key":"r","when":` + when + `,"then":{"effect":"allow"}}` }
	for name, table := range map[string]string{
		"a not in an any": ownersTable(row(`{"any":[{"not":{"field":"$actor.owner","eq":false}},{"field":"title","eq":"x"}]}`)),
		"a reference":     ownersTable(row(`{"field":"closed","ne":{"ref":"$actor.owner"}}`)),
		"an input": strings.Replace(ownersTable(row(`{"field":"$input.o","eq":true}`)), `"rows"`,
			`"inputs":[{"name":"o","value":{"ref":"$actor.owner"}}],"rows"`, 1),
	} {
		p := PlanOf(cat, "item", []byte(table))
		if p.Closed != "" {
			t.Fatalf("%s: %s", name, p.Closed)
		}
		if !p.owner {
			t.Errorf("%s: the plan does not say it reads the owner", name)
		}
		answer := func(is bool) string {
			a, _, err := p.Decide(model.Request{Resource: "item", Op: model.OpList, Actor: "ann", Kind: "person", At: time.Now()}, Credential{Owner: &is})
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("%+v", a)
		}
		if answer(true) == answer(false) {
			t.Errorf("%s: an owner and another are answered alike", name)
		}
	}
}
