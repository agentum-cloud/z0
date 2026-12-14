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
		activate := req.Op == OpPatch && req.Action == "activate"
		switch w := WriterFrom(ctx); {
		case mode == "count": // a new row on every call
			_, err := w.Create("count_row", map[string]any{"n": fmt.Sprint(req.Op, "/", req.Action)})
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
//
//testhygiene:serial writes hookMode, package state other tests share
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
//
//testhygiene:serial writes hookMode, package state other tests share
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
		if hookMode.mode == "label" && req.Action == "activate" {
			rec["label"] = "changed-by-activate"
		}
		return nil
	}
}

func (ActMoveKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active", "revoked").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ActMoveKey) Actions() []Action { return StatusKey{}.Actions() }
func (ActMoveKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookMode.Lock()
		defer hookMode.Unlock()
		if req.Action != "activate" {
			return nil
		}
		switch hookMode.mode {
		case "revoked":
			rec["status"] = "revoked" // an edge no move declares
		case "pending":
			rec["status"] = "pending" // the move undone
		case "digest":
			rec["token"] = "p_forged"
		case "hint":
			rec["hint"] = "forged"
		}
		return nil
	}
}

// refusedByTheActivate is a person's create the Hook ruins on the activate call (by mode): the status with code, no value, nothing stored.
func refusedByTheActivate(t *testing.T, schema Interface, mode, path, body string, status int, code, table string) {
	t.Helper()
	digestAppOf(t, []Interface{schema}, func(t *testing.T, u string, store model.Store) {
		setHookMode(t, mode, "")
		c, got := send(t, "POST", u+path, body, "", person...)
		if c != status || !strings.Contains(got, code) || strings.Contains(got, `"token"`) {
			t.Errorf("%d %s, want %d %s and no value", c, got, status, code)
		}
		if rows := storedRows(t, store, table); len(rows) != 0 {
			t.Errorf("a refused create stored %v", rows)
		}
	})
}

// Go-must: an Immutable field the Hook changes on the activate call of a person's create is a 400 `immutable`, as on the route's activate.
//
//testhygiene:serial writes hookMode, package state other tests share
func TestAHookCannotChangeAnImmutableFieldOnTheActivateOfACreate(t *testing.T) {
	refusedByTheActivate(t, ActImmKey{}, "label", "/act_imm_keys", `{"name":"a","label":"orig"}`, 400, "immutable", "act_imm_key")
}

// Go-must: a Hook that returns nil on the activate but leaves the record other than the move makes (the status back at pending or at another
// state, the digest or the hint set) is a 422 hook_refused on both paths, a person's create and the route's activate, and stores nothing; a
// Hook that leaves the status at the To of the move still works.
//
//testhygiene:serial writes hookMode, package state other tests share
func TestAHookCannotUndoTheActivate(t *testing.T) {
	digestAppOf(t, []Interface{ActMoveKey{}}, func(t *testing.T, u string, store model.Store) {
		for _, mode := range []string{"pending", "revoked", "digest", "hint", "keep"} {
			setHookMode(t, mode, "")
			refused := mode != "keep"
			before := len(storedRows(t, store, "act_move_key"))

			c, got := send(t, "POST", u+"/act_move_keys", `{"name":"c"}`, "", person...)
			val, _ := decode(t, got)["token"].(string)
			switch {
			case refused && (c != 422 || !strings.Contains(got, "hook_refused") || val != ""):
				t.Errorf("%s, create: %d %s, want 422 hook_refused and no value", mode, c, got)
			case !refused && (c != 201 || !keyShape.MatchString(val)):
				t.Errorf("%s, create: %d %s, want 201 and the value", mode, c, got)
			}
			if n, want := len(storedRows(t, store, "act_move_key")), before+map[bool]int{true: 0, false: 1}[refused]; n != want {
				t.Errorf("%s, create: %d keys stored, want %d", mode, n, want)
			}

			_, got = send(t, "POST", u+"/act_move_keys", `{"name":"r"}`, "", asHeader("agent", "bot", "")...)
			id, _ := decode(t, got)["id"].(string)
			c, got = send(t, "POST", u+"/act_move_keys/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
			val, _ = decode(t, got)["token"].(string)
			switch {
			case refused && (c != 422 || !strings.Contains(got, "hook_refused") || val != ""):
				t.Errorf("%s, route: %d %s, want 422 hook_refused and no value", mode, c, got)
			case !refused && (c != 200 || !keyShape.MatchString(val)):
				t.Errorf("%s, route: %d %s, want 200 and the value", mode, c, got)
			}
			for _, r := range storedRows(t, store, "act_move_key") {
				if r["id"] == id && refused && (r["token"] != nil || r["hint"] != nil || r["status"] != "pending" || fmt.Sprint(r["version"]) != "1") {
					t.Errorf("%s, route: a refused activate changed the record: %v", mode, r)
				}
			}
		}
	})
}

// The tables of these schemas let every request through (see digest_test.go).
func init() {
	for _, s := range []Interface{ActHookKey{}, CountRow{}, ActImmKey{}, ActMoveKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
}
