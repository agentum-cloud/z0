// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// Each test names the rule of a Digest field it runs.

// Key holds a Digest field and the hint z0 fills; Note is a resource a Hook of Key writes to.
type Key struct{ Schema }

func (Key) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6), String("copy").Optional()}
}

var (
	keyShape = regexp.MustCompile(`^p_[A-Za-z0-9_-]{43}$`)
	asHeader = func(kind, id, via string) []string {
		return []string{"X-Test-Kind", kind, "X-Test-ID", id, "X-Test-Via", via}
	}
	person = asHeader("person", "ann", "")
)

// digestActor says who acts from the headers of the request: kind, id, via.
func digestActor(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := model.Actor{ID: r.Header.Get("X-Test-ID"), Via: r.Header.Get("X-Test-Via"), Kind: model.Kind(r.Header.Get("X-Test-Kind"))}
		h.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), a)))
	})
}

// digestApp is the Key service on PostgreSQL, with the actor of the headers.
func digestApp(t *testing.T, f func(t *testing.T, u string, store model.Store)) {
	t.Helper()
	u, store := appOver(t, digestActor, Key{})
	f(t, u, store)
}

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	return m
}

// The value is answered once to a person with no Via, the column holds its SHA-256, and no read holds the value or the digest.
func TestADigestCreateAnswersTheValueOnce(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/keys", `{"name":"a"}`, "", person...)
		if c != 201 {
			t.Fatalf("create: %d %s", c, body)
		}
		made := decode(t, body)
		val, _ := made["token"].(string)
		if !keyShape.MatchString(val) {
			t.Fatalf("the 201 holds token %q, want p_ and 43 characters", val)
		}
		if made["hint"] != val[:6] {
			t.Errorf("hint %v, want %q: the first 6 characters of the value", made["hint"], val[:6])
		}
		stored := storedRows(t, store, "key")[0]
		if stored["token"] != model.DigestHex(val) {
			t.Errorf("stored %v, want the hex SHA-256 of the value", stored["token"])
		}
		digest, _ := stored["token"].(string)
		id := made["id"].(string)
		for _, path := range []string{"/keys/" + id, "/keys", "/keys/" + id + "?expand=x"} {
			for _, accept := range []string{"application/json", "application/vnd.z0+json"} {
				_, got := send(t, "GET", u+path, "", "", append(person, "Accept", accept)...)
				if strings.Contains(got, val) || strings.Contains(got, digest) || strings.Contains(got, `"token"`) {
					t.Errorf("GET %s (%s) holds the value or the digest: %s", path, accept, got)
				}
			}
		}
	})
}

// No store of the answer, no ETag, no cache.
func TestTheValueIsAnsweredNoStore(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, _ model.Store) {
		id, etag := pendingKey(t, u)
		for _, c := range []struct{ name, path, body, accept string }{
			{"create", "/keys", `{"name":"a"}`, ""},
			{"hypermedia create", "/keys", `{"name":"b"}`, "application/vnd.z0+json"},
			{"activate", "/keys/" + id + "/activate", "", ""},
		} {
			req, _ := http.NewRequest("POST", u+c.path, strings.NewReader(c.body))
			if c.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if c.accept != "" {
				req.Header.Set("Accept", c.accept)
			}
			if c.name == "activate" {
				req.Header.Set("If-Match", etag)
			}
			for i := 0; i < len(person); i += 2 {
				req.Header.Set(person[i], person[i+1])
			}
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if !strings.Contains(string(b), `"token"`) {
				t.Errorf("%s: %d %s holds no value", c.name, r.StatusCode, b)
			}
			if cc := r.Header.Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control %q, want no-store", c.name, cc)
			}
			if p := r.Header.Get("Pragma"); p != "no-cache" {
				t.Errorf("%s: Pragma %q, want no-cache (D219)", c.name, p)
			}
		}
	})
}

// A create, PUT or PATCH body that names the field, or its hint, is 400 generated, whatever the value, the stored hex included.
func TestABodyThatNamesADigestIsRefused(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		_, body := send(t, "POST", u+"/keys", `{"name":"a"}`, "", person...)
		made := decode(t, body)
		id, etag := made["id"].(string), `"`+"1"+`"`
		digest, _ := storedRows(t, store, "key")[0]["token"].(string)
		for _, v := range []string{`"p_random"`, `"` + digest + `"`, `null`, `1`} {
			for _, field := range []string{"token", "hint"} {
				c, got := send(t, "POST", u+"/keys", `{"name":"b","`+field+`":`+v+`}`, "", person...)
				if c != 400 || !strings.Contains(got, `"generated"`) {
					t.Errorf("create naming %s=%s: %d %s", field, v, c, got)
				}
				c, got = send(t, "PUT", u+"/keys/"+id, `{"name":"b","`+field+`":`+v+`}`, "", append(person, "If-Match", etag)...)
				if field == "token" && (c != 400 || !strings.Contains(got, `"generated"`)) {
					t.Errorf("PUT naming %s=%s: %d %s", field, v, c, got)
				}
				c, got = send(t, "PATCH", u+"/keys/"+id, `{"`+field+`":`+v+`}`, "", append(person, "If-Match", etag, "Content-Type", "application/merge-patch+json")...)
				if field == "token" && (c != 400 || !strings.Contains(got, `"generated"`)) {
					t.Errorf("PATCH naming %s=%s: %d %s", field, v, c, got)
				}
			}
		}
		if n := len(storedRows(t, store, "key")); n != 1 {
			t.Errorf("%d rows, want the one made without a name for the field", n)
		}
	})
}

