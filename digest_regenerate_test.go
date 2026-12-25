// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/cryptotest"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// Law: SecretDigest.regenerate_overlap (the tests of these Go-musts: HANDOFF-lean-18.6, numbers 1 to 7).

var (
	rotOverlap = &Setting[time.Duration]{Key: "test.rot.overlap", Default: time.Hour, Max: 24 * time.Hour, Doc: "How long the old value of a Rot still opens."}
	rotNone    = &Setting[time.Duration]{Key: "test.rot.none", Default: 0, Max: 24 * time.Hour, Doc: "A window of no time."}
	rotShape   = regexp.MustCompile(`^r_[A-Za-z0-9_-]{43}$`)
)

// Rot is a Digest resource with a previous digest and a window end (a window of one hour); RotNow has a window of no time.
type Rot struct{ Schema }

func (Rot) Fields() []Field {
	return []Field{String("name"), String("token").Digest("r_"), String("hint").HintOf("token", 6), String("old").PreviousOf("token", rotOverlap), Time("old_until").UntilOf("token")}
}

type RotNow struct{ Schema }

func (RotNow) Fields() []Field {
	return []Field{String("name"), String("token").Digest("r_"), String("old").PreviousOf("token", rotNone), Time("old_until").UntilOf("token")}
}

// ForgingRot is a Rot whose Hook, when forge is set, writes the previous digest and the window end on every update and patch.
type ForgingRot struct{ Schema }

func (ForgingRot) Fields() []Field {
	return []Field{String("name"), String("token").Digest("r_"), String("old").PreviousOf("token", rotOverlap), Time("old_until").UntilOf("token")}
}
func (ForgingRot) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		forge.Lock()
		defer forge.Unlock()
		if forge.on && (req.Op == OpPatch || req.Op == OpUpdate) {
			rec["old"], rec["old_until"] = forge.token, forge.hint
		}
		return nil
	}
}

func regen(t *testing.T, u, plural, id string, version int, who []string, more ...string) (int, string) {
	t.Helper()
	h := append(append(append([]string{}, who...), "If-Match", `"`+strconv.Itoa(version)+`"`), more...)
	return send(t, "POST", u+"/"+plural+"/"+id+"/regenerate", "", "", h...)
}

func rotCreate(t *testing.T, u, plural string) (id, value string) {
	t.Helper()
	c, body := send(t, "POST", u+"/"+plural, `{"name":"a"}`, "", person...)
	m := decode(t, body)
	id, value = fmt.Sprint(m["id"]), fmt.Sprint(m["token"])
	if c != 201 || !rotShape.MatchString(value) {
		t.Fatalf("create: %d %s", c, body)
	}
	return id, value
}

func rotRow(t *testing.T, store model.Store, resource, id string) model.Record {
	t.Helper()
	for _, r := range storedRows(t, store, resource) {
		if r["id"] == id {
			return r
		}
	}
	t.Fatalf("no %s row %s", resource, id)
	return nil
}

func rotTime(t *testing.T, v any) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(v))
	if err != nil {
		t.Fatalf("not a time: %v", v)
	}
	return at
}

