// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// ForgingKey is a Key whose Hook, when forge is set, writes the digest and the hint on every update and patch (the engine owns both).
type ForgingKey struct{ Schema }

var forge struct {
	sync.Mutex
	on          bool
	token, hint any
}

func (ForgingKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ForgingKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		forge.Lock()
		defer forge.Unlock()
		if forge.on && (req.Op == OpPatch || req.Op == OpUpdate) {
			rec["token"], rec["hint"] = forge.token, forge.hint
		}
		return nil
	}
}

func setForge(token, hint any) {
	forge.Lock()
	forge.on, forge.token, forge.hint = true, token, hint
	forge.Unlock()
}

func stopForge() {
	forge.Lock()
	forge.on = false
	forge.Unlock()
}

var mergePatch = []string{"Content-Type", "application/merge-patch+json"}

// Go-must: the engine owns the digest and the hint on EVERY write: what a Hook leaves in them on a patch or a replace is
// put back as stored. A forged digest on a pending key does not authenticate; a cleared one does not make an active key pending again.
//
//testhygiene:serial writes forge, package state other tests share
func TestAHookCannotForgeOrClearTheDigestOnAnUpdate(t *testing.T) {
	digestAppOf(t, []Interface{ForgingKey{}}, func(t *testing.T, u string, store model.Store) {
		t.Cleanup(stopForge)
		agent := asHeader("agent", "bot", "")
		for _, op := range []string{"PATCH", "PUT"} {
			// a pending key: the Hook forges a digest and a hint
			_, body := send(t, "POST", u+"/forging_keys", `{"name":"a"}`, "", agent...)
			pending := decode(t, body)["id"].(string)
			setForge(model.DigestHex("p_known"), "p_know")
			h := append(append([]string{}, person...), "If-Match", `"1"`)
			payload := `{"name":"b"}`
			if op == "PATCH" {
				h = append(h, mergePatch...)
			}
			if c, got := send(t, op, u+"/forging_keys/"+pending, payload, "", h...); c != 200 {
				t.Fatalf("%s of a pending key: %d %s", op, c, got)
			}
			stopForge()
			for _, r := range storedRows(t, store, "forging_key") {
				if r["id"] == pending && (r["token"] != nil || r["hint"] != nil) {
					t.Errorf("%s: a Hook put a digest %v or a hint %v on a pending key", op, r["token"], r["hint"])
				}
			}

			// an active key: the Hook clears both; the key stays active and a second activate shows no second value
			_, body = send(t, "POST", u+"/forging_keys", `{"name":"c"}`, "", person...)
			made := decode(t, body)
			active, val := made["id"].(string), made["token"].(string)
			setForge(nil, nil)
			if c, got := send(t, op, u+"/forging_keys/"+active, payload, "", h...); c != 200 {
				t.Fatalf("%s of an active key: %d %s", op, c, got)
			}
			stopForge()
			for _, r := range storedRows(t, store, "forging_key") {
				if r["id"] == active && (r["token"] != model.DigestHex(val) || r["hint"] != val[:6]) {
					t.Errorf("%s: a Hook changed the digest %v or hint %v of an active key", op, r["token"], r["hint"])
				}
			}
			c, got := send(t, "POST", u+"/forging_keys/"+active+"/activate", "", "", append(person, "If-Match", `"2"`)...)
			if c == 200 || strings.Contains(got, `"token"`) {
				t.Errorf("%s: a second activate of the key a Hook cleared: %d %s, want a refusal with no value", op, c, got)
			}
		}
	})
}