// A PUT that omits the Digest field and its hint keeps both (they are server fields, never cleared by a replace) and shows no value.
func TestAPutThatOmitsTheDigestKeepsIt(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		_, body := send(t, "POST", u+"/keys", `{"name":"a"}`, "", person...)
		made := decode(t, body)
		id, val := made["id"].(string), made["token"].(string)
		before := storedRows(t, store, "key")[0]
		c, got := send(t, "PUT", u+"/keys/"+id, `{"name":"b"}`, "", append(person, "If-Match", `"1"`)...)
		if c != 200 || strings.Contains(got, val) || strings.Contains(got, `"token"`) || !strings.Contains(got, `"b"`) {
			t.Fatalf("PUT: %d %s, want 200, the new name and no value", c, got)
		}
		after := storedRows(t, store, "key")[0]
		if after["name"] != "b" || after["token"] != before["token"] || after["token"] != model.DigestHex(val) || after["hint"] != before["hint"] || after["hint"] != val[:6] {
			t.Errorf("after the PUT %v, want the name changed and the digest %v and hint %v kept", after, before["token"], before["hint"])
		}
	})
}

// A replay answers the kept answer, which shows no value; the idempotency row holds neither value nor digest.
func TestAReplayOfADigestCreateNeverHoldsTheValue(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		h := append(person, "Idempotency-Key", "k1")
		c, body := send(t, "POST", u+"/keys", `{"name":"a"}`, "", h...)
		val, _ := decode(t, body)["token"].(string)
		if c != 201 || val == "" {
			t.Fatalf("first: %d %s", c, body)
		}
		c, again := send(t, "POST", u+"/keys", `{"name":"a"}`, "", h...)
		if c != 201 || strings.Contains(again, val) || strings.Contains(again, `"token"`) {
			t.Errorf("replay: %d %s", c, again)
		}
		digest := model.DigestHex(val)
		_ = store.View(t.Context(), func(tx model.Tx) error {
			k, ok, err := tx.LoadKey("ann"+model.ViaSep, "k1", time.Time{})
			if !ok || err != nil || strings.Contains(string(k.Value), val) || strings.Contains(string(k.Value), digest) {
				t.Errorf("the kept answer (found %v, %v) holds the value or the digest: %s", ok, err, k.Value)
			}
			return nil
		})
	})
}

// The value is answered to a person with no Via only (model.Actor.Persons); every other chain, a person via a person included, gets
// a pending record (no value, no digest, no hint); no principal is refused and makes no record.
func TestOnlyAPrincipalWithNoViaIsShownTheValue(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		for name, who := range map[string][]string{
			"agent":                 asHeader("agent", "bot", ""),
			"service":               asHeader("service", "job", ""),
			"unknown kind":          asHeader("", "x", ""),
			"person via an agent":   asHeader("person", "ann", "bot"),
			"person via a service":  asHeader("person", "ann", "job"),
			"person via an unknown": asHeader("person", "ann", "who"),
			"person via a person":   asHeader("person", "ann", "bob"),
			"a stray word":          asHeader("admin", "ann", ""),
		} {
			c, body := send(t, "POST", u+"/keys", `{"name":"`+name+`"}`, "", who...)
			if c != 201 || strings.Contains(body, `"token"`) || strings.Contains(body, `"hint"`) {
				t.Errorf("%s: %d %s, want a pending 201 with no value and no hint", name, c, body)
			}
		}
		for _, r := range storedRows(t, store, "key") {
			if r["token"] != nil || r["hint"] != nil {
				t.Errorf("a pending row holds a digest or a hint: %v", r)
			}
		}
		before := len(storedRows(t, store, "key"))
		if c, body := send(t, "POST", u+"/keys", `{"name":"nobody"}`, ""); c != 400 || !strings.Contains(body, `"generated"`) {
			t.Errorf("no principal: %d %s, want 400 generated", c, body)
		}
		if n := len(storedRows(t, store, "key")); n != before {
			t.Errorf("a create with no principal made a row")
		}
	})
}

