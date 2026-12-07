// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// ActHookKey is a Digest resource whose Hook acts by the mode of hookMode; a person's create asks it twice, as the create and as the activate.
// CountRow is the resource it writes to.
type ActHookKey struct{ Schema }

type CountRow struct{ Schema }

var hookMode struct {
	sync.Mutex
	mode, shared string
}

func setHookMode(t *testing.T, mode, shared string) {
	t.Helper()
	set := func(mode, shared string) {
		hookMode.Lock()
		hookMode.mode, hookMode.shared = mode, shared
		hookMode.Unlock()
	}
	set(mode, shared)
	t.Cleanup(func() { set("", "") })
}

func (ActHookKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ActHookKey) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		hookMode.Lock()
		mode, shared := hookMode.mode, hookMode.shared
		hookMode.Unlock()
		activate := req.Op == OpPatch && req.Move == "activate"
		switch w := WriterFrom(ctx); {
		case mode == "count": // a new row on every call
			_, err := w.Create("count_row", map[string]any{"n": fmt.Sprint(req.Op, "/", req.Move)})
			return err
		case mode == "same": // the same row on every call
			return w.Patch("count_row", shared, map[string]any{"n": string(req.Op)})
		case mode == "refuse" && activate:
			return errors.New("not activated")
		case mode == "panic" && activate:
			panic("boom")
		}
		return nil
	}
}

func (CountRow) Fields() []Field { return []Field{String("n")} }

// Go-must: a person's create asks the Hook twice (the create, then the activate). A Hook that writes a NEW record on each call has both
// writes done; one that patches the SAME record on both calls fails the create (422, nothing stored: a Hook writes a record in one call
// only, and tells them by req.Move), never a silent pending key.
func TestAHookThatWritesOnBothCallsOfAPersonsCreate(t *testing.T) {
	digestAppOf(t, []Interface{ActHookKey{}, CountRow{}}, func(t *testing.T, u string, store model.Store) {
		setHookMode(t, "count", "")
		c, body := send(t, "POST", u+"/act_hook_keys", `{"name":"a"}`, "", person...)
		if val, _ := decode(t, body)["token"].(string); c != 201 || !keyShape.MatchString(val) {
			t.Fatalf("a Hook that writes a new row on each call: %d %s, want 201 and the value", c, body)
		}
		var got []string
		for _, r := range storedRows(t, store, "count_row") {
			got = append(got, fmt.Sprint(r["n"]))
		}
		if slices.Sort(got); !slices.Equal(got, []string{"create/", "patch/activate"}) {
			t.Errorf("rows written %v, want one of the create and one of the activate", got)
		}

		setHookMode(t, "", "")
		_, body = send(t, "POST", u+"/count_rows", `{"n":"x"}`, "", person...)
		shared := decode(t, body)["id"].(string)
		setHookMode(t, "same", shared)
		before := len(storedRows(t, store, "act_hook_key"))
		c, body = send(t, "POST", u+"/act_hook_keys", `{"name":"b"}`, "", person...)
		if c != 422 || strings.Contains(body, `"token"`) {
			t.Errorf("a Hook that patches one row on both calls: %d %s, want 422 and no value", c, body)
		}
		if n := len(storedRows(t, store, "act_hook_key")); n != before {
			t.Errorf("%d keys stored after a failed create, want %d", n, before)
		}
		for _, r := range storedRows(t, store, "count_row") {
			if r["id"] == shared && (r["n"] != "x" || fmt.Sprint(r["version"]) != "1") {
				t.Errorf("a failed create changed the shared row: %v", r)
			}
		}
	})
}

// Go-must: only the answer of the Hook is "no" to the activate of a create: an error it returns leaves the key pending (201, no value); a
// panic in that call fails the create (422), never a silent pending key, and nothing is stored.
func TestAHookThatRefusesOrPanicsOnTheActivateOfAPersonsCreate(t *testing.T) {
	digestAppOf(t, []Interface{ActHookKey{}, CountRow{}}, func(t *testing.T, u string, store model.Store) {
		setHookMode(t, "refuse", "")
		c, body := send(t, "POST", u+"/act_hook_keys", `{"name":"a"}`, "", person...)
		if made := decode(t, body); c != 201 || made["token"] != nil {
			t.Errorf("a Hook that refuses the activate: %d %s, want 201 and no value", c, body)
		}
		if rows := storedRows(t, store, "act_hook_key"); len(rows) != 1 || rows[0]["token"] != nil {
			t.Errorf("stored %v, want one pending key", rows)
		}
		setHookMode(t, "panic", "")
		c, body = send(t, "POST", u+"/act_hook_keys", `{"name":"b"}`, "", person...)
		if c != 422 || strings.Contains(body, `"token"`) {
			t.Errorf("a Hook that panics on the activate: %d %s, want 422 and no value", c, body)
		}
		if n := len(storedRows(t, store, "act_hook_key")); n != 1 {
			t.Errorf("%d keys stored, want the first alone", n)
		}
	})
}

// ActImmKey has an Immutable label; ActMoveKey declares the move activate. Their Hooks, in the mode "label" and "status", change the label
// and set the status back to pending on the activate.
type ActImmKey struct{ Schema }

type ActMoveKey struct{ Schema }

func (ActImmKey) Fields() []Field {
	return []Field{String("name"), String("label").Optional().Immutable(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ActImmKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookMode.Lock()
		defer hookMode.Unlock()
		if hookMode.mode == "label" && req.Move == "activate" {
			rec["label"] = "changed-by-activate"
		}
		return nil
	}
}

func (ActMoveKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active", "revoked").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ActMoveKey) Moves() []Move { return StatusKey{}.Moves() }
func (ActMoveKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookMode.Lock()
		defer hookMode.Unlock()
		if hookMode.mode == "status" && req.Move == "activate" {
			rec["status"] = "revoked" // an edge no move declares
		}
		return nil
	}
}

// refusedByTheActivate is a person's create the Hook ruins on the activate call (by mode): a 400 with code, no value, nothing stored.
func refusedByTheActivate(t *testing.T, schema Interface, mode, path, body, code, table string) {
	t.Helper()
	digestAppOf(t, []Interface{schema}, func(t *testing.T, u string, store model.Store) {
		setHookMode(t, mode, "")
		c, got := send(t, "POST", u+path, body, "", person...)
		if c != 400 || !strings.Contains(got, code) || strings.Contains(got, `"token"`) {
			t.Errorf("%d %s, want 400 %s and no value", c, got, code)
		}
		if rows := storedRows(t, store, table); len(rows) != 0 {
			t.Errorf("a refused create stored %v", rows)
		}
	})
}

// Go-must: an Immutable field the Hook changes on the activate call of a person's create is a 400 `immutable`, as on the route's activate.
func TestAHookCannotChangeAnImmutableFieldOnTheActivateOfACreate(t *testing.T) {
	refusedByTheActivate(t, ActImmKey{}, "label", "/act_imm_keys", `{"name":"a","label":"orig"}`, "immutable", "act_imm_key")
}

// Go-must: a status the Hook sets by an edge no move declares, on the activate call of a person's create, is a 400 `move_refused`.
func TestAHookCannotMoveTheStatusOffTheActivateOfACreate(t *testing.T) {
	refusedByTheActivate(t, ActMoveKey{}, "status", "/act_move_keys", `{"name":"a"}`, "move_refused", "act_move_key")
}

// The tables of these schemas let every request through (see digest_test.go).
func init() {
	for _, s := range []Interface{ActHookKey{}, CountRow{}, ActImmKey{}, ActMoveKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
}
