// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/cryptotest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- digest ----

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
				t.Errorf("%s: Pragma %q, want no-cache", c.name, p)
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
// in /batch gets a pending row, never a value.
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

// The document of a pending key, alone and in its list, says of activate that it takes no field by an empty list, never by null, which a client that
// reads a list there refuses with the whole page; and the control is run with no body.
func TestTheControlOfAPendingKeyHasAListOfItsFields(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, _ model.Store) {
		id, etag := pendingKey(t, u)
		for _, path := range []string{"/keys", "/keys/" + id} {
			c, body := send(t, "GET", u+path, "", "", append(person, "Accept", "application/vnd.z0+json")...)
			if doc := strings.ReplaceAll(body, " ", ""); c != 200 || !strings.Contains(doc, `"activate":{"fields":[],`) || strings.Contains(doc, `"fields":null`) || strings.Contains(doc, `"_fields":null`) {
				t.Errorf("GET %s: %d %s, want activate with an empty list of fields", path, c, body)
			}
		}
		if c, body := send(t, "POST", u+"/keys/"+id+"/activate", "", "", append(person, "If-Match", etag)...); c != 200 {
			t.Errorf("activate with no body: %d %s", c, body)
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
	after(t, pool.Close)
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
	after(t, a.Close)
	ts := httptest.NewServer(digestActor(a))
	after(t, ts.Close)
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
	if n != 2 { // a resource with no previous digest is not probed; the unique index of the digest is the guard, a 23505 retried once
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

// ---- digest_activate ----

// ActivateWriter is a Digest resource whose Hook, in the activate of one of its records, creates a Key through the Writer.
type ActivateWriter struct{ Schema }

func (ActivateWriter) Fields() []Field {
	return []Field{String("name"), String("secret").Digest("w_"), String("hint").HintOf("secret", 6)}
}
func (ActivateWriter) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "activate" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("key", map[string]any{"name": "inner"})
		return err
	}
}

// anyValue matches the value of any Digest field of these tests (prefix p_ or w_, 43 characters).
var anyValue = regexp.MustCompile(`[pw]_[A-Za-z0-9_-]{43}`)

// The Writer create of a Hook inside an activate has no holder (OpActivate strips it from the context it passes on): a person is
// refused, the answer holds the value of no key, and the inner key is not made. Without the strip the inner create would succeed and put its
// value into the answer of the activate.
func TestAWriterCreateInsideAnActivateNeverFillsItsAnswer(t *testing.T) {
	t.Parallel()
	u, store := appOver(t, digestActor, Key{}, ActivateWriter{})
	_, body := send(t, "POST", u+"/activate_writers", `{"name":"mine"}`, "", asHeader("agent", "bot", "")...)
	id, _ := decode(t, body)["id"].(string)
	if id == "" {
		t.Fatalf("setup: %s", body)
	}
	c, got := send(t, "POST", u+"/activate_writers/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
	if c != 422 || anyValue.MatchString(got) || strings.Contains(got, `"token"`) {
		t.Errorf("activate with a Writer create in its Hook: %d %s, want 422 and no value", c, got)
	}
	if n := len(storedRows(t, store, "key")); n != 0 {
		t.Errorf("%d keys made by the Writer inside the activate, want none", n)
	}
	if r := storedRows(t, store, "activate_writer")[0]; r["secret"] != nil || r["hint"] != nil || fmt.Sprint(r["version"]) != "1" {
		t.Errorf("the refused activate changed the record: %v", r)
	}
}

// LooseStatusKey has the activate move of a Digest resource on a status that is not Strict.
type LooseStatusKey struct{ Schema }

func (LooseStatusKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (LooseStatusKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending")}
}

// A service whose Digest resource declares the activate move on a status that is not Strict does not start: the exit is 1 and the
// message names the field and says Strict (a PATCH of such a status would make a key active with no value).
func TestAStatusThatIsNotStrictDoesNotAssemble(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{LooseStatusKey{}}); err == nil || !strings.Contains(err.Error(), "Strict") || !strings.Contains(err.Error(), `"status"`) {
		t.Errorf("assembling a non-Strict status: %v, want a refusal that names the field and says Strict", err)
	}
	code, _, errs := do(t, pgEnv(t, []Interface{LooseStatusKey{}}), []Interface{LooseStatusKey{}})
	if code != 1 || !strings.Contains(errs, "Strict") {
		t.Errorf("starting it: exit %d %q, want exit 1 and the reason", code, errs)
	}
}

// The table of this schema lets every request through.
func init() {
	rowsOf[reflect.TypeOf(ActivateWriter{})] = `[` + allowRow + `]`
}

// ---- digest_c2 ----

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

// The writes a Hook asked for while it was asked the activate of a person's create, when it refused, are dropped and no more count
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

// The moves check runs on the record a Hook leaves on the activate call of a person's create, for the Strict fields other than the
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

// ---- digest_fix ----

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

// The engine owns the digest and the hint on EVERY write: what a Hook leaves in them on a patch or a replace is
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

// On a resource with a Digest field, a body of any write (create, PUT, PATCH, activate)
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

// A create nested inside the create of a Digest resource, of the same resource or of another, has no holder: it is refused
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

// The write and its control agree: the document of a pending key offers the activate control to a person the table allows, and only then: the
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

// The declared activate move is made with the value in one write (status and digest together), and no other write makes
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
			if c != 403 { // the activate is core's Only entry: a write its route did not make is refused as Only refuses (Lean activate_is_only)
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

// A person's create of a resource that declares the move activate does both in one write: it is stored active, with its digest;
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

// A person's create is judged as the activate too: a table that allows the create and denies the activate gives the person a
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

// The body of the activate is validated as a patch is: a member that is no input of the declared move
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

// The tables of these schemas let every request through.
func init() {
	for _, s := range []Interface{ForgingKey{}, StatusKey{}, SelfNester{}, InputKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
	rowsOf[reflect.TypeOf(GatedKey{})] = `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
}

// ---- digest_hook_create ----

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

// A person's create asks the Hook twice (the create, then the activate). A Hook that writes a NEW record on each call has both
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

// Only the answer of the Hook is "no" to the activate of a create: an error it returns leaves the key pending (201, no value); a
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

// An Immutable field the Hook changes on the activate call of a person's create is a 400 `immutable`, as on the route's activate.
//
//testhygiene:serial writes hookMode, package state other tests share
func TestAHookCannotChangeAnImmutableFieldOnTheActivateOfACreate(t *testing.T) {
	refusedByTheActivate(t, ActImmKey{}, "label", "/act_imm_keys", `{"name":"a","label":"orig"}`, 400, "immutable", "act_imm_key")
}

// A Hook that returns nil on the activate but leaves the record other than the move makes (the status back at pending or at another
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

// The tables of these schemas let every request through.
func init() {
	for _, s := range []Interface{ActHookKey{}, CountRow{}, ActImmKey{}, ActMoveKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
}

// ---- digest_path ----

// The Digest value goes to a chain of persons on every path a request can take: here the paths of real authentication (the principal of a
// verifier's token, not a test header), MCP, and a Hook's Writer.

// authSend sends one request through the authenticated app, with the bearer token tok ("" for none).
func authSend(f *authFixture, method, path, body, tok string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// With real authentication, a person's token gets the value on the REST create; an agent's, a service's, a
// verifier that says nothing, and every word that is no kind get a pending key; no token is 401 and makes no key; and only a person's token
// activates a pending key (the agent's own is 403).
func TestTheValueGoesToAPersonsTokenOnRESTAndToNoOther(t *testing.T) {
	t.Parallel()
	f := newAuth(t, kindVerifier, []Interface{Key{}})
	for tok := range map[string]bool{"person": true, "agent": true, "service": true, "unknown": true, "Person": true, "admin": true, "padded": true, "system": true} {
		c, body := authSend(f, "POST", "/keys", `{"name":"`+tok+`"}`, tok)
		if c != 201 {
			t.Fatalf("%s: %d %s", tok, c, body)
		}
		val, _ := decode(t, body)["token"].(string)
		if tok != "person" && strings.Contains(body, `"token"`) {
			t.Errorf("%s: the answer holds a value: %s", tok, body)
		} else if tok == "person" && !keyShape.MatchString(val) {
			t.Errorf("person: the answer holds no value: %s", body)
		}
	}
	if c, body := authSend(f, "POST", "/keys", `{"name":"nobody"}`, ""); c != 401 || strings.Contains(body, `"token"`) {
		t.Errorf("no token: %d %s, want 401 and no value", c, body)
	}
	_, list := authSend(f, "GET", "/keys", "", "person")
	if n := strings.Count(list, `"name"`); n != 8 {
		t.Errorf("%d keys listed, want the 8 made by a token and none by no token: %s", n, list)
	}
	if strings.Contains(list, `"token"`) {
		t.Errorf("a list holds a digest or a value: %s", list)
	}

	_, body := authSend(f, "POST", "/keys", `{"name":"a"}`, "agent")
	id := decode(t, body)["id"].(string)
	if c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "agent", "If-Match", `"1"`); c != 403 || strings.Contains(got, `"token"`) {
		t.Errorf("an agent's token activates: %d %s, want 403 and no value", c, got)
	}
	c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "person", "If-Match", `"1"`)
	if val, _ := decode(t, got)["token"].(string); c != 200 || !keyShape.MatchString(val) {
		t.Errorf("a person's token activates: %d %s, want the value", c, got)
	}
}

var (
	valueText = regexp.MustCompile(`p_[A-Za-z0-9_-]{43}`)
	idText    = regexp.MustCompile(`"id":"([0-9a-f-]{36})"`)
)

// MCP over HTTP acts at most as an agent (TestMCPKindAtMostAgent), so no token gets the value in the answer of its create
// tool, a person's included: the key is pending, a read through MCP shows no value, and the person's own REST token then activates it.
// A person who wants the value signs in over REST or the app: the token of MCP never gets it.
func TestNoTokenGetsTheValueThroughMCPAndAPersonActivatesAfterwards(t *testing.T) {
	t.Parallel()
	for _, tok := range []string{"person", "agent", "service", "unknown"} {
		f := newAuth(t, kindVerifier, []Interface{Key{}})
		ts := httptest.NewServer(f.app)
		after(t, ts.Close)
		cs, err := mcpWithToken(ts, tok)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		href := hrefOf(t, cs, "/keys")
		text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"name": "m"}})
		if isErr {
			t.Fatalf("%s: %s", tok, text)
		}
		if valueText.MatchString(text) || strings.Contains(text, `"token"`) {
			t.Errorf("%s: the create tool's result holds a value: %s", tok, text)
		}
		if list, _ := tool(t, cs, "run", map[string]any{"href": href}); valueText.MatchString(list) || strings.Contains(list, `"token"`) {
			t.Errorf("%s: a read through MCP holds a value or a digest: %s", tok, list)
		}
		if tok != "person" {
			continue
		}
		id := idText.FindStringSubmatch(text)[1]
		c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "person", "If-Match", `"1"`)
		if val, _ := decode(t, got)["token"].(string); c != 200 || !keyShape.MatchString(val) {
			t.Errorf("the person's REST token activates the key MCP made: %d %s, want the value", c, got)
		}
	}
}

// A create made through a Hook's Writer by an agent has no holder and gets a pending key, and so does the one nested in
// it; neither shows a value. (A person's nested create is refused: TestACreateNestedInADigestCreateNeverFillsTheOuterAnswer.)
func TestAHookWriterCreateByAnAgentIsPending(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{SelfNester{}, Key{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/self_nesters", `{"name":"outer-key"}`, "", asHeader("agent", "bot", "")...)
		if c != 201 || strings.Contains(body, `"token"`) {
			t.Fatalf("an agent's create with a Hook that writes a Key: %d %s, want 201 and no value", c, body)
		}
		for _, res := range []string{"self_nester", "key"} {
			rows := storedRows(t, store, res)
			if len(rows) != 1 || rows[0]["token"] != nil || rows[0]["hint"] != nil {
				t.Errorf("%s rows %v, want one pending row", res, rows)
			}
		}
	})
}

// A replay of a create, and of an activate, under one Idempotency-Key answers the kept record, says it is a replay and
// shows no value; the first answer of each is no-store and shows the value once.
func TestAReplayOfACreateAndOfAnActivateIsMarkedAndHidesTheValue(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		asPerson := func(extra ...string) []string { return append(append([]string{}, person...), extra...) }
		c, h, first := hdo(t, "POST", u+"/keys", `{"name":"a"}`, asPerson("Idempotency-Key", "c1")...)
		val, _ := decode(t, first)["token"].(string)
		if c != 201 || !keyShape.MatchString(val) || h.Get("Cache-Control") != "no-store" || h.Get("Idempotent-Replayed") != "" {
			t.Fatalf("create: %d %v %s", c, h, first)
		}
		c, h, again := hdo(t, "POST", u+"/keys", `{"name":"a"}`, asPerson("Idempotency-Key", "c1")...)
		if c != 201 || h.Get("Idempotent-Replayed") != "true" || strings.Contains(again, val) || strings.Contains(again, `"token"`) {
			t.Errorf("create replay: %d %v %s, want 201, Idempotent-Replayed true and no value", c, h, again)
		}

		id, _ := pendingKey(t, u)
		act := asPerson("Idempotency-Key", "a1", "If-Match", `"1"`)
		c, h, first = hdo(t, "POST", u+"/keys/"+id+"/activate", "", act...)
		val, _ = decode(t, first)["token"].(string)
		if c != 200 || !keyShape.MatchString(val) || h.Get("Cache-Control") != "no-store" || h.Get("Idempotent-Replayed") != "" {
			t.Fatalf("activate: %d %v %s, want 200, the value and no-store", c, h, first)
		}
		c, h, again = hdo(t, "POST", u+"/keys/"+id+"/activate", "", act...)
		if c != 200 || h.Get("Idempotent-Replayed") != "true" || strings.Contains(again, val) || strings.Contains(again, `"token"`) {
			t.Errorf("activate replay: %d %v %s, want 200, Idempotent-Replayed true and no value", c, h, again)
		}
		for _, r := range storedRows(t, store, "key") {
			if r["id"] == id && r["token"] != model.DigestHex(val) {
				t.Errorf("the replay changed the digest of the activated key: %v", r["token"])
			}
		}
		_ = store.View(t.Context(), func(tx model.Tx) error {
			for _, k := range []string{"c1", "a1"} {
				row, ok, err := tx.LoadKey("ann"+model.ViaSep, k, time.Time{}) // a key is kept under its actor and its Via
				if !ok || err != nil || strings.Contains(string(row.Value), val) || strings.Contains(string(row.Value), model.DigestHex(val)) {
					t.Errorf("the kept answer %s (found %v, %v) holds the value or the digest: %s", k, ok, err, row.Value)
				}
			}
			return nil
		})
	})
}

// ---- digest_regenerate ----

// Law: SecretDigest.regenerate_overlap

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

// Only a person with no Via regenerates an active record (403 for any other chain, a pending record is refused, a deleted one is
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

	if got := DigestOf("r_known"); got != "3685c431efac51ffdec7d643714d6f59269698762a1855fa8139728b5b848023" { // printf r_known | shasum -a 256
		t.Errorf("DigestOf is %s, want the lowercase hex SHA-256 of the whole text", got)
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

// The window ends at the instant of the request plus the setting; a window of no time ends at that instant.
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

// A create, PUT or PATCH that names the previous digest or the window end is 400 generated and changes nothing; a PUT or PATCH that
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

// A draw is redone, with no 409, when a live row holds its digest as the current OR the previous one. The random source is fixed: a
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

// Concurrent regenerates of one record with the same If-Match: one wins, the others are refused with no value, and the stored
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