// A create by a person with no Via and no holder (/batch, a Writer) is refused 400 generated and makes no row; a person via a person
// in /batch gets a pending row, never a value (L1).
func TestADigestCreateWithoutTheRouteIsRefused(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/batch", `{"operations":[{"op":"create","resource":"keys","body":{"name":"a"}}]}`, "", person...)
		if c != 400 && c != 422 {
			t.Errorf("batch: %d %s, want a refusal", c, body)
		}
		if !strings.Contains(body, "generated") {
			t.Errorf("batch: %s, want code generated", body)
		}
		if n := len(storedRows(t, store, "key")); n != 0 {
			t.Errorf("batch made %d rows", n)
		}
		c, body = send(t, "POST", u+"/batch", `{"operations":[{"op":"create","resource":"keys","body":{"name":"a"}}]}`, "", asHeader("person", "ann", "bob")...)
		if c != 200 && c != 201 || strings.Contains(body, `"token"`) || strings.Contains(body, `"hint"`) {
			t.Errorf("batch of a person via a person: %d %s, want a pending row with no value", c, body)
		}
		if rows := storedRows(t, store, "key"); len(rows) != 1 || rows[0]["token"] != nil {
			t.Errorf("batch of a person via a person stored %v, want one pending row with no digest", rows)
		}
	})
}

// pendingKey makes a pending key as an agent and says its id and ETag.
func pendingKey(t *testing.T, u string) (id, etag string) {
	t.Helper()
	c, body := send(t, "POST", u+"/keys", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
	if c != 201 {
		t.Fatalf("pending create: %d %s", c, body)
	}
	return decode(t, body)["id"].(string), `"1"`
}

// Activate is 403 for a chain not all persons, shows the value once to a person, and a second activate is refused and shows none.
func TestAPendingKeyIsActivatedOnceByAPerson(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		id, etag := pendingKey(t, u)
		for name, who := range map[string][]string{
			"agent": asHeader("agent", "bot", ""), "person via an agent": asHeader("person", "ann", "bot"),
			"person via a person": asHeader("person", "ann", "bob"),
			"service":             asHeader("service", "job", ""), "no principal": nil,
		} {
			c, body := send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(who, "If-Match", etag)...)
			if c != 403 && c != 401 || strings.Contains(body, `"token"`) {
				t.Errorf("%s: %d %s, want 403 and no value", name, c, body)
			}
		}
		if r := storedRows(t, store, "key")[0]; r["token"] != nil {
			t.Fatalf("a refused activate stored a digest: %v", r)
		}
		c, body := send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(person, "If-Match", etag)...)
		val, _ := decode(t, body)["token"].(string)
		if c != 200 || !keyShape.MatchString(val) {
			t.Fatalf("activate: %d %s", c, body)
		}
		stored := storedRows(t, store, "key")[0]
		if stored["token"] != model.DigestHex(val) || stored["hint"] != val[:6] {
			t.Errorf("stored %v / %v, want the digest and the 6-character hint of the value", stored["token"], stored["hint"])
		}
		c, body = send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(person, "If-Match", `"2"`)...)
		if c != 400 || strings.Contains(body, `"token"`) {
			t.Errorf("second activate: %d %s, want a refusal with no value", c, body)
		}
		if again := storedRows(t, store, "key")[0]; again["token"] != stored["token"] {
			t.Errorf("a second activate changed the digest")
		}
		_, got := send(t, "GET", u+"/keys/"+id, "", "", person...)
		if strings.Contains(got, val) || strings.Contains(got, `"token"`) {
			t.Errorf("a get after the activate holds the value or the digest: %s", got)
		}
	})
}

// A pending key expires 24 h after its create (core's clock): the activate at the window is refused and stores no digest.
func TestAPendingKeyExpiresAfterTwentyFourHours(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		for name, age := range map[string]time.Duration{"a second before the window closes": 24*time.Hour - 30*time.Second, "at the window": 24*time.Hour + time.Second} {
			id, etag := pendingKey(t, u)
			if err := store.Do(t.Context(), func(tx model.Tx) error {
				rec, _, err := tx.Get("key", id)
				if err != nil {
					return err
				}
				rec["created_at"] = model.TimeText(time.Now().Add(-age))
				return tx.Update("key", rec)
			}); err != nil {
				t.Fatal(err)
			}
			c, body := send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(person, "If-Match", etag)...)
			shown := strings.Contains(body, `"token"`)
			if want := age < 24*time.Hour; (c == 200 && shown) != want {
				t.Errorf("%s: %d %s, want the value shown: %v", name, c, body, want)
			}
		}
	})
}

// DigestHooked is a Key whose Hook records what it sees in the digest and hint fields, and then forges both.
type DigestHooked struct{ Schema }

var vaultSeen struct {
	sync.Mutex
	token, hint []any
	moves       []string
	patchSeen   []any // the token and the hint the Hook of a patch (an activate) was given
}

// vaultForce, when set, is run once by the Hook of the next patch of a DigestHooked, in the middle of that write's attempt.
var vaultForce func()

