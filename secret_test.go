// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Locker holds a Secret; Visit names a Locker, so an expand embeds one.
type Locker struct{ Schema }

func (Locker) Fields() []Field {
	return []Field{String("name"), String("pin").Secret(), String("totp").Secret().Optional()}
}

type Visit struct{ Schema }

func (Visit) Fields() []Field { return []Field{String("note").Optional()} }
func (Visit) Edges() []Edge   { return []Edge{To("locker", Locker{})} }

const (
	pin  = "s3cr3t-PIN-42"
	totp = "T0TP-key-77"
)

// secretApp serves the schemas over a memory store ("memory") or over a PostgreSQL database of its own ("postgres": the test is
// skipped when none answers), and returns the store, which the test can read raw.
func secretApp(t *testing.T, backend string, schemas ...Interface) (url string, store model.Store) {
	t.Helper()
	return appOver(t, backend, nil, schemas...)
}

// appOver is secretApp with a handler around the API, which a test uses to say who acts.
func appOver(t *testing.T, backend string, wrap func(http.Handler) http.Handler, schemas ...Interface) (url string, store model.Store) {
	t.Helper()
	if seed := allowAllSeed(schemas); seed != nil { // ported rules (S24 to S26): the app New makes, its tables in force
		return seededOver(t, backend, wrap, schemas, seed)
	}
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	if backend == "postgres" {
		pool, err := pgxpool.New(t.Context(), scratch(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		ddl, err := migrate.DDL(rs)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), ddl); err != nil {
			t.Fatal(err)
		}
		if store, err = postgres.New(t.Context(), pool, rs); err != nil {
			t.Fatal(err)
		}
	} else {
		store = memstore.New(rs...)
	}
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL, store
}

// seededOver is appOver for schemas whose tables are seeded: New serves them, so the judge answers with the rows of seed.
func seededOver(t *testing.T, backend string, wrap func(http.Handler) http.Handler, schemas []Interface, seed []Option) (string, model.Store) {
	t.Helper()
	opts := append(seed, InMemory())
	if backend == "postgres" {
		pool, err := pgxpool.New(t.Context(), scratch(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if _, err := pool.Exec(t.Context(), seededDDL(t, schemas)); err != nil {
			t.Fatal(err)
		}
		opts = append(seed, WithPool(pool))
	}
	a, err := New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	var h http.Handler = a
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL, a.store
}

// onEachStore runs f on the memory store and on PostgreSQL: what the stores keep, give back to a rule and cut by size is the
// store's, so a test that only the memory store ran would say nothing of the other.
func onEachStore(t *testing.T, f func(t *testing.T, app func(...Interface) (string, model.Store))) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			f(t, func(schemas ...Interface) (string, model.Store) { return secretApp(t, backend, schemas...) })
		})
	}
}