// Go-must: on a resource with a Digest field, a body of any write (create, PUT, PATCH, activate)
// that names created_at, the digest or the hint is 400 generated, whatever the value (the stored one included): the window cannot be moved
// and the digest cannot be written by a client. The activate takes no other member either (400 unknown_field), and stores nothing.
func TestABodyThatNamesTheClockTheDigestOrTheHintIsRefusedOnEveryWrite(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		_, body := send(t, "POST", u+"/keys", `{"name":"a"}`, "", person...)
		made := decode(t, body)
		active, val := made["id"].(string), made["token"].(string)
		pending, _ := pendingKey(t, u)
		before := storedRows(t, store, "key")
		values := map[string]string{"created_at": `"2020-01-01T00:00:00Z"`, "token": `"` + model.DigestHex(val) + `"`, "hint": `"` + val[:6] + `"`}
		refused := func(what string, c int, got, code string) {
			t.Helper()
			if c != 400 || !strings.Contains(got, `"`+code+`"`) {
				t.Errorf("%s: %d %s, want 400 %s", what, c, got, code)
			}
		}
		for field, v := range values {
			c, got := send(t, "POST", u+"/keys", `{"name":"b","`+field+`":`+v+`}`, "", person...)
			refused("create naming "+field, c, got, "generated")
			c, got = send(t, "PUT", u+"/keys/"+active, `{"name":"b","`+field+`":`+v+`}`, "", append(person, "If-Match", `"1"`)...)
			refused("PUT naming "+field, c, got, "generated")
			c, got = send(t, "PATCH", u+"/keys/"+active, `{"`+field+`":`+v+`}`, "", append(append(person, "If-Match", `"1"`), mergePatch...)...)
			refused("PATCH naming "+field, c, got, "generated")
			c, got = send(t, "POST", u+"/keys/"+pending+"/activate", `{"`+field+`":`+v+`}`, "", append(person, "If-Match", `"1"`)...)
			refused("activate naming "+field, c, got, "generated")
		}
		c, got := send(t, "POST", u+"/keys/"+pending+"/activate", `{"name":"x"}`, "", append(person, "If-Match", `"1"`)...)
		refused("activate with a member that is no input", c, got, "unknown_field")
		after := storedRows(t, store, "key")
		if !reflect.DeepEqual(before, after) {
			t.Errorf("a refused write changed the rows:\nbefore %v\nafter  %v", before, after)
		}
		if c, got := send(t, "POST", u+"/keys/"+pending+"/activate", `{}`, "", append(person, "If-Match", `"1"`)...); c != 200 || !strings.Contains(got, `"token"`) {
			t.Errorf("activate with an empty object: %d %s, want the value", c, got)
		}
	})
}

// SelfNester is a Digest resource whose Hook, in the create of a record named outer, creates another of its own resource, and in the create of
// one named outer-key creates a Key (another Digest resource), through the Writer.
type SelfNester struct{ Schema }

func (SelfNester) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (SelfNester) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		switch rec["name"] {
		case "outer":
			_, err := WriterFrom(ctx).Create("self_nester", map[string]any{"name": "inner"})
			return err
		case "outer-key":
			_, err := WriterFrom(ctx).Create("key", map[string]any{"name": "inner"})
			return err
		}
		return nil
	}
}

// Go-must 9a: a create nested inside the create of a Digest resource, of the same resource or of another, has no holder: it is refused
// 400 generated, nothing is made, and the answer of the outer create holds no value (it never holds the inner key's).
func TestACreateNestedInADigestCreateNeverFillsTheOuterAnswer(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{SelfNester{}, Key{}}, func(t *testing.T, u string, store model.Store) {
		for _, name := range []string{"outer", "outer-key"} {
			c, body := send(t, "POST", u+"/self_nesters", `{"name":"`+name+`"}`, "", person...)
			if c != 422 || strings.Contains(body, `"token"`) { // the hook wrote an invalid record: the inner create is refused generated
				t.Errorf("%s: %d %s, want 422 hook_refused and no value", name, c, body)
			}
		}
		if n, k := len(storedRows(t, store, "self_nester")), len(storedRows(t, store, "key")); n != 0 || k != 0 {
			t.Errorf("a nested create made %d self_nester and %d key rows, want none", n, k)
		}
	})
}

// controlsOf is the _controls of the hypermedia document of a record, as the actor sees it.
func controlsOf(t *testing.T, url string, who []string) map[string]any {
	t.Helper()
	c, body := send(t, "GET", url, "", "", append(append([]string{}, who...), "Accept", "application/vnd.z0+json")...)
	if c != 200 {
		t.Fatalf("GET %s: %d %s", url, c, body)
	}
	controls, _ := decode(t, body)["_controls"].(map[string]any)
	return controls
}

