// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// $actor.chain, the list of the ids a request acts through: what an in reads, what it binds to, what it refuses.

package condition

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	chainA = "11111111-1111-4111-8111-111111111111"
	chainB = "22222222-2222-4222-8222-222222222222"
)

func chainEnv(chain any, n int64) Env {
	env := listEnv(nil)
	rec := map[string]any{"id": chainA}
	if chain != nil {
		rec["chain"], rec["chain_len"] = chain, n
	}
	env.Slots["actor"] = Slot{Rec: rec, Fields: []Field{{Name: "id", Kind: "string"}, {Name: "chain", Kind: "[]ref"}, {Name: "chain_len", Kind: "int"}}}
	return env
}

func TestTheActorChainRoundTrips(t *testing.T) {
	doc := `{"all":[{"field":"folder_id","in":{"ref":"$actor.chain"}},{"field":"folder_id","not_in":{"ref":"$actor.chain"}}]}`
	_, n, err := parsed(`[]`, doc)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(n); string(b) != doc {
		t.Errorf("condition: %s", b)
	}
}

// The chain binds as a list of constants of the id kind, in and not_in, as $actor.via does for strings.
func TestTheActorChainBindsAsTheIdsOfTheRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		op    string
		chain any
		want  model.Cond
	}{
		"in":              {"in", []string{chainA, chainB}, model.CondIn("folder_id", chainA, chainB)},
		"not_in":          {"not_in", []string{chainA, chainB}, model.CondNotIn("folder_id", chainA, chainB)},
		"in of a set":     {"in", []any{chainA}, model.CondIn("folder_id", chainA)},
		"in of none":      {"in", []string{}, model.CondTri(model.TriFalse)},
		"not_in of none":  {"not_in", []string{}, model.CondTri(model.TriTrue)},
		"in with no list": {"in", nil, model.CondTri(model.TriFalse)},
	} {
		_, n, err := parsed(`[]`, `{"field":"folder_id","`+tc.op+`":{"ref":"$actor.chain"}}`)
		if err != nil {
			t.Fatal(name, err)
		}
		got, err := n.Bind(chainEnv(tc.chain, 2))
		if err != nil {
			t.Fatal(name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// A save counts the chain as one member, as it counts $actor.via.
func TestTheActorChainIsOneMemberAtSave(t *testing.T) {
	_, n, err := parsed(`[]`, `{"field":"folder_id","in":{"ref":"$actor.chain"}}`)
	if err != nil {
		t.Fatal(err)
	}
	env := chainEnv(nil, 0)
	env.Worst = true
	got, err := n.Bind(env)
	if err != nil {
		t.Fatal(err)
	}
	if want := model.CondIn("folder_id", noRecordID); !reflect.DeepEqual(got, want) {
		t.Errorf("worst: %+v", got)
	}
}

// The chain holds ids: a column of another kind refuses it, and so does a use that is no in.
func TestTheActorChainIsRefusedWhereItIsNoIdList(t *testing.T) {
	for name, tc := range map[string]struct{ doc, code string }{
		"a string column": {`{"field":"name","in":{"ref":"$actor.chain"}}`, FaultKindMismatch},
		"an int column":   {`{"field":"size","not_in":{"ref":"$actor.chain"}}`, FaultKindMismatch},
		"an eq":           {`{"field":"folder_id","eq":{"ref":"$actor.chain"}}`, FaultKindMismatch},
		"another field":   {`{"field":"folder_id","in":{"ref":"$actor.nope"}}`, FaultWrongType},
	} {
		_, n, err := parsed(`[]`, tc.doc)
		if err == nil {
			err = n.Check(decl(chainEnv(nil, 0)))
		}
		if err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code) {
			t.Errorf("%s: %v (want %s)", name, err, tc.code)
		}
	}
}