// storedRows are the raw rows of a resource, newest first.
func storedRows(t *testing.T, store model.Store, resource string) (recs []model.Record) {
	t.Helper()
	err := store.View(t.Context(), func(tx model.Tx) (err error) {
		recs, err = tx.List(resource, model.Query{SortField: "created_at", SortType: model.Time, Desc: true, Limit: 100})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// Every output path of the API, MCP included, is read after a write of the Secret; none may hold it, and the stored row must.
func TestSecretNeverLeaves(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, store := app(Locker{}, Visit{}, Spare{})
		hyper := "application/vnd.z0+json"
		patchType := []string{"Content-Type", "application/merge-patch+json"}
		clean := func(what string, code int, body string, want int) {
			t.Helper()
			if code != want {
				t.Fatalf("%s: %d, want %d: %s", what, code, want, body)
			}
			if strings.Contains(body, pin) || strings.Contains(body, totp) {
				t.Errorf("%s holds the secret: %s", what, body)
			}
		}
		stored := func() model.Record { return storedRows(t, store, "locker")[0] }

		code, body := send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`","totp":"`+totp+`"}`, "", "Idempotency-Key", "k1")
		clean("POST", code, body, 201)
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		code, body = send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`","totp":"`+totp+`"}`, "", "Idempotency-Key", "k1")
		clean("POST replayed", code, body, 201)
		_ = store.View(t.Context(), func(tx model.Tx) error {
			k, ok, err := tx.LoadKey("", "k1", time.Time{})
			if !ok || strings.Contains(string(k.Value), pin) || strings.Contains(string(k.Value), totp) {
				t.Errorf("the kept answer (found %v) holds the secret: %s", ok, k.Value)
			}
			return err
		})
		if stored()["pin"] != pin || stored()["totp"] != totp {
			t.Fatalf("the store lost the secret: %v", stored())
		}
		code, body = send(t, "GET", u+"/lockers/"+made.ID, "", "")
		clean("GET", code, body, 200)
		code, body = send(t, "GET", u+"/lockers/"+made.ID, "", "", "Accept", hyper)
		clean("GET hyper", code, body, 200)
		if !strings.Contains(body, `"writeOnly":true`) {
			t.Errorf("_fields does not mark the secret writeOnly: %s", body)
		}
		code, body = send(t, "GET", u+"/lockers", "", "")
		clean("list", code, body, 200)
		code, body = send(t, "GET", u+"/lockers", "", "", "Accept", hyper)
		clean("list hyper", code, body, 200)

		code, body = send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`)
		clean("PUT without the secret", code, body, 200)
		code, body = send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b","pin":"`+pin+`","totp":"`+totp+`"}`, "", "If-Match", `"2"`)
		clean("PUT with the secret", code, body, 200)
		code, body = send(t, "PATCH", u+"/lockers/"+made.ID, `{"name":"c"}`, "", append(patchType, "If-Match", `"3"`)...)
		clean("PATCH", code, body, 200)
		code, body = send(t, "PATCH", u+"/lockers/"+made.ID, `{"pin":"`+pin+`","totp":"`+totp+`"}`, "", append(patchType, "If-Match", `"4"`)...)
		clean("PATCH of the secret", code, body, 200)
		if stored()["pin"] != pin || stored()["totp"] != totp {
			t.Errorf("a write lost the secret: %v", stored())
		}

		code, body = send(t, "POST", u+"/visits", `{"locker_id":"`+made.ID+`"}`, "")
		clean("POST visit", code, body, 201)
		var visit struct{ ID string }
		_ = json.Unmarshal([]byte(body), &visit)
		code, body = send(t, "GET", u+"/visits?expand=locker", "", "", "Accept", hyper)
		clean("list visits expand", code, body, 200)
		if !strings.Contains(body, `"_embedded"`) {
			t.Errorf("the expand embedded nothing: %s", body)
		}
		code, body = send(t, "GET", u+"/visits/"+visit.ID+"?expand=locker", "", "", "Accept", hyper)
		clean("get visit expand", code, body, 200)
		if !strings.Contains(body, `"_embedded"`) {
			t.Errorf("the expand embedded nothing: %s", body)
		}

		_, body = send(t, "POST", u+"/lockers", `{"name":"g","pin":"`+pin+`","totp":"`+totp+`"}`, "")
		var gone struct{ ID string }
		_ = json.Unmarshal([]byte(body), &gone)
		code, body = send(t, "POST", u+"/batch", `{"operations":[{"resource":"lockers","op":"create","body":{"name":"d","pin":"`+pin+`","totp":"`+totp+`"}},`+
			`{"resource":"lockers","op":"patch","id":"`+made.ID+`","if_match":5,"body":{"pin":"`+pin+`","totp":"`+totp+`"}},`+
			`{"resource":"lockers","op":"update","id":"`+made.ID+`","if_match":6,"body":{"name":"e"}},`+
			`{"resource":"lockers","op":"delete","id":"`+gone.ID+`","if_match":1},`+
			`{"resource":"lockers","op":"restore","id":"`+gone.ID+`","if_match":2},`+
			`{"resource":"lockers","op":"restore","id":"`+gone.ID+`","if_match":3}]}`, "")
		clean("batch", code, body, 200)
		for _, r := range storedRows(t, store, "locker") {
			if r["pin"] != pin || r["totp"] != totp {
				t.Errorf("the batch lost a secret: %v", r)
			}
		}
		code, body = send(t, "DELETE", u+"/lockers/"+gone.ID, "", "", "If-Match", `"3"`)
		clean("DELETE", code, body, 204)
		code, body = send(t, "POST", u+"/lockers/"+gone.ID+"/restore", "", "", "If-Match", `"4"`)
		clean("restore", code, body, 200)
		code, body = send(t, "POST", u+"/lockers/"+gone.ID+"/restore", "", "", "If-Match", `"5"`)
		clean("restore of a live record", code, body, 200)

		cs := mcpSession(t, u+"/mcp")
		text, isErr := tool(t, cs, "open", map[string]any{"href": "/lockers/" + made.ID})
		clean("MCP open", map[bool]int{false: 200, true: 500}[isErr], text, 200)
		text, isErr = tool(t, cs, "run", map[string]any{"href": "/lockers", "control": "create", "input": map[string]any{"name": "e", "pin": pin, "totp": totp}})
		clean("MCP run create", map[bool]int{false: 200, true: 500}[isErr], text, 200)

		code, body = send(t, "GET", u+"/openapi.json", "", "")
		if code != 200 || !strings.Contains(strings.ReplaceAll(body, " ", ""), `"writeOnly":true`) {
			t.Errorf("OpenAPI does not mark the secret writeOnly: %d", code)
		}
		var spec struct {
			Components struct {
				Schemas map[string]struct{ Required []string } `json:"schemas"`
			} `json:"components"`
		}
		_ = json.Unmarshal([]byte(body), &spec)
		for name, s := range spec.Components.Schemas {
			required := strings.Join(s.Required, ",")
			if strings.HasPrefix(name, "locker") && strings.Contains(required, "pin") != (name == "locker_create") {
				t.Errorf("schema %s requires pin: %v (only the create should)", name, s.Required)
			}
			for _, optional := range []string{"totp", "key"} { // an optional Secret is required nowhere, the create included
				if strings.Contains(required, optional) {
					t.Errorf("schema %s requires the optional Secret %s: %v", name, optional, s.Required)
				}
			}
		}
	})
}