func (DigestHooked) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (DigestHooked) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpPatch {
			vaultSeen.Lock()
			vaultSeen.moves = append(vaultSeen.moves, req.Action)
			vaultSeen.patchSeen = append(vaultSeen.patchSeen, rec["token"], rec["hint"])
			force := vaultForce
			vaultForce = nil
			vaultSeen.Unlock()
			if force != nil {
				force()
			}
		}
		if req.Op == OpCreate {
			vaultSeen.Lock()
			vaultSeen.token, vaultSeen.hint = append(vaultSeen.token, rec["token"]), append(vaultSeen.hint, rec["hint"])
			vaultSeen.Unlock()
			rec["token"], rec["hint"] = "x", "forged"
		}
		return nil
	}
}

// No Hook ever reads a plaintext (it sees the field and the hint absent), and what it sets in them is overwritten by core.
//
//testhygiene:serial writes vaultForce, package state other tests share; writes vaultSeen, package state other tests share
func TestNoHookReadsAPlaintext(t *testing.T) {
	u, store := appOver(t, digestActor, DigestHooked{})
	vaultSeen.Lock()
	vaultSeen.token, vaultSeen.hint = nil, nil
	vaultSeen.Unlock()
	c, body := send(t, "POST", u+"/digest_hookeds", `{"name":"a"}`, "", person...)
	val, _ := decode(t, body)["token"].(string)
	if c != 201 || !keyShape.MatchString(val) {
		t.Fatalf("create: %d %s", c, body)
	}
	vaultSeen.Lock()
	defer vaultSeen.Unlock()
	if len(vaultSeen.token) != 1 || vaultSeen.token[0] != nil || vaultSeen.hint[0] != nil {
		t.Errorf("the Hook saw token %v and hint %v, want both absent", vaultSeen.token, vaultSeen.hint)
	}
	if r := storedRows(t, store, "digest_hooked")[0]; r["token"] != model.DigestHex(val) || r["hint"] != val[:6] {
		t.Errorf("stored %v / %v, want core's digest and hint of the generated value, not the Hook's", r["token"], r["hint"])
	}
}

