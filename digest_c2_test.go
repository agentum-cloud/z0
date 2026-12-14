// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// ChainKey is a Digest resource whose Hook, by hookMode, writes through its Writer on the create call and on the activate call of a
// person's create, and refuses the activate: the writes of that call are dropped. ChainRow is a resource whose Hook writes in its turn,
// below the create's own write, after the activate call has been dropped.
type ChainKey struct{ Schema }

type ChainRow struct{ Schema }

func (ChainKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ChainKey) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		hookMode.Lock()
		mode, shared := hookMode.mode, hookMode.shared
		hookMode.Unlock()
		w := WriterFrom(ctx)
		switch {
		case req.Op == OpCreate:
			_, err := w.Create("chain_row", map[string]any{"n": "c"}) // below the create's write, after the activate call
			return err
		case req.Action != "activate":
			return nil
		case mode == "dropseen":
			if err := w.Patch("count_row", shared, map[string]any{"n": "activate"}); err != nil {
				return err
			}
		case mode == "droptotal":
			for range 999 { // with the create's own, the 1000 writes one client write may ask for
				if _, err := w.Create("count_row", map[string]any{"n": "activate"}); err != nil {
					return err
				}
			}
		}
		return errors.New("not activated")
	}
}

func (ChainRow) Fields() []Field { return []Field{String("n")} }
func (ChainRow) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		hookMode.Lock()
		mode, shared := hookMode.mode, hookMode.shared
		hookMode.Unlock()
		w := WriterFrom(ctx)
		if mode == "dropseen" && req.Op == OpCreate {
			return w.Patch("count_row", shared, map[string]any{"n": "inner"})
		}
		if mode == "droptotal" && req.Op == OpCreate {
			_, err := w.Create("count_row", map[string]any{"n": "inner"})
			return err
		}
		return nil
	}
}

// Go-must: the writes a Hook asked for while it was asked the activate of a person's create, when it refused, are dropped and no more count
// as written (a record) or against the bound (the number of writes) for the rest of the chain: the write the create's own Hook queued still
// runs, and writes the same record, or one more row, without a 422.
//
//testhygiene:serial writes hookMode, package state other tests share
func TestTheDroppedWritesOfAnActivateNoMoreCountInTheChain(t *testing.T) {
	digestAppOf(t, []Interface{ChainKey{}, ChainRow{}, CountRow{}}, func(t *testing.T, u string, store model.Store) {
		_, body := send(t, "POST", u+"/count_rows", `{"n":"x"}`, "", person...)
		shared := decode(t, body)["id"].(string)
		for _, mode := range []string{"dropseen", "droptotal"} {
			t.Run(mode, func(t *testing.T) {
				setHookMode(t, mode, shared)
				c, body := send(t, "POST", u+"/chain_keys", `{"name":"a"}`, "", person...)
				if made := decode(t, body); c != 201 || made["token"] != nil {
					t.Fatalf("%s: %d %s, want 201 and no value (the Hook refused the activate)", mode, c, body)
				}
				var inner, dropped int // new rows of the queued write, new rows of the dropped call
				for _, r := range storedRows(t, store, "count_row") {
					switch {
					case r["id"] == shared && mode == "dropseen" && r["n"] != "inner":
						t.Errorf("%s: the shared row is %v, want the one patch of the queued write", mode, r)
					case r["id"] == shared:
					case r["n"] == "inner":
						inner++
					default:
						dropped++
					}
				}
				if want := map[string]int{"dropseen": 0, "droptotal": 1}[mode]; inner != want || dropped != 0 {
					t.Errorf("%s: %d rows of the queued write and %d of the dropped call, want %d and 0", mode, inner, dropped, want)
				}
				if n := len(storedRows(t, store, "chain_row")); n == 0 {
					t.Errorf("%s: the write the create's Hook queued did not run", mode)
				}
			})
		}
	})
}

// TwoStrictKey has a second Strict field beside the status of its activate move, which the Hook sets on the activate call.
type TwoStrictKey struct{ Schema }

func (TwoStrictKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending").Strict(),
		Enum("state").Values("open", "closed").Default("open").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (TwoStrictKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending"), Act("close").Sets("state", "closed").From("open")}
}
func (TwoStrictKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookMode.Lock()
		defer hookMode.Unlock()
		if hookMode.mode == "state" && req.Action == "activate" {
			rec["state"] = "closed" // an edge another move makes
		}
		return nil
	}
}

// Go-must: the moves check runs on the record a Hook leaves on the activate call of a person's create, for the Strict fields other than the
// activate's own: a Hook that moves another Strict field on that call is a 400 action_refused and nothing is stored; one that leaves it, still works.
//
//testhygiene:serial writes hookMode, package state other tests share
func TestAHookCannotMoveAnotherStrictFieldOnTheActivateOfACreate(t *testing.T) {
	digestAppOf(t, []Interface{TwoStrictKey{}}, func(t *testing.T, u string, store model.Store) {
		setHookMode(t, "state", "")
		c, got := send(t, "POST", u+"/two_strict_keys", `{"name":"a"}`, "", person...)
		if c != 400 || !strings.Contains(got, "action_refused") || strings.Contains(got, `"token"`) {
			t.Errorf("a Hook that closes the key on the activate call: %d %s, want 400 action_refused and no value", c, got)
		}
		if rows := storedRows(t, store, "two_strict_key"); len(rows) != 0 {
			t.Errorf("a refused create stored %v", rows)
		}
		setHookMode(t, "", "")
		c, got = send(t, "POST", u+"/two_strict_keys", `{"name":"b"}`, "", person...)
		if val, _ := decode(t, got)["token"].(string); c != 201 || !keyShape.MatchString(val) {
			t.Errorf("a Hook that leaves the state: %d %s, want 201 and the value", c, got)
		}
	})
}

func init() {
	for _, s := range []Interface{ChainKey{}, ChainRow{}, TwoStrictKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
}