// A PUT that leaves the Secret out keeps it, in a single update and in a batch; a null removes it, or is a 400 when it is required.
func TestSecretPutKeepsAnAbsentSecret(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, store := app(Locker{}, Spare{})
		_, body := send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("PUT without the secret: %d %s", c, b)
		}
		if got := storedRows(t, store, "locker")[0]; got["pin"] != pin || got["name"] != "b" {
			t.Errorf("a replace that left the secret out lost it: %v", got)
		}
		if c, b := send(t, "POST", u+"/batch", `{"operations":[{"resource":"lockers","op":"update","id":"`+made.ID+`","if_match":2,"body":{"name":"c"}}]}`, ""); c != 200 || strings.Contains(b, "error") {
			t.Fatalf("batch update: %d %s", c, b)
		}
		if got := storedRows(t, store, "locker")[0]; got["pin"] != pin || got["name"] != "c" {
			t.Errorf("a batch update that left the secret out lost it: %v", got)
		}
		if c, b := send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"d","pin":null}`, "", "If-Match", `"3"`); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a null for a required Secret: %d %s, want 400 at /pin", c, b)
		}

		_, body = send(t, "POST", u+"/spares", `{"name":"a","key":"k1"}`, "")
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PUT", u+"/spares/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("PUT without the optional secret: %d %s", c, b)
		}
		if got := storedRows(t, store, "spare")[0]; got["key"] != "k1" {
			t.Errorf("a replace lost an optional secret: %v", got)
		}
		if c, b := send(t, "PUT", u+"/spares/"+made.ID, `{"name":"b","key":null}`, "", "If-Match", `"2"`); c != 200 {
			t.Fatalf("PUT with a null: %d %s", c, b)
		}
		if got := storedRows(t, store, "spare")[0]; got["key"] != nil {
			t.Errorf("a null did not remove the secret: %v", got)
		}
	})
}

// Spare holds an optional Secret.
type Spare struct{ Schema }

func (Spare) Fields() []Field { return []Field{String("name"), String("key").Secret().Optional()} }

// Strict holds a Secret with a minimum length.
type Strict struct{ Schema }

func (Strict) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(8)} }

// Hooked's hook sees the Secret, and a stored Secret that the hook leaves as it is is not checked again.
type Cellar struct{ Schema }

var seenByHook, seenByRule []string

func (Cellar) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(8)} }
func (Cellar) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		seenByHook = append(seenByHook, string(req.Op)+":"+str(rec["pin"])+":"+str(req.Old["pin"]))
		return nil
	}
}
func (Cellar) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		seenByRule = append(seenByRule, string(req.Op)+":"+str(req.New["pin"])+":"+str(req.Old["pin"]))
		return Allow(), nil
	}
}

func str(v any) string { s, _ := v.(string); return s }

// A Hook and a Rule see the Secret (rec, Old, New) though no answer holds it.
func TestSecretIsSeenByHooksAndRules(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		seenByHook, seenByRule = nil, nil
		u, _ := app(Cellar{})
		_, body := send(t, "POST", u+"/cellars", `{"name":"a","pin":"`+pin+`"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/cellars/"+made.ID, `{"pin":"new-`+pin+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("PATCH: %d %s", c, b)
		}
		if got := strings.Join(seenByHook, " "); got != "create:"+pin+": patch:new-"+pin+":"+pin {
			t.Errorf("the hook saw %q", got)
		}
		if got := strings.Join(seenByRule, " "); !strings.Contains(got, "create:"+pin+":") || !strings.Contains(got, "patch:new-"+pin+":"+pin) {
			t.Errorf("the rule saw %q", got)
		}
	})
}

// A stored Secret that breaks a limit raised later (the stores differ only in the Secret) must not change the answer of a PATCH
// that leaves it out: a 400 on /pin would say how long the stored value is.
func TestSecretPatchChecksOnlyWhatItSends(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		answer := func(schema Interface, resource, stored string) (int, string) {
			u, store := app(schema)
			id := model.NewID()
			err := store.Do(t.Context(), func(tx model.Tx) error {
				return tx.Insert(resource, model.StampCreate(model.Record{"id": id, "name": "a", "pin": stored}, model.Stamp{At: time.Now()}))
			})
			if err != nil {
				t.Fatal(err)
			}
			return send(t, "PATCH", u+"/"+resource+"s/"+id, `{"name":"b"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		for resource, s := range map[string]Interface{"strict": Strict{}, "cellar": Cellar{}} { // Cellar has a hook, whose re-check must not undo it
			c1, b1 := answer(s, resource, "long-enough-secret")
			c2, b2 := answer(s, resource, "x")
			if c1 != 200 || c2 != c1 || strings.Contains(b1+b2, "pin") {
				t.Errorf("%T: stored long: %d %s; stored short: %d %s; want the same 200", s, c1, b1, c2, b2)
			}
		}
		// a patch that sends the Secret is held to the limits
		u, _ := app(Strict{})
		_, body := send(t, "POST", u+"/stricts", `{"name":"a","pin":"long-enough-secret"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/stricts/"+made.ID, `{"pin":"x"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 400 {
			t.Errorf("a patch of a too short Secret: %d %s, want 400", c, b)
		}
	})
}

type bad1 struct{ Schema }

func (bad1) Fields() []Field { return []Field{String("a").Secret().Filter()} }

type bad2 struct{ Schema }

func (bad2) Fields() []Field { return []Field{String("a").Secret().Unique()} }

type bad3 struct{ Schema }

func (bad3) Fields() []Field  { return []Field{String("a").Secret(), String("b")} }
func (bad3) Indexes() []Index { return []Index{Unique("a", "b")} }

type bad4 struct{ Schema }

func (bad4) Fields() []Field { return []Field{String("a").Secret().Sort()} }

type bad5 struct{ Schema }

func (bad5) Fields() []Field { return []Field{String("a").Secret().Default("x")} }

type bad6 struct{ Schema }

func (bad6) Fields() []Field { return []Field{Enum("a").Secret().Values("x", "y")} }

type bad7 struct{ Schema }

func (bad7) Fields() []Field { return []Field{String("a").Secret().Immutable()} }

// A Secret that an index, a filter, a sort, an enum, a default, a conflict or an edge would show is refused when the schema is read.
func TestSecretRefusals(t *testing.T) {
	for _, s := range []Interface{bad1{}, bad2{}, bad3{}, bad4{}, bad5{}, bad6{}, bad7{}} {
		_, err := resources([]Interface{s, Locker{}})
		if err == nil || !strings.Contains(err.Error(), "Secret") {
			t.Errorf("%T: %v, want a refusal that names Secret", s, err)
		}
	}
	code, _, errs := do(t, envOf("Z0_STORE", "memory"), []Interface{bad1{}})
	if code != 1 || !strings.Contains(errs, "Secret") { // a declaration error is exit 1 (docs/schema.md)
		t.Errorf("a Secret that is Filter: exit %d %q, want 1", code, errs)
	}
}

// Cabinet's rule scopes on its Secret: refused (a refusal, never a list filtered by the secret, whose value the cursor would bind).
type Cabinet struct{ Schema }

func (Cabinet) Fields() []Field { return []Field{String("pin").Secret()} }
func (Cabinet) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(Eq("pin", pin)), nil }
}