// Go-must (the write and its control agree): the document of a pending key offers the activate control to a person the table allows, and only then: the
// control is there exactly when the write would be 200. An agent, a table that denies activate, an active key and an expired one get none.
func TestTheProbeOffersTheActivateControlWhereTheWriteWouldBeAllowed(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{Key{}, NoActivateKey{}}, func(t *testing.T, u string, store model.Store) {
		agent := asHeader("agent", "bot", "")
		mk := func(path string, who []string) string {
			c, body := send(t, "POST", u+path, `{"name":"k"}`, "", who...)
			if c != 201 {
				t.Fatalf("create: %d %s", c, body)
			}
			return u + path + "/" + decode(t, body)["id"].(string)
		}
		pending, active, expired, denied := mk("/keys", agent), mk("/keys", person), mk("/keys", agent), mk("/no_activate_keys", agent)
		if err := store.Do(t.Context(), func(tx model.Tx) error {
			rec, _, err := tx.Get("key", expired[strings.LastIndex(expired, "/")+1:])
			if err != nil {
				return err
			}
			rec["created_at"] = model.TimeText(time.Now().Add(-25 * time.Hour))
			return tx.Update("key", rec)
		}); err != nil {
			t.Fatal(err)
		}
		for name, tc := range map[string]struct {
			url  string
			who  []string
			want bool
		}{
			"a person, a pending key":                {pending, person, true},
			"an agent":                               {pending, agent, false},
			"a person via an agent":                  {pending, asHeader("person", "ann", "bot"), false},
			"a person, an active key":                {active, person, false},
			"a person, an expired pending key":       {expired, person, false},
			"a person, a table that denies activate": {denied, person, false},
		} {
			if _, has := controlsOf(t, tc.url, tc.who)["activate"]; has != tc.want {
				t.Errorf("%s: the document offers the activate control: %v, want %v", name, has, tc.want)
			}
		}
		if c, body := send(t, "POST", pending+"/activate", "", "", append(person, "If-Match", `"1"`)...); c != 200 { // what the control promises
			t.Errorf("the control is offered but the write answers %d %s", c, body)
		}
		for _, who := range [][]string{person, agent} { // and once it is made, no control is left
			if _, has := controlsOf(t, pending, who)["activate"]; has {
				t.Errorf("an active key still offers the activate control to %v", who)
			}
		}
	})
}

// StatusKey declares the move activate (a Strict status, pending to active) beside its Digest field.
type StatusKey struct{ Schema }

