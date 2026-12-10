// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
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
// fail the Do, whatever fn does with the error, and commit nothing. The create is refused by its Digest check; the activate of a pending key
// the actor can read is a write off core's route, refused as the Only entry refuses it: 403, no special case (Lean L5 activate_is_only).
func TestDoCannotMakeOrActivateADigestResource(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	const id = "00000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(t.Context(), `INSERT INTO do_keys (id, version, created_at, updated_at, name, status) VALUES ($1, 1, now(), now(), 'k', 'pending')`, id); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		write func(tx Tx) error
		is    func(error) bool
	}{
		"create": {func(tx Tx) error { _, err := tx.Create("do_key", map[string]any{"name": "k"}); return err },
			func(err error) bool { return err != nil && strings.Contains(err.Error(), "Digest") }},
		"activate of a key the actor reads": {func(tx Tx) error { _, err := tx.Action("do_key", id, "activate", nil); return err },
			func(err error) bool { return errors.Is(err, ErrForbidden) }},
	} {
		var swallowed error
		err := Do(ctx, As(ann), func(tx Tx) error {
			if err := privateRow(tx); err != nil {
				return err
			}
			swallowed = c.write(tx)
			return nil
		})
		var status string
		if err := pool.QueryRow(t.Context(), `SELECT status FROM do_keys WHERE id = $1`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if !c.is(swallowed) || err == nil || rowsIn(t, pool, "do_private")+rowsIn(t, pool, "z0_outbox") != 0 || rowsIn(t, pool, "do_keys") != 1 || status != "pending" {
			t.Errorf("%s: the write answered %v, the Do %v, want the refusal from both and nothing committed", name, swallowed, err)
		}
	}
}

func init() { rowsOf[reflect.TypeOf(DoKey{})] = "[" + allowRow + "]" }