func TestSecretScopeIsRefused(t *testing.T) {
	h := handlerFor(t, []Interface{Cabinet{}})
	if w := call(h, "GET", "/cabinets", ""); w.Code != 403 {
		t.Errorf("a list scoped on a Secret: %d %s, want 403", w.Code, w.Body)
	}
}

// Crate holds a large public memo and a large Secret; a Dock names a Crate.
type Crate struct{ Schema }

func (Crate) Fields() []Field { return []Field{Text("memo"), Text("pin").Secret()} }

type Dock struct{ Schema }

func (Dock) Fields() []Field { return []Field{Text("note").Optional()} }
func (Dock) Edges() []Edge   { return []Edge{To("crate", Crate{})} }

// The page of a list with expand, and its next, do not depend on the size of a Secret: neither the read of the targets (a target
// that is deleted makes the engine weigh what it read) nor the weight of the embedded targets may count it. The stores differ only
// in the size of the Secrets.
func TestSecretSizeDoesNotChangeAnExpandedPage(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		page := func(secret string) string {
			u, store := app(Crate{}, Dock{})
			memo := strings.Repeat("m", 25<<10)
			err := store.Do(t.Context(), func(tx model.Tx) error {
				for i := range 201 {
					id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
					c := model.StampCreate(model.Record{"id": id, "memo": memo, "pin": secret}, model.Stamp{At: time.Unix(int64(i), 0)})
					if i == 100 { // a deleted target: the read finds fewer than it asked for
						c = model.StampDelete(c, model.Stamp{At: time.Unix(1, 0)})
					}
					if err := tx.Insert("crate", c); err != nil {
						return err
					}
					d := model.StampCreate(model.Record{"id": fmt.Sprintf("00000000-0000-4000-9000-%012d", i), "crate_id": id, "note": memo[:20000]}, model.Stamp{At: time.Unix(int64(i), 0)})
					if err := tx.Insert("dock", d); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			code, body := send(t, "GET", u+"/docks?expand=crate&limit=200", "", "", "Accept", "application/vnd.z0+json")
			if code != 200 || strings.Contains(body, "ssss") {
				t.Fatalf("%d (holds the secret: %v)", code, strings.Contains(body, "ssss"))
			}
			i := strings.Index(body, `"next"`)
			return body[max(i, 0):][:min(len(body)-max(i, 0), 150)] + " " + strconv.Itoa(strings.Count(body, `"crate_id"`))
		}
		small, big := page("x"), page(strings.Repeat("s", 25<<10))
		if small != big {
			t.Errorf("the page with small Secrets %q, with large ones %q", small, big)
		}
	})
}

// Shrink's hook sets its Secret to a value its own limit refuses on the record named "shrink".
type Shrink struct{ Schema }

func (Shrink) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(3)} }
func (Shrink) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["name"] == "shrink" {
			rec["pin"] = "s"
		}
		return nil
	}
}

// What a Hook makes of a Secret is checked, though the Secret a write left alone is not: a Hook that sets a value its field refuses
// is a 400, on a create and on a patch.
func TestSecretAHookThatSetsAnInvalidSecretIsRefused(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, _ := app(Shrink{})
		if c, b := send(t, "POST", u+"/shrinks", `{"name":"shrink","pin":"long-enough"}`, ""); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a create whose hook shrinks the Secret: %d %s, want 400 at /pin", c, b)
		}
		_, body := send(t, "POST", u+"/shrinks", `{"name":"ok","pin":"long-enough"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/shrinks/"+made.ID, `{"name":"shrink"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a patch whose hook shrinks the Secret: %d %s, want 400 at /pin", c, b)
		}
	})
}