// Go-must 1 and 5: only a person with no Via regenerates an active record (403 for any other chain, a pending record is refused, a deleted one is
// 404); the new value is shown once and never kept with the Idempotency-Key answer; the digest it replaces becomes the previous one; a second
// regenerate drops the digest before it at once.
func TestARegenerateShowsTheNewValueOnceToAPerson(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, Rot{})
	id, v1 := rotCreate(t, u, "rots")
	for name, who := range map[string][]string{
		"agent": asHeader("agent", "bot", ""), "service": asHeader("service", "job", ""), "unknown kind": asHeader("", "x", ""), "person via an agent": asHeader("person", "ann", "bot"),
	} {
		if c, body := regen(t, u, "rots", id, 1, who); c != 403 || rotShape.MatchString(body) {
			t.Errorf("%s: %d %s, want 403 and no value", name, c, body)
		}
	}
	if c, body := regen(t, u, "rots", id, 1, nil); c != 401 && c != 403 {
		t.Errorf("no principal: %d %s, want 401 or 403", c, body)
	}
	if r := rotRow(t, store, "rot", id); r["token"] != model.DigestHex(v1) || r["old"] != nil {
		t.Fatalf("a refused regenerate changed the row: %v", r)
	}
	_, body := send(t, "POST", u+"/rots", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
	if c, got := regen(t, u, "rots", fmt.Sprint(decode(t, body)["id"]), 1, person); c != 400 {
		t.Errorf("a pending record: %d %s, want 400: its move is the activate", c, got)
	}

	before := time.Now()
	c, got := regen(t, u, "rots", id, 1, person)
	v2 := fmt.Sprint(decode(t, got)["token"])
	if c != 200 || !rotShape.MatchString(v2) || v2 == v1 {
		t.Fatalf("regenerate: %d %s", c, got)
	}
	r := rotRow(t, store, "rot", id)
	if r["token"] != DigestOf(v2) || r["old"] != DigestOf(v1) || r["hint"] != v2[:6] { // DigestOf is the stored column: what a module compares with
		t.Errorf("stored %v / %v / %v, want the digest and hint of the new value and the digest of the old one as the previous", r["token"], r["old"], r["hint"])
	}
	if until := rotTime(t, r["old_until"]); until.Before(before.Add(time.Hour-time.Second)) || until.After(time.Now().Add(time.Hour+time.Second)) {
		t.Errorf("the window ends at %v, want the request instant plus the hour of the setting", until)
	}
	for _, accept := range []string{"application/json", "application/vnd.z0+json"} {
		_, read := send(t, "GET", u+"/rots/"+id, "", "", append(append([]string{}, person...), "Accept", accept)...)
		for _, leak := range []string{v1, v2, model.DigestHex(v1), model.DigestHex(v2), `"old"`, `"token"`} {
			if strings.Contains(read, leak) {
				t.Errorf("a get (%s) holds %q: %s", accept, leak, read)
			}
		}
	}

	c, got = regen(t, u, "rots", id, 2, person)
	v3 := fmt.Sprint(decode(t, got)["token"])
	if c != 200 || !rotShape.MatchString(v3) {
		t.Fatalf("second regenerate: %d %s", c, got)
	}
	r = rotRow(t, store, "rot", id)
	if r["old"] != model.DigestHex(v2) || r["token"] != model.DigestHex(v3) {
		t.Errorf("after two regenerates %v / %v, want the digests of the third and the second value", r["token"], r["old"])
	}
	for k, v := range r {
		if v == model.DigestHex(v1) {
			t.Errorf("the first value's digest is still held in %s: a second regenerate drops it at once", k)
		}
	}

	key := append(append([]string{}, person...), "Idempotency-Key", "k1")
	c, first := regen(t, u, "rots", id, 3, key)
	v4 := fmt.Sprint(decode(t, first)["token"])
	_, again := regen(t, u, "rots", id, 3, key)
	if c != 200 || !rotShape.MatchString(v4) || strings.Contains(again, v4) || strings.Contains(again, `"token"`) {
		t.Errorf("replay: first %d %s, again %s, want no value in the replay", c, first, again)
	}
	_ = store.View(t.Context(), func(tx model.Tx) error {
		k, ok, err := tx.LoadKey("ann"+model.ViaSep, "k1", time.Time{})
		if !ok || err != nil || strings.Contains(string(k.Value), v4) || strings.Contains(string(k.Value), model.DigestHex(v4)) {
			t.Errorf("the kept answer (found %v, %v) holds the value or its digest: %s", ok, err, k.Value)
		}
		return nil
	})

	if c, _ := send(t, "DELETE", u+"/rots/"+id, "", "", append(append([]string{}, person...), "If-Match", `"4"`)...); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	if c, body := regen(t, u, "rots", id, 4, person); c != 404 {
		t.Errorf("a deleted record: %d %s, want 404", c, body)
	}
}