// The Hook of an activate is told Request.Move activate and holds no plaintext (the resource declares no move of that name).
//
//testhygiene:serial writes vaultForce, package state other tests share; writes vaultSeen, package state other tests share
func TestTheHookSeesTheActivateMoveAndNoValue(t *testing.T) {
	u, store := appOver(t, digestActor, DigestHooked{})
	vaultSeen.Lock()
	vaultSeen.moves, vaultSeen.patchSeen = nil, nil
	vaultSeen.Unlock()
	c, body := send(t, "POST", u+"/digest_hookeds", `{"name":"a"}`, "", asHeader("agent", "bot", "")...)
	id, _ := decode(t, body)["id"].(string)
	if c != 201 || id == "" {
		t.Fatalf("pending create: %d %s", c, body)
	}
	c, body = send(t, "POST", u+"/digest_hookeds/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
	val, _ := decode(t, body)["token"].(string)
	if c != 200 || !keyShape.MatchString(val) {
		t.Fatalf("activate: %d %s", c, body)
	}
	vaultSeen.Lock()
	defer vaultSeen.Unlock()
	if len(vaultSeen.moves) != 1 || vaultSeen.moves[0] != "activate" {
		t.Errorf("the Hook of the activate saw the moves %q, want [activate]", vaultSeen.moves)
	}
	if !reflect.DeepEqual(vaultSeen.patchSeen, []any{nil, nil}) {
		t.Errorf("the Hook of the activate was given token and hint %v, want both absent", vaultSeen.patchSeen)
	}
	if r := storedRows(t, store, "digest_hooked")[0]; r["token"] != model.DigestHex(val) {
		t.Errorf("stored %v, want the digest of the value shown", r["token"])
	}
}

// NoActivateKey is a Key whose table lets everything through but the move activate; it declares no move of that name.
type NoActivateKey struct{ Schema }

func (NoActivateKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}

// AnnsKey is a Key whose table lets only the actor ann through.
type AnnsKey struct{ Schema }

func (AnnsKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}

func digestAppOf(t *testing.T, schemas []Interface, f func(t *testing.T, u string, store model.Store)) {
	t.Helper()
	u, store := appOver(t, digestActor, schemas...)
	f(t, u, store)
}

// The rule is asked the move activate whether or not the resource declares it: a table that lets a
// patch through and refuses the action activate refuses the activate, and no digest is stored.
func TestTheRuleIsAskedTheActivateMoveWhateverTheResourceDeclares(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{NoActivateKey{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/no_activate_keys", `{"name":"p"}`, "", asHeader("agent", "bot", "")...)
		id, _ := decode(t, body)["id"].(string)
		if c != 201 || id == "" {
			t.Fatalf("pending create: %d %s", c, body)
		}
		c, body = send(t, "POST", u+"/no_activate_keys/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
		if c != 403 || strings.Contains(body, `"token"`) {
			t.Errorf("activate under a table that refuses it: %d %s, want 403 and no value", c, body)
		}
		if r := storedRows(t, store, "no_activate_key")[0]; r["token"] != nil || r["hint"] != nil {
			t.Errorf("a refused activate stored %v", r)
		}
		if c, body = send(t, "PATCH", u+"/no_activate_keys/"+id, `{"name":"q"}`, "", append(person, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")...); c != 200 {
			t.Errorf("a plain patch is allowed by the same table: %d %s", c, body)
		}
	})
}

// A caller the table denies learns nothing of a key: 404 for an active key, a live pending one, an
// expired pending one and an absent id alike, before and after the checks of state.
func TestACallerTheTableDeniesLearnsNothingOfAKeyState(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{AnnsKey{}}, func(t *testing.T, u string, store model.Store) {
		ann, annAgent, eve := person, asHeader("agent", "ann", ""), asHeader("person", "eve", "")
		mk := func(who []string) string {
			c, body := send(t, "POST", u+"/anns_keys", `{"name":"k"}`, "", who...)
			if c != 201 {
				t.Fatalf("create: %d %s", c, body)
			}
			return decode(t, body)["id"].(string)
		}
		active, pending, expired := mk(ann), mk(annAgent), mk(annAgent)
		if err := store.Do(t.Context(), func(tx model.Tx) error {
			rec, _, err := tx.Get("anns_key", expired)
			if err != nil {
				return err
			}
			rec["created_at"] = model.TimeText(time.Now().Add(-25 * time.Hour))
			return tx.Update("anns_key", rec)
		}); err != nil {
			t.Fatal(err)
		}
		for name, id := range map[string]string{"active": active, "pending": pending, "expired": expired, "absent": "00000000-0000-4000-8000-000000000000"} {
			c, body := send(t, "POST", u+"/anns_keys/"+id+"/activate", "", "", append(eve, "If-Match", `"1"`)...)
			if c != 404 || strings.Contains(body, `"token"`) {
				t.Errorf("eve on the %s key: %d %s, want 404 as for an absent id", name, c, body)
			}
		}
		if r := storedRows(t, store, "anns_key"); len(r) != 3 {
			t.Fatalf("%d rows", len(r))
		}
		if c, body := send(t, "POST", u+"/anns_keys/"+active+"/activate", "", "", append(ann, "If-Match", `"1"`)...); c != 400 {
			t.Errorf("ann on her active key: %d %s, want the move refused", c, body)
		}
		if c, body := send(t, "POST", u+"/anns_keys/"+expired+"/activate", "", "", append(ann, "If-Match", `"1"`)...); c != 404 {
			t.Errorf("ann on her expired key: %d %s, want 404", c, body)
		}
	})
}

// The purge soft-deletes the pending keys whose 24 hours passed, and only them (not a young pending key, not an active one),
// and a purged key can no longer be activated.
func TestThePurgeRetiresExpiredPendingKeysOnly(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		mk := func(who []string) string {
			c, body := send(t, "POST", u+"/keys", `{"name":"k"}`, "", who...)
			if c != 201 {
				t.Fatalf("create: %d %s", c, body)
			}
			return decode(t, body)["id"].(string)
		}
		agent := asHeader("agent", "bot", "")
		young, oldPending, oldActive := mk(agent), mk(agent), mk(person)
		ageKey(t, store, oldPending)
		ageKey(t, store, oldActive)
		rs, err := resources([]Interface{Key{}})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := engine.PurgePending(t.Context(), store, rs, time.Now()); err != nil || n != 1 {
			t.Fatalf("purged %d, %v, want 1", n, err)
		}
		live := map[string]bool{}
		for _, r := range storedRows(t, store, "key") {
			live[r["id"].(string)] = r["deleted_at"] == nil
		}
		if !live[young] || live[oldPending] || !live[oldActive] {
			t.Errorf("live after the purge: young %v, expired pending %v, old active %v; want true, false, true", live[young], live[oldPending], live[oldActive])
		}
		if c, body := send(t, "POST", u+"/keys/"+oldPending+"/activate", "", "", append(person, "If-Match", `"1"`)...); c != 404 {
			t.Errorf("activate of a purged key: %d %s, want 404", c, body)
		}
	})
}

// ageKey moves the create of key id 25 hours back: its window to activate has passed.
func ageKey(t *testing.T, store model.Store, id string) {
	t.Helper()
	if err := store.Do(t.Context(), func(tx model.Tx) error {
		rec, _, err := tx.Get("key", id)
		if err != nil {
			return err
		}
		rec["created_at"] = model.TimeText(time.Now().Add(-25 * time.Hour))
		return tx.Update("key", rec)
	}); err != nil {
		t.Fatal(err)
	}
}

// KeyUse names a Key by an edge.
type KeyUse struct{ Schema }

func (KeyUse) Fields() []Field { return []Field{String("note").Optional()} }
func (KeyUse) Edges() []Edge   { return []Edge{To("key", Key{})} }