func (StatusKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (StatusKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending")}
}

// Go-must: the declared activate move is made with the value in one write (status and digest together), and no other write makes
// that edge: a PATCH of the status by an agent or a person is refused, so no key is active with no value, or stuck.
func TestTheStatusOfAKeyMovesByActivateAlone(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{StatusKey{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/status_keys", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
		id := decode(t, body)["id"].(string)
		if c != 201 || id == "" {
			t.Fatalf("pending create: %d %s", c, body)
		}
		for name, who := range map[string][]string{"agent": asHeader("agent", "bot", ""), "person": person} {
			c, got := send(t, "PATCH", u+"/status_keys/"+id, `{"status":"active"}`, "", append(append(who, "If-Match", `"1"`), mergePatch...)...)
			if c != 403 { // the activate is core's Only entry: a write its route did not make is refused as Only refuses (Lean L5 activate_is_only)
				t.Errorf("%s: PATCH status=active: %d %s, want 403", name, c, got)
			}
			if c, got = send(t, "PUT", u+"/status_keys/"+id, `{"name":"p","status":"active"}`, "", append(who, "If-Match", `"1"`)...); c != 403 {
				t.Errorf("%s: PUT status=active: %d %s, want 403", name, c, got)
			}
		}
		if r := storedRows(t, store, "status_key")[0]; r["status"] != "pending" || r["token"] != nil || fmt.Sprint(r["version"]) != "1" {
			t.Fatalf("a refused PATCH changed the key: %v", r)
		}
		c, got := send(t, "POST", u+"/status_keys/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
		val, _ := decode(t, got)["token"].(string)
		if c != 200 || !keyShape.MatchString(val) {
			t.Fatalf("activate: %d %s", c, got)
		}
		if r := storedRows(t, store, "status_key")[0]; r["status"] != "active" || r["token"] != model.DigestHex(val) {
			t.Errorf("after the activate %v, want status active and the digest of the value, in one write", r)
		}
	})
}

// Go-must: a person's create of a resource that declares the move activate does both in one write: it is stored active, with its digest;
// the create of an agent is stored pending with none, and cannot name active; the key a person made cannot be activated again.
func TestAPersonsCreateEndsActiveAndAnAgentsPending(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{StatusKey{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/status_keys", `{"name":"mine"}`, "", person...)
		made := decode(t, body)
		val, _ := made["token"].(string)
		if c != 201 || !keyShape.MatchString(val) || made["status"] != "active" {
			t.Fatalf("a person's create: %d %s, want 201, the value and status active", c, body)
		}
		if c, body = send(t, "POST", u+"/status_keys", `{"name":"theirs"}`, "", asHeader("agent", "bot", "")...); c != 201 {
			t.Fatalf("an agent's create: %d %s", c, body)
		}
		for _, r := range storedRows(t, store, "status_key") {
			switch r["name"] {
			case "mine":
				if r["status"] != "active" || r["token"] != model.DigestHex(val) || r["hint"] != val[:6] {
					t.Errorf("a person's create is stored %v, want active with the digest and the hint of the value", r)
				}
			case "theirs":
				if r["status"] != "pending" || r["token"] != nil || r["hint"] != nil {
					t.Errorf("an agent's create is stored %v, want pending with no digest", r)
				}
			}
		}
		if c, got := send(t, "POST", u+"/status_keys", `{"name":"x","status":"active"}`, "", asHeader("agent", "bot", "")...); c != 400 || !strings.Contains(got, "action_refused") {
			t.Errorf("an agent's create of status active: %d %s, want 400 action_refused (no digest)", c, got)
		}
		c, got := send(t, "POST", u+"/status_keys/"+made["id"].(string)+"/activate", "", "", append(person, "If-Match", `"1"`)...)
		if c != 400 || !strings.Contains(got, "action_refused") || strings.Contains(got, `"token"`) {
			t.Errorf("a second activate of a person's key: %d %s, want 400 action_refused and no value", c, got)
		}
	})
}

// GatedKey is a StatusKey whose table lets everything through but the action activate.
type GatedKey struct{ Schema }

func (GatedKey) Fields() []Field   { return StatusKey{}.Fields() }
func (GatedKey) Actions() []Action { return StatusKey{}.Actions() }

// Go-must: a person's create is judged as the activate too: a table that allows the create and denies the activate gives the person a
// pending key (201, no value, no digest, status pending), and its own activate is a 403.
func TestAPersonWhoMayNotActivateGetsAPendingKey(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{GatedKey{}, StatusKey{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/gated_keys", `{"name":"g"}`, "", person...)
		made := decode(t, body)
		if c != 201 || made["token"] != nil || made["status"] != "pending" {
			t.Fatalf("create under a table that denies the activate: %d %s, want 201, pending, no value", c, body)
		}
		if r := storedRows(t, store, "gated_key")[0]; r["status"] != "pending" || r["token"] != nil || r["hint"] != nil {
			t.Errorf("stored %v, want a pending key with no digest and no hint", r)
		}
		if c, got := send(t, "POST", u+"/gated_keys/"+made["id"].(string)+"/activate", "", "", append(person, "If-Match", `"1"`)...); c != 403 {
			t.Errorf("activate under the same table: %d %s, want 403", c, got)
		}
		c, body = send(t, "POST", u+"/status_keys", `{"name":"s"}`, "", person...) // the table that allows both
		if made := decode(t, body); c != 201 || made["status"] != "active" || !keyShape.MatchString(made["token"].(string)) {
			t.Errorf("create under a table that allows both: %d %s, want 201, active and one value", c, body)
		}
	})
}

// InputKey is a StatusKey whose move activate declares one input, a short note.
type InputKey struct{ Schema }

func (InputKey) Fields() []Field {
	return []Field{String("name"), String("note").Optional().MaxLen(5), Enum("status").Values("pending", "active").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (InputKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending").Input("note")}
}

// Go-must: the body of the activate is validated as a patch is: a member that is no input of the declared move
// (name, status, the digest) is refused, an input with an invalid value is refused, and a refused activate writes nothing and shows no value.
func TestTheBodyOfAnActivateIsValidatedAsAPatchIs(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{InputKey{}}, func(t *testing.T, u string, store model.Store) {
		_, body := send(t, "POST", u+"/input_keys", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
		id := decode(t, body)["id"].(string)
		before := storedRows(t, store, "input_key")
		for name, tc := range map[string]struct{ body, code string }{
			"the name":               {`{"name":"x"}`, "unknown_field"},
			"the status":             {`{"status":"active"}`, "unknown_field"},
			"an invalid input":       {`{"note":"far too long"}`, ""},
			"an input of a bad type": {`{"note":7}`, ""},
		} {
			c, got := send(t, "POST", u+"/input_keys/"+id+"/activate", tc.body, "", append(person, "If-Match", `"1"`)...)
			if c != 400 || !strings.Contains(got, tc.code) || strings.Contains(got, `"token"`) {
				t.Errorf("a body naming %s: %d %s, want 400 %s and no value", name, c, got, tc.code)
			}
		}
		if after := storedRows(t, store, "input_key"); !reflect.DeepEqual(before, after) {
			t.Errorf("a refused activate changed the rows:\nbefore %v\nafter  %v", before, after)
		}
		c, got := send(t, "POST", u+"/input_keys/"+id+"/activate", `{"note":"ok"}`, "", append(person, "If-Match", `"1"`)...)
		if r := storedRows(t, store, "input_key")[0]; c != 200 || r["note"] != "ok" || r["status"] != "active" || r["token"] == nil {
			t.Errorf("a valid input: %d %s, stored %v, want the note kept and the key active", c, got, r)
		}
	})
}

// The tables of these schemas let every request through (see digest_test.go).
func init() {
	for _, s := range []Interface{ForgingKey{}, StatusKey{}, SelfNester{}, InputKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
	rowsOf[reflect.TypeOf(GatedKey{})] = `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
}
