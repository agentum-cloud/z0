// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"strings"
	"testing"
)

// A DoKey holds a Digest field: the value is made by a request and shown once, so a Do cannot make or activate one.
type DoKey struct{ Schema }

func (DoKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (DoKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending")}
}

// A Tx cannot create a Digest resource, nor activate one: it would mint a value nothing ever shows (a dead credential with an outbox row). Both
// fail the Do, whatever fn does with the error, and commit nothing.
func TestDoCannotMakeOrActivateADigestResource(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	for name, c := range map[string]func(tx Tx) error{
		"create": func(tx Tx) error { _, err := tx.Create("do_key", map[string]any{"name": "k"}); return err },
		"activate": func(tx Tx) error {
			_, err := tx.Action("do_key", "00000000-0000-4000-8000-000000000001", "activate", nil)
			return err
		},
	} {
		var swallowed error
		err := Do(ctx, As(ann), func(tx Tx) error {
			if err := privateRow(tx); err != nil {
				return err
			}
			swallowed = c(tx)
			return nil
		})
		if swallowed == nil || !strings.Contains(swallowed.Error(), "Digest") || err == nil || rowsIn(t, pool, "do_private")+rowsIn(t, pool, "do_keys")+rowsIn(t, pool, "z0_outbox") != 0 {
			t.Errorf("%s: the write answered %v, the Do %v, want a Digest refusal from both and nothing committed", name, swallowed, err)
		}
	}
}

func init() { rowsOf[reflect.TypeOf(DoKey{})] = "[" + allowRow + "]" }