// Go-must 4: the window ends at the instant of the request plus the setting; a window of no time ends at that instant.
func TestTheWindowOfARegenerateIsTheSettingFromTheRequestClock(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, RotNow{})
	id, _ := rotCreate(t, u, "rot_nows")
	if c, body := regen(t, u, "rot_nows", id, 1, person); c != 200 {
		t.Fatalf("regenerate: %d %s", c, body)
	}
	r := rotRow(t, store, "rot_now", id)
	if until, at := rotTime(t, r["old_until"]), rotTime(t, r["updated_at"]); !until.Equal(at) {
		t.Errorf("the window ends at %v, want the instant of the write %v (a window of 0 never opens the old value)", until, at)
	}
}

// Go-must 3: a create, PUT or PATCH that names the previous digest or the window end is 400 generated and changes nothing; a PUT or PATCH that
// leaves them out keeps both (the Go keeps the window end on a PUT, where the Lean model drops it, and fails closed); a Hook cannot set either.
//
//testhygiene:serial writes forge, package state other tests share
func TestThePreviousDigestAndTheWindowEndAreMadeByTheRegenerateAlone(t *testing.T) {
	u, store := appOver(t, digestActor, Rot{}, ForgingRot{})
	id, _ := rotCreate(t, u, "rots")
	if c, body := regen(t, u, "rots", id, 1, person); c != 200 {
		t.Fatalf("regenerate: %d %s", c, body)
	}
	before := rotRow(t, store, "rot", id)
	h := append(append([]string{}, person...), "If-Match", `"2"`)
	for _, field := range []string{"old", "old_until"} {
		for _, v := range []string{`"x"`, `"` + fmt.Sprint(before[field]) + `"`, `null`} {
			c, got := send(t, "POST", u+"/rots", `{"name":"b","`+field+`":`+v+`}`, "", person...)
			if c != 400 || !strings.Contains(got, `"generated"`) {
				t.Errorf("create naming %s=%s: %d %s", field, v, c, got)
			}
			c, got = send(t, "PUT", u+"/rots/"+id, `{"name":"b","`+field+`":`+v+`}`, "", h...)
			if c != 400 || !strings.Contains(got, `"generated"`) {
				t.Errorf("PUT naming %s=%s: %d %s", field, v, c, got)
			}
			c, got = send(t, "PATCH", u+"/rots/"+id, `{"`+field+`":`+v+`}`, "", append(append([]string{}, h...), mergePatch...)...)
			if c != 400 || !strings.Contains(got, `"generated"`) {
				t.Errorf("PATCH naming %s=%s: %d %s", field, v, c, got)
			}
		}
	}
	if len(storedRows(t, store, "rot")) != 1 || fmt.Sprint(rotRow(t, store, "rot", id)) != fmt.Sprint(before) {
		t.Errorf("a refused write changed the rows")
	}
	if c, got := send(t, "PUT", u+"/rots/"+id, `{"name":"b"}`, "", h...); c != 200 {
		t.Fatalf("PUT: %d %s", c, got)
	}
	if c, got := send(t, "PATCH", u+"/rots/"+id, `{"name":"c"}`, "", append(append(append([]string{}, person...), "If-Match", `"3"`), mergePatch...)...); c != 200 {
		t.Fatalf("PATCH: %d %s", c, got)
	}
	if r := rotRow(t, store, "rot", id); r["old"] != before["old"] || r["old_until"] != before["old_until"] || r["token"] != before["token"] {
		t.Errorf("a PUT and a PATCH that leave them out changed %v, want the previous digest, the window end and the digest kept", r)
	}

	t.Cleanup(stopForge)
	_, body := send(t, "POST", u+"/forging_rots", `{"name":"f"}`, "", person...)
	fid := fmt.Sprint(decode(t, body)["id"])
	setForge(model.DigestHex("r_known"), model.TimeText(time.Now().Add(time.Hour)))
	for i, op := range []string{"PATCH", "PUT"} {
		hh := append(append([]string{}, person...), "If-Match", `"`+strconv.Itoa(i+1)+`"`)
		if op == "PATCH" {
			hh = append(hh, mergePatch...)
		}
		if c, got := send(t, op, u+"/forging_rots/"+fid, `{"name":"g"}`, "", hh...); c != 200 {
			t.Fatalf("%s through a forging Hook: %d %s", op, c, got)
		}
	}
	stopForge()
	if r := rotRow(t, store, "forging_rot", fid); r["old"] != nil || r["old_until"] != nil {
		t.Errorf("a Hook set the previous digest %v or the window end %v", r["old"], r["old_until"])
	}
}

