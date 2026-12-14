// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/testdb"
)

// TestMCPRunsAMoveByItsName: an agent opens the record, sees the control `pay`, runs it with the version, and cannot run the move the
// record no longer offers.
func TestMCPRunsAMoveByItsName(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	href := "/purchases/" + o.ID
	cs := mcpSession(t, ts.URL+"/mcp")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr || !strings.Contains(text, `"pay"`) || strings.Contains(text, `"ship"`) {
		t.Fatalf("open: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "pay", "version": 1}); isErr || !strings.Contains(text, `"status":200`) || !strings.Contains(text, `"paid"`) {
		t.Fatalf("run pay: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "pay", "version": 2}); !isErr {
		t.Errorf("pay again was offered or ran: %s", text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "cancel", "version": 2, "input": map[string]any{"cancel_reason": "late"}}); isErr || !strings.Contains(text, `"cancelled"`) {
		t.Errorf("run cancel with its input: %v %s", isErr, text)
	}
}

// TestAMoveControlNamesItsInputFieldsOnly: the control of a move says in `fields` the inputs it takes (the explorer draws those and no
// others), a move without input has none and no body type, and a MoveAny asks for the field it ends in.
func TestAMoveControlNamesItsInputFieldsOnly(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	_, _, doc := hdo(t, "GET", ts.URL+"/purchases/"+o.ID, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Controls map[string]struct {
			Method string
			Type   string
			Fields []struct{ Name string }
		} `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	names := func(name string) (out []string) {
		for _, f := range d.Controls[name].Fields {
			out = append(out, f.Name)
		}
		return out
	}
	if c := d.Controls["cancel"]; c.Method != "POST" || c.Type != "application/json" || !slices.Equal(names("cancel"), []string{"cancel_reason"}) {
		t.Errorf("the control cancel: %+v", c)
	}
	if !slices.Equal(names("reopen"), []string{"status"}) {
		t.Errorf("the control reopen asks for %v", names("reopen"))
	}
	if c := d.Controls["pay"]; c.Method != "POST" || c.Type != "" || len(c.Fields) != 0 {
		t.Errorf("the control pay: %+v", c)
	}
}

// TestTheProbeLeavesTheInputOut: the control of a move is judged on the record without the move's input (it has none yet), and only a
// Deny of that hides it; a rule that denies once the input is there refuses the write and keeps the control.
func TestTheProbeLeavesTheInputOut(t *testing.T) {
	t.Parallel()
	a, ts := postgresApp(t, []Interface{Purchase{}}, owned)
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{"cancel_reason":"old"}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	// a cancel whose new record holds a cancel_reason is refused: what the probe, which leaves the input out, cannot see
	activate(t, a, "", Purchase{}, `[{"key":"no-reason","when":{"all":[{"field":"$request.action","eq":"cancel"},{"field":"$new.cancel_reason","ne":null}]},`+
		`"then":{"effect":"deny"}},`+allowRow+`]`)
	if got := strings.Join(controlNamesOf(t, one), " "); !strings.Contains(got, "cancel") {
		t.Errorf("the controls of a record whose old reason the rule dislikes: %s", got)
	}
	if c, _, b := hdo(t, "POST", one+"/cancel", `{"cancel_reason":"x"}`, "If-Match", `"1"`); c != 403 {
		t.Errorf("a cancel with the reason the rule dislikes: %d %s", c, b)
	}
}

// Parcel belongs to its owner, who is the only one to see it, and has a move.
type Parcel struct{ Schema }

func (Parcel) Fields() []Field {
	return []Field{String("owner").MaxLen(20).Immutable(), Enum("status").Values("new", "paid").Default("new")}
}
func (Parcel) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("new")} }

// TestAHiddenRecordNeverAnswersAboutItsState: a stranger who asks a move gets the 404 of an absent record whatever state the record
// is in (never action_refused), and the owner learns the state only after the version.
func TestAHiddenRecordNeverAnswersAboutItsState(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Parcel{}}, allowAllSeed([]Interface{Parcel{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, b := asUser(a, "alice", "POST", "/parcels", `{"owner":"alice"}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	if c != http.StatusCreated {
		t.Fatalf("create: %d %s", c, b)
	}
	one := "/parcels/" + o.ID
	for _, state := range []string{"new", "paid"} {
		if state == "paid" {
			if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"1"`); c != 200 {
				t.Fatalf("pay: %d %s", c, b)
			}
		}
		for _, hdr := range [][]string{{"If-Match", `"1"`}, {"If-Match", `"2"`}, nil} {
			if c, b := asUser(a, "bob", "POST", one+"/pay", "", hdr...); c != 404 && c != 428 || strings.Contains(b, "action_refused") {
				t.Errorf("bob asks pay of a %s parcel with %v: %d %s", state, hdr, c, b)
			}
		}
	}
	if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("the owner pays again: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"1"`); c != 412 {
		t.Errorf("the owner pays with a stale version: %d %s", c, b)
	}
}

// TestOpenAPISaysTheMoves: the path and operationId of each move, the ops of the batch, and the code action_refused only when a move or
// a Strict field exists.
func TestOpenAPISaysTheMoves(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var d struct {
		Paths map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"pay": "pay_purchase", "ship": "ship_purchase", "cancel": "cancel_purchase", "reopen": "reopen_purchase"} {
		op, _ := d.Paths["/purchases/{id}/"+name]["post"].(map[string]any)
		if got := op["operationId"]; got != id {
			t.Errorf("the operationId of %s: %q, want %q", name, got, id)
		}
	}
	body := func(name string) map[string]any {
		op, _ := d.Paths["/purchases/{id}/"+name]["post"].(map[string]any)
		rb, _ := op["requestBody"].(map[string]any)
		c, _ := rb["content"].(map[string]any)
		j, _ := c["application/json"].(map[string]any)
		sc, _ := j["schema"].(map[string]any)
		return sc
	}
	if sc := body("cancel"); sc == nil || sc["additionalProperties"] != false || len(sc["properties"].(map[string]any)) != 1 || sc["properties"].(map[string]any)["cancel_reason"] == nil {
		t.Errorf("the body of cancel: %v", sc)
	}
	if sc := body("reopen"); sc == nil || len(sc["properties"].(map[string]any)) != 1 || sc["properties"].(map[string]any)["status"] == nil || len(sc["required"].([]any)) != 1 {
		t.Errorf("the body of reopen: %v", sc)
	}
	if sc := body("pay"); sc != nil {
		t.Errorf("pay takes no body, the document says %v", sc)
	}
	var any_ any
	_ = json.Unmarshal([]byte(doc), &any_)
	var found bool
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if e, ok := x["enum"].([]any); ok && slices.Contains(e, any("create")) && slices.Contains(e, any("restore")) {
				found = slices.Contains(e, any("pay")) && slices.Contains(e, any("reopen"))
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(any_)
	if !found {
		t.Errorf("the op enum of the batch does not list the moves")
	}
	if !strings.Contains(doc, "action_refused") {
		t.Errorf("the document of an app with moves does not list action_refused")
	}
	_, ts2 := postgresApp(t, []Interface{Note{}})
	if _, _, doc2 := hdo(t, "GET", ts2.URL+"/openapi.json", ""); !strings.Contains(doc2, "action_refused") || strings.Contains(doc2, `"pay"`) {
		t.Errorf("the document of an app whose only moves are core's decision_version ones lists action_refused, and no move of its own")
	}
	_, ts3 := postgresApp(t, []Interface{Shipment{}})
	if _, _, doc3 := hdo(t, "GET", ts3.URL+"/openapi.json", ""); !strings.Contains(doc3, "action_refused") {
		t.Errorf("the document of an app with a Strict field does not list action_refused")
	}
}

// appMaker makes an App on one store and serves it.
type appMaker func(*testing.T, []Interface, ...Option) (*App, *httptest.Server)

// pgStore is WithPool over a scratch database of the PostgreSQL 18 with the tables of the DDL of schemas and opts (the options a test gives
// New, its seed too: a handler needs the outbox table). A test that fails when no PostgreSQL answers: it is never skipped.
func pgStore(t *testing.T, schemas []Interface, opts ...Option) Option {
	t.Helper()
	return pgStoreWith(t, nil, schemas, opts...)
}

// pgNew is New over pgStore of the same options. The app is closed when the test ends, before its pool: an outbox runner left
// running would log its failed steps into whatever slog default a later test has set.
func pgNew(t *testing.T, schemas []Interface, opts ...Option) (*App, error) {
	t.Helper()
	a, err := newEnv(processEnv(opts), schemas, slices.Concat([]Option{withTuning(tuneOf(t)), pgStore(t, schemas, opts...)}, opts)...) // the store first: a test option reads the pool after it; a fresh slice
	if err == nil {
		t.Cleanup(a.Close)
	}
	return a, err
}

// pgStoreWith is pgStore over a pool that tune (when not nil) has changed before it opens, for a tracer.
func pgStoreWith(t testing.TB, tune func(*pgxpool.Config), schemas []Interface, opts ...Option) Option {
	t.Helper()
	u := pgDB(t, schemas, opts...)
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = testdb.MaxConns
	if tune != nil {
		tune(cfg)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return WithPool(pool)
}

// pgEnv is the environment of a command (run, do, start): DATABASE_URL of the pgDB of schemas and the pairs kv, key and value. A command
// that ends before it touches the store has a database it never opens.
func pgEnv(t testing.TB, schemas []Interface, kv ...string) func(string) string {
	t.Helper()
	return envOf(append([]string{"DATABASE_URL", pgDB(t, schemas, allowAllSeed(schemas)...)}, kv...)...)
}

// pgDB is the URL of a scratch database with the tables of the DDL of schemas and opts, and the three role timeouts.
func pgDB(t testing.TB, schemas []Interface, opts ...Option) string {
	t.Helper()
	var out, errs syncBuffer
	var ddl []string
	// ponytail: options the ddl command refuses are options New refuses too, and such a test asserts New's error: the database stays empty.
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code == 0 {
		ddl = append(ddl, out.String())
	}
	u := fromDDL(t, ddl...)
	// the three timeouts z0 warns about when a role has none, so that a test that reads the start note reads core's own; a setting of
	// the role in a database is not copied with a template, so it is set on the copy
	exec(t, u, `DO $$ DECLARE s text; BEGIN FOREACH s IN ARRAY ARRAY['statement_timeout','idle_in_transaction_session_timeout','lock_timeout'] LOOP `+
		`EXECUTE format('ALTER ROLE %I IN DATABASE %I SET %I = ''30s''', current_user, current_database(), s); END LOOP; END $$`)
	return u
}

// postgresAppWith is postgresApp over a pool that tune (when not nil) has changed before it opens, for a tracer.
func postgresAppWith(t *testing.T, tune func(*pgxpool.Config), schemas []Interface, opts ...Option) (*App, *httptest.Server) {
	t.Helper()
	opts = append(allowAllSeed(schemas), opts...)
	a, err := New(schemas, append([]Option{withTuning(tuneOf(t)), pgStoreWith(t, tune, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts
}

// onPostgres runs a test on PostgreSQL, where a write is SERIALIZABLE and a loser of a race is rerun. The subtest is named "postgres".
func onPostgres(t *testing.T, test func(*testing.T, appMaker)) {
	t.Run("postgres", func(t *testing.T) { test(t, postgresApp) })
}