// The purge is a soft delete, so it keeps INV as OpDelete does (check B): an expired pending key a live record names stays live, and that
// record's PATCH, which keeps the edge unjudged, still names a live key. The control: an expired pending key no record names is purged.
func TestThePurgeKeepsAnExpiredPendingKeyALiveRecordNames(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, Key{}, KeyUse{})
	agent := asHeader("agent", "bot", "")
	mk := func(path, body string, who []string) string {
		c, b := send(t, "POST", u+path, body, "", who...)
		if c != 201 {
			t.Fatalf("POST %s: %d %s", path, c, b)
		}
		return decode(t, b)["id"].(string)
	}
	named, unnamed := mk("/keys", `{"name":"n"}`, agent), mk("/keys", `{"name":"u"}`, agent)
	use := mk("/key_uses", `{"key_id":"`+named+`"}`, person)
	ageKey(t, store, named)
	ageKey(t, store, unnamed)
	rs, err := resources([]Interface{Key{}, KeyUse{}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := engine.PurgePending(t.Context(), store, rs, time.Now()); err != nil || n != 1 {
		t.Fatalf("purged %d, %v, want 1: the unnamed key only", n, err)
	}
	live := map[string]bool{}
	for _, r := range storedRows(t, store, "key") {
		live[r["id"].(string)] = r["deleted_at"] == nil
	}
	if !live[named] || live[unnamed] {
		t.Errorf("live after the purge: named %v, unnamed %v; want true, false", live[named], live[unnamed])
	}
	if c, b := send(t, "PATCH", u+"/key_uses/"+use, `{"note":"x"}`, "", append(person, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")...); c != 200 {
		t.Errorf("PATCH of the record that names the kept key: %d %s, want 200", c, b)
	}
}

// A 23505 on the digest index is retried with a NEW draw, never answered 409. The collision is made, not drawn: a trigger gives the
// first insert of the create the digest of a held row, so that attempt meets the digest's unique index whatever value it drew, and keeps the
// first 60 bits of the digest that attempt drew in a sequence (a setval is never rolled back). The Hook runs once per attempt: two runs of it
// show the retry happened (a vacuous pass is a one-attempt create); the digest of the value shown is not the first attempt's.
//
//testhygiene:serial writes vaultSeen, package state other tests share
func TestADigestCollisionIsRetriedWithANewDraw(t *testing.T) {
	pgtest.Own(t) // the test adds a trigger and two sequences
	schemas := []Interface{DigestHooked{}}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, seededDDL(t, schemas)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	held := model.DigestHex("held")
	if _, err := pool.Exec(t.Context(), `CREATE SEQUENCE first_draw MINVALUE 0; CREATE SEQUENCE attempt;
		CREATE FUNCTION collide() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF NEW.name = 'a' AND nextval('attempt') = 1 THEN
				PERFORM setval('first_draw', ('x' || substr(NEW.token, 1, 15))::bit(60)::bigint);
				NEW.token := '`+held+`';
			END IF;
			RETURN NEW; END $$;
		CREATE TRIGGER collide BEFORE INSERT ON digest_hookeds FOR EACH ROW EXECUTE FUNCTION collide()`); err != nil {
		t.Fatal(err)
	}
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(digestActor(a))
	t.Cleanup(ts.Close)
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		return tx.Insert("digest_hooked", model.NewRecord(model.Record{"name": "held", "token": held}, model.Stamp{At: time.Now(), By: "seed"}))
	}); err != nil {
		t.Fatal(err)
	}
	vaultSeen.Lock()
	vaultSeen.token, vaultSeen.hint = nil, nil
	vaultSeen.Unlock()
	c, body := send(t, "POST", ts.URL+"/digest_hookeds", `{"name":"a"}`, "", person...)
	val, _ := decode(t, body)["token"].(string)
	if c != 201 || !keyShape.MatchString(val) {
		t.Fatalf("create: %d %s, want 201 and a value", c, body)
	}
	vaultSeen.Lock()
	n := len(vaultSeen.token)
	vaultSeen.Unlock()
	if n != 2 { // W5-I (18.6 L3): a resource with no previous digest is not probed; the unique index of the digest is the guard, a 23505 retried once
		t.Fatalf("%d attempts, want 2: the first attempt should have met the held digest's unique index", n)
	}
	var first, shown int64
	var set bool
	if err := pool.QueryRow(t.Context(), `SELECT last_value, is_called, ('x' || substr($1, 1, 15))::bit(60)::bigint FROM first_draw`, model.DigestHex(val)).Scan(&first, &set, &shown); err != nil || !set {
		t.Fatalf("the first attempt's draw was not kept (%v): the trigger did not make the collision", err)
	}
	if first == shown {
		t.Errorf("the retry drew the same value again")
	}
	rows := storedRows(t, a.store, "digest_hooked")
	if len(rows) != 2 {
		t.Fatalf("%d rows, want the held one and the new one", len(rows))
	}
	for _, r := range rows {
		if r["name"] == "a" && r["token"] != model.DigestHex(val) {
			t.Errorf("stored %v, want the digest of the value shown (the retry's draw)", r["token"])
		}
	}
}