// Go-must 2: a draw is redone, with no 409, when a live row holds its digest as the current OR the previous one. The random source is fixed: a
// first run learns the draws of a create, an activate and a regenerate, and each later run seeds a row whose previous digest is one of them.
//
//testhygiene:serial cryptotest.SetGlobalRandom: the random source is the process's
func TestADrawHeldByAnotherRowAsItsPreviousDigestIsRedone(t *testing.T) {
	run := func(t *testing.T, held string) (create, activate, regenerated string) {
		u, store := appOver(t, digestActor, Rot{})
		cryptotest.SetGlobalRandom(t, 11) // after the app is up: both runs draw the same values in the same order
		seed := model.Record{"name": "held"}
		if held != "" {
			seed["old"] = model.DigestHex(held)
		}
		if err := store.Do(t.Context(), func(tx model.Tx) error {
			return tx.Insert("rot", model.NewRecord(seed, model.Stamp{At: time.Now(), By: "seed"}))
		}); err != nil {
			t.Fatal(err)
		}
		_, body := send(t, "POST", u+"/rots", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
		pending := fmt.Sprint(decode(t, body)["id"])
		id, create := rotCreate(t, u, "rots")
		c, body := send(t, "POST", u+"/rots/"+pending+"/activate", "", "", append(append([]string{}, person...), "If-Match", `"1"`)...)
		if activate = fmt.Sprint(decode(t, body)["token"]); c != 200 || !rotShape.MatchString(activate) {
			t.Fatalf("activate: %d %s, want 200 and a value", c, body)
		}
		c, body = regen(t, u, "rots", id, 1, person)
		if regenerated = fmt.Sprint(decode(t, body)["token"]); c != 200 || !rotShape.MatchString(regenerated) {
			t.Fatalf("regenerate: %d %s, want 200 and a value", c, body)
		}
		return create, activate, regenerated
	}
	var a, b, c string
	t.Run("learn the draws", func(t *testing.T) { a, b, c = run(t, "") })
	for name, held := range map[string]string{"create": a, "activate": b, "regenerate": c} {
		t.Run(name, func(t *testing.T) {
			if held == "" {
				t.Fatal("no draw learned")
			}
			x, y, z := run(t, held)
			if held == a && x == a || held == b && y == b || held == c && z == c {
				t.Errorf("the %s kept the draw %q that another row holds as its previous digest", name, held)
			}
		})
	}
}

// Go-must 7: concurrent regenerates of one record with the same If-Match: one wins, the others are refused with no value, and the stored
// digests are those of the winner's value and the value it replaced.
func TestConcurrentRegeneratesOfOneRecordShowOneValue(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, Rot{})
	id, v1 := rotCreate(t, u, "rots")
	const n = 6
	type answer struct {
		code int
		body string
	}
	out := make([]answer, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { out[i].code, out[i].body = regen(t, u, "rots", id, 1, person) })
	}
	wg.Wait()
	var winner string
	for _, a := range out {
		if a.code == 200 {
			if winner != "" {
				t.Errorf("two regenerates of version 1 won: %s and %s", winner, a.body)
			}
			winner = fmt.Sprint(decode(t, a.body)["token"])
		} else if strings.Contains(a.body, `"token"`) {
			t.Errorf("a refused regenerate (%d) holds a value: %s", a.code, a.body)
		}
	}
	if r := rotRow(t, store, "rot", id); !rotShape.MatchString(winner) || r["token"] != model.DigestHex(winner) || r["old"] != model.DigestHex(v1) {
		t.Errorf("stored %v / %v, want the digest of the winner %q and of the first value", r["token"], r["old"], winner)
	}
}