// A forced 40001 resets the holder. The Hook of the first activate (A) runs a whole second activate (B) before A draws its value,
// so A's write fails to serialize and runs again; B's value is the one shown and committed, and A's answer holds no value: the value A drew
// in its first attempt is forgotten with the attempt.
//
//testhygiene:serial writes vaultForce, package state other tests share; writes vaultSeen, package state other tests share
func TestAForcedRetryOfAnActivateForgetsTheValueOfItsFirstAttempt(t *testing.T) {
	u, store := appOver(t, digestActor, DigestHooked{})
	c, body := send(t, "POST", u+"/digest_hookeds", `{"name":"a"}`, "", asHeader("agent", "bot", "")...)
	id, _ := decode(t, body)["id"].(string)
	if c != 201 || id == "" {
		t.Fatalf("pending create: %d %s", c, body)
	}
	var bCode int
	var bBody string
	vaultSeen.Lock()
	vaultSeen.moves = nil
	vaultForce = func() {
		bCode, bBody = send(t, "POST", u+"/digest_hookeds/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
	}
	vaultSeen.Unlock()
	aCode, aBody := send(t, "POST", u+"/digest_hookeds/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
	vb, _ := decode(t, bBody)["token"].(string)
	if bCode != 200 || !keyShape.MatchString(vb) {
		t.Fatalf("the forced inner activate: %d %s, want the value", bCode, bBody)
	}
	if aCode == 200 || strings.Contains(aBody, `"token"`) {
		t.Errorf("the activate that lost: %d %s, want a refusal with no value", aCode, aBody)
	}
	vaultSeen.Lock()
	if n := len(vaultSeen.moves); n != 3 { // A's first attempt, B, A's second attempt: the retry happened
		t.Errorf("the Hook ran %d times, want 3 (A, B, A again)", n)
	}
	vaultSeen.Unlock()
	if r := storedRows(t, store, "digest_hooked")[0]; r["token"] != model.DigestHex(vb) || r["hint"] != vb[:6] {
		t.Errorf("stored %v / %v, want the digest and hint of B's value, the one shown", r["token"], r["hint"])
	}
}

// Two concurrent activates of one pending record: exactly one answers a value, and the stored digest is the digest of that value.
func TestTwoConcurrentActivatesShowOneValue(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		id, etag := pendingKey(t, u)
		const n = 6
		type answer struct {
			code int
			body string
		}
		out := make(chan answer, n)
		for range n {
			go func() {
				c, b := send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(person, "If-Match", etag)...)
				out <- answer{c, b}
			}()
		}
		var values []string
		for range n {
			a := <-out
			if v, _ := decode(t, a.body)["token"].(string); v != "" {
				values = append(values, v)
			}
		}
		if len(values) != 1 {
			t.Fatalf("%d activates showed a value, want exactly one: %v", len(values), values)
		}
		if got := storedRows(t, store, "key")[0]["token"]; got != model.DigestHex(values[0]) {
			t.Errorf("stored digest %v is not the digest of the one value shown", got)
		}
	})
}

// DigestNester creates a Key in its Hook, through the Writer; Key's own create (KeyNester) does the same to another Key.
type DigestNester struct{ Schema }

func (DigestNester) Fields() []Field { return []Field{String("name")} }
func (DigestNester) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		_, err := WriterFrom(ctx).Create("key", map[string]any{"name": "inner"})
		return err
	}
}

// A create nested in another write (a hook's Writer) has no holder: a person with no Via is refused 400 generated, the outer answer
// holds no value of the inner, and no key is made.
func TestANestedDigestCreateIsRefused(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, Key{}, DigestNester{})
	c, body := send(t, "POST", u+"/digest_nesters", `{"name":"outer"}`, "", person...)
	if c < 400 || strings.Contains(body, `"token"`) {
		t.Errorf("outer create: %d %s, want a refusal that holds no value", c, body)
	}
	if n := len(storedRows(t, store, "key")); n != 0 {
		t.Errorf("%d keys made by a nested create, want none", n)
	}
}

// ActivateNester is a Key whose Hook, in the activate of one record, patches another record of its own resource and a NoteTarget (another
// Digest resource) through the Writer, and notes the move every patch of it is told. NoteTarget's table refuses the action activate and lets
// a patch through.
type ActivateNester struct{ Schema }

type NoteTarget struct{ Schema }

var nest struct {
	sync.Mutex
	sibling, note string
	moves         map[string][]string // resource: the Request.Move of each patch its Hook saw
}

func (ActivateNester) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ActivateNester) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Op != OpPatch {
			return nil
		}
		nest.Lock()
		nest.moves["activate_nester"] = append(nest.moves["activate_nester"], req.Action)
		sibling, note := nest.sibling, nest.note
		nest.Unlock()
		if req.Action != "activate" {
			return nil
		}
		w := WriterFrom(ctx)
		if err := w.Patch("activate_nester", sibling, map[string]any{"name": "touched"}); err != nil {
			return err
		}
		return w.Patch("note_target", note, map[string]any{"name": "touched"})
	}
}

func (NoteTarget) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (NoteTarget) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		if req.Op == OpPatch {
			nest.Lock()
			nest.moves["note_target"] = append(nest.moves["note_target"], req.Action)
			nest.Unlock()
		}
		return nil
	}
}

// The mark of an activate belongs to that write of that record alone: a write the Hook of the
// activate asks for (another record of the same resource, or another resource) is judged by its own action, never as activate. The table of
// NoteTarget refuses the action activate, so the activate itself fails if the nested patch of the note were judged as one.
//
//testhygiene:serial writes nest, package state other tests share
func TestAWriteNestedInAnActivateIsJudgedByItsOwnAction(t *testing.T) {
	u, store := appOver(t, digestActor, ActivateNester{}, NoteTarget{})
	nest.Lock()
	nest.moves = map[string][]string{} // a person's create asks the Hook of NoteTarget the activate too: the setup is told to it
	nest.Unlock()
	agent := asHeader("agent", "bot", "")
	_, body := send(t, "POST", u+"/activate_nesters", `{"name":"mine"}`, "", agent...)
	id, _ := decode(t, body)["id"].(string)
	_, body = send(t, "POST", u+"/activate_nesters", `{"name":"other"}`, "", agent...)
	sibling, _ := decode(t, body)["id"].(string)
	_, body = send(t, "POST", u+"/note_targets", `{"name":"n"}`, "", person...)
	note, _ := decode(t, body)["id"].(string)
	if id == "" || sibling == "" || note == "" {
		t.Fatalf("setup: ids %q %q %q", id, sibling, note)
	}
	nest.Lock()
	nest.sibling, nest.note, nest.moves = sibling, note, map[string][]string{}
	nest.Unlock()
	c, body := send(t, "POST", u+"/activate_nesters/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
	if val, _ := decode(t, body)["token"].(string); c != 200 || !keyShape.MatchString(val) {
		t.Fatalf("activate: %d %s, want 200 and the value (the nested patch of the note is a patch, which its table allows)", c, body)
	}
	nest.Lock()
	defer nest.Unlock()
	if got := nest.moves["note_target"]; len(got) != 1 || got[0] != "" {
		t.Errorf("the Hook of the nested note saw the moves %q, want [\"\"]", got)
	}
	if got := nest.moves["activate_nester"]; len(got) != 2 || got[0] != "activate" || got[1] != "" {
		t.Errorf("the Hooks of the activate and the nested sibling saw the moves %q, want [activate \"\"]", got)
	}
	if r := storedRows(t, store, "note_target")[0]; r["name"] != "touched" {
		t.Errorf("the nested patch of the note did not run: %v", r)
	}
}

// A Go test only, not modelled: a handler's Match is given no digest, and the value is in no event: the Event of the row holds ids and
// metadata only, and the Match's New holds neither the value nor the digest.
func TestNoMatchOrEventHoldsADigest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var seen matchSeen
		verify := func(context.Context, string) (Principal, error) {
			return Principal{Actor: "ann", Kind: KindPerson, Audience: []string{"http://127.0.0.1"}}, nil
		}
		_, ts := mk(t, []Interface{Key{}},
			WithAuth("http://127.0.0.1", verify, "https://idp.example.com"),
			withHandler(Handler{Name: "k", Func: (&sink{}).handle, Resources: []string{"key"}, Match: func(_ context.Context, r Request) []string { seen.add(r); return []string{"x"} }}),
			quick)
		c, _, body := hdo(t, "POST", ts.URL+"/keys", `{"name":"a"}`, "Authorization", "Bearer t")
		val, _ := decode(t, body)["token"].(string)
		if c != 201 || !keyShape.MatchString(val) {
			t.Fatalf("create: %d %s", c, body)
		}
		for _, r := range seen.all() {
			if _, has := r.New["token"]; has || strings.Contains(strings.Join(mapStrings(r.New), " "), val) {
				t.Errorf("the Match was given the digest or the value: %v", r.New)
			}
		}
		if got := seen.all(); len(got) != 2 || got[0].Action != "" || got[1].Action != "activate" { // a person's create is the create and the activate: two events
			t.Errorf("the Match ran %d times, want the create and the activate", len(got))
		}
	})
}

func mapStrings(m map[string]any) (out []string) {
	for _, v := range m {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// The tables of these schemas let every request through, so the tests run the assembly as an app does (the judge is core's own).
func init() {
	rowsOf[reflect.TypeOf(NoteTarget{})] = `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
	for _, s := range []Interface{Key{}, KeyUse{}, DigestHooked{}, DigestNester{}, ActivateNester{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
	rowsOf[reflect.TypeOf(NoActivateKey{})] = `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
	rowsOf[reflect.TypeOf(AnnsKey{})] = `[{"key":"ann","when":{"field":"$actor.id","eq":"ann"},"then":{"effect":"allow"}}]`
}
