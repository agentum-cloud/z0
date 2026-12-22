// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Knob is the resource of the overrides of these tests, whose Hook asks CheckSetting as contrib/settings does.
type Knob struct{ Schema }

func (Knob) Fields() []Field {
	return []Field{String("key").MaxLen(100).Unique(), String("value").MaxLen(100), Enum("status").Values("active", "off").Default("active")}
}

func (Knob) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		key, _ := rec["key"].(string)
		switch req.Op {
		case OpDelete:
			return CheckSetting(ctx, key, nil)
		case OpCreate, OpUpdate, OpPatch:
			value, _ := rec["value"].(string)
			return CheckSetting(ctx, key, json.RawMessage(value))
		}
		return nil
	}
}

// Retcase is a resource whose table admits ann only: no row admits the handler of the retention pass.
type Retcase struct{ Schema }

func (Retcase) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

// TwinA and TwinB name each other (optional edges): a cycle across two resources.
type TwinA struct{ Schema }

func (TwinA) Fields() []Field { return nil }
func (TwinA) Edges() []Edge   { return []Edge{To("twin", TwinB{}).Optional()} }

type TwinB struct{ Schema }

func (TwinB) Fields() []Field { return nil }
func (TwinB) Edges() []Edge   { return []Edge{To("twin", TwinA{}).Optional()} }

// Warden names a dept and refuses its own erase: a member the rows keep.
type Warden struct{ Schema }

func (Warden) Fields() []Field { return nil }
func (Warden) Edges() []Edge   { return []Edge{To("dept", Dept{})} }

// Trail is an Immutable resource only its plugin's handler writes, deletes or erases, as contrib/audit's Audit is.
type Trail struct{ Schema }

func (Trail) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }
func (Trail) Immutable() bool { return true }

func init() {
	for _, s := range []Interface{Knob{}, TwinA{}, TwinB{}, Trail{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	rowsOf[reflect.TypeOf(Retcase{})] = `[{"key":"ann","when":{"field":"$actor.id","eq":"ann"},"then":{"effect":"allow"}}]`
	rowsOf[reflect.TypeOf(Warden{})] = `[{"key":"no-erase","when":{"field":"$request.action","eq":"erase"},"then":{"effect":"deny"}},` + allowRow + `]`
}

const (
	day1   = "86400000"  // milliseconds, as a duration is stored
	days3  = "259200000" // 3 days
	days5  = "432000000"
	days8  = "691200000"
	days9  = "777600000"
	days10 = "864000000"
	days20 = "1728000000"
)

// retWorld is an app over schemas, its windows read from src (a source of stored values), and the pool to age rows with.
func retWorld(t *testing.T, schemas []Interface, src map[string]string, more ...Option) (*App, *httptest.Server, *pgxpool.Pool) {
	t.Helper()
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(append(allowAllSeed(schemas), withTuning(tuneOf(t)), WithPool(pool), asAnn, withSource(src)), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts, pool
}

// ageDeleted says the record of table was deleted days days ago.
func ageDeleted(t *testing.T, pool *pgxpool.Pool, table, id string, days int) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE `+table+` SET deleted_at = now() - $2 * interval '1 day' WHERE id = $1`, id, days); err != nil {
		t.Fatal(err)
	}
}

func rowCount(t *testing.T, pool *pgxpool.Pool, table, id string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Law: Reference.due_referrers_due
// A retention setting is read only for a stored resource of the app (the bare key and an unknown
// resource are 422), and keep_for is refused for a resource an edge names (a deleted one could stay named for ever).
func TestRetentionSettingsNeedAResource(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}, Transfer{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	set := func(key string) int {
		c, _, b := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+day1+`"}`)
		if c == 422 && !strings.Contains(b, "key") {
			t.Errorf("%s: a 422 that does not name the key: %s", key, b)
		}
		return c
	}
	for key, want := range map[string]int{
		"z0.data.erase_after":          422, // the bare key
		"z0.data.keep_for":             422,
		"z0.data.erase_after@nowhere":  422, // no such resource
		"z0.data.keep_for@dept":        422, // a transfer and a dept name a dept
		"z0.data.keep_for@transfer":    201, // nothing names a transfer
		"z0.data.erase_after@transfer": 201,
	} {
		if c := set(key); c != want {
			t.Errorf("%s: %d, want %d", key, c, want)
		}
	}
}

// Law: Reference.due_referrers_due
// Along an edge a referrer's window is no longer than its target's, whichever is written, and a
// reset (a delete of the row) is held to the same rule; two writes that each hold alone and cross are not both kept.
func TestEraseWindowsFollowTheEdges(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}, Transfer{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	rows := map[string]string{} // the id of the row of each key
	put := func(key, value string) int {
		c, h, b := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+value+`"}`)
		if c == 201 {
			rows[key] = idOf(t, b)
			rows[key+"#etag"] = h.Get("ETag")
		}
		return c
	}
	patch := func(key, value string) int {
		c, _, _ := hdo(t, "PATCH", ts.URL+"/knobs/"+rows[key], `{"value":"`+value+`"}`, "If-Match", rows[key+"#etag"], "Content-Type", "application/merge-patch+json")
		return c
	}
	const dept, transfer = "z0.data.erase_after@dept", "z0.data.erase_after@transfer"
	if c := put(dept, days10); c != 422 { // a referrer that is never erased names a target that is
		t.Errorf("dept 10 d while transfer is never: %d, want 422", c)
	}
	for _, key := range []string{transfer, dept} {
		if c := put(key, map[string]string{transfer: days8, dept: days10}[key]); c != 201 {
			t.Fatalf("%s: %d, want 201", key, c)
		}
	}
	if c := patch(transfer, days20); c != 422 { // longer than dept's 10 d
		t.Errorf("transfer 20 d under a dept of 10 d: %d, want 422", c)
	}
	if c := patch(dept, days5); c != 422 { // shorter than transfer's 8 d
		t.Errorf("dept 5 d under a transfer of 8 d: %d, want 422", c)
	}
	if c, _, _ := hdo(t, "DELETE", ts.URL+"/knobs/"+rows[transfer], "", "If-Match", rows[transfer+"#etag"]); c != 422 { // transfer would be never, dept is 10 d
		t.Errorf("reset of transfer while dept is finite: %d, want 422", c)
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, f := range []func() int{func() int { return patch(transfer, days9) }, func() int { return patch(dept, days8) }} {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = f() }()
	}
	wg.Wait()
	if codes[0] == 200 && codes[1] == 200 {
		t.Errorf("transfer 9 d and dept 8 d both kept: %v", codes)
	}
}

// G4 L4: on a cycle of resources (TwinA and TwinB name each other) a window of never is no order: the windows are set one by one or in one /batch,
// and the second must equal the first (the Lean Mono allows equal windows); an unequal one is 422 either way.
func TestEraseWindowsOfACycleAreSetEqual(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{TwinA{}, TwinB{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	post := func(key, value string) int {
		c, _, _ := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+value+`"}`)
		return c
	}
	const a, b = "z0.data.erase_after@twina", "z0.data.erase_after@twinb"
	if c := post(a, days5); c != 201 {
		t.Fatalf("the first window of the cycle: %d, want 201", c)
	}
	if c := post(b, days8); c != 422 {
		t.Errorf("a second window that differs: %d, want 422", c)
	}
	if c := post(b, days5); c != 201 {
		t.Errorf("a second window that equals the first: %d, want 201", c)
	}
	_, ts2 := postgresApp(t, []Interface{TwinA{}, TwinB{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	op := func(key, value string) string {
		return `{"resource":"knobs","op":"create","body":{"key":"` + key + `","value":"` + value + `"}}`
	}
	if c, _, body := hdo(t, "POST", ts2.URL+"/batch", `{"operations":[`+op(a, days9)+`,`+op(b, days9)+`]}`); c != 200 {
		t.Errorf("both windows of the cycle in one /batch: %d %s, want 200", c, body)
	}
}

// Law: Reference.due_closure_erasable
// The pass erases a deleted record past its window and past the floor of 8 days: 9 d with a
// window of 1 d goes, 7 d stays (the floor), 9 d with a window of 30 d or none stays.
func TestThePassErasesPastWindowAndFloor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src          map[string]string
		gone9, gone7 bool
	}{
		"1 day":  {map[string]string{"z0.data.erase_after@order": day1}, true, false},
		"never":  {nil, false, false},
		"20 day": {map[string]string{"z0.data.erase_after@order": days20}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, ts, pool := retWorld(t, []Interface{Order{}}, tc.src)
			o9 := erased(t, ts.URL, "orders", `{"number":"a"}`)
			o7 := erased(t, ts.URL, "orders", `{"number":"b"}`)
			ageDeleted(t, pool, "orders", o9, 9)
			ageDeleted(t, pool, "orders", o7, 7)
			var log bytes.Buffer
			a.retain(t.Context(), &log)
			if got := rowCount(t, pool, "orders", o9) == 0; got != tc.gone9 {
				t.Errorf("9 days deleted: gone %t, want %t (%s)", got, tc.gone9, log.String())
			}
			if got := rowCount(t, pool, "orders", o7) == 0; got != tc.gone7 {
				t.Errorf("7 days deleted: gone %t, want %t", got, tc.gone7)
			}
		})
	}
}

// Law: Tokens.erase_one_clock
// 19.13e, 931 L2: the pass reads the clock ONCE, from the database (the stamps of deleted_at are the database's now()), never the host's. The database's
// clock here lags the host's by 3 days (the schema lag shadows now() on the app's pool, as the identity tests do): a record deleted 9 days ago by the
// host's clock is 6 by the database's, below the floor of 8 days, and stays; one deleted 12 days ago is 9 and goes. The host's clock would erase both.
func TestThePassReadsTheDatabasesClock(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a schema to the database
	schemas := []Interface{Order{}}
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u) // the true clock: it ages the rows
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), `CREATE SCHEMA lag;
		CREATE FUNCTION lag.now() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT pg_catalog.now() - interval '3 days' $$;
		CREATE FUNCTION lag.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS $$ SELECT pg_catalog.clock_timestamp() - interval '3 days' $$`); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = `"$user", public, lag, pg_catalog`
	lagged, err := pgxpool.NewWithConfig(t.Context(), cfg) // the app's: its now() lags
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lagged.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), withTuning(tuneOf(t)), WithPool(lagged), asAnn, withSource(map[string]string{"z0.data.erase_after@order": day1}))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	o9 := erased(t, ts.URL, "orders", `{"number":"a"}`)
	o12 := erased(t, ts.URL, "orders", `{"number":"b"}`)
	ageDeleted(t, pool, "orders", o9, 9)
	ageDeleted(t, pool, "orders", o12, 12)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "orders", o9) != 1 {
		t.Errorf("a record 9 days deleted by the host's clock, 6 by the database's, was erased (%s)", log.String())
	}
	if rowCount(t, pool, "orders", o12) != 0 {
		t.Errorf("a record 12 days deleted by the host's clock, 9 by the database's, stays (%s)", log.String())
	}
}

// A pass whose read of the database's clock fails erases nothing: with the context cancelled it says nothing (the app is stopping), with the
// context live (the pool closed) it says one line about the database's clock.
func TestAPassWithNoClockErasesNothing(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Order{}}, map[string]string{"z0.data.erase_after@order": day1})
	id := erased(t, ts.URL, "orders", `{"number":"a"}`)
	ageDeleted(t, pool, "orders", id, 9) // due
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	var log bytes.Buffer
	a.retain(cancelled, &log)
	if log.Len() != 0 || rowCount(t, pool, "orders", id) != 1 {
		t.Errorf("a cancelled pass: %q, the row left %d; want no line and the row", log.String(), rowCount(t, pool, "orders", id))
	}
	other, err := pgxpool.NewWithConfig(t.Context(), pool.Config()) // counts the rows once the app's pool is closed
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	pool.Close()
	a.retain(t.Context(), &log)
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "the database's clock") {
		t.Errorf("a pass with the pool closed said %d lines: %q, want one about the database's clock", n, log.String())
	}
	if rowCount(t, other, "orders", id) != 1 {
		t.Error("a pass with no clock erased the due row")
	}
}

// The pass is judged by the rows as any request is: a table that admits no handler z0_retention erases nothing, and the pass says
// so in one line.
func TestThePassIsJudgedByRows(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Retcase{}}, map[string]string{"z0.data.erase_after@retcase": day1})
	id := erased(t, ts.URL, "retcases", `{"note":"x"}`)
	ageDeleted(t, pool, "retcases", id, 9)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "retcases", id) != 1 {
		t.Errorf("a record was erased though no row admits the pass")
	}
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "z0_retention") {
		t.Errorf("the pass said %d lines: %q, want one that names the handler", n, log.String())
	}
}

// Law: Reference.due_closure_erasable
// A cycle across two resources is erased by ONE set (its two deletes in one statement: two
// separate deletes would fail on the first foreign key).
func TestACycleAcrossTwoResourcesIsErasedAsOneSet(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{TwinA{}, TwinB{}}, map[string]string{"z0.data.erase_after@twina": day1, "z0.data.erase_after@twinb": day1})
	_, _, b := hdo(t, "POST", ts.URL+"/twinas", `{}`)
	x := idOf(t, b)
	_, _, b = hdo(t, "POST", ts.URL+"/twinbs", `{"twin_id":"`+x+`"}`)
	y := idOf(t, b)
	for _, s := range []string{
		`UPDATE twinas SET twin_id = '` + y + `', deleted_at = now() - interval '9 days' WHERE id = '` + x + `'`,
		`UPDATE twinbs SET deleted_at = now() - interval '9 days' WHERE id = '` + y + `'`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "twinas", x)+rowCount(t, pool, "twinbs", y) != 0 {
		t.Errorf("the cycle was not erased: %s", log.String())
	}
}

// Law: Reference.drop_refused_closed
// A member the rows refuse keeps every member it names, to a fixpoint, and the rest of the pass goes
// on: a dept a refused keeper names stays with the keeper, a dept nobody names goes.
func TestARefusedMemberKeepsWhatItNames(t *testing.T) {
	t.Parallel()
	w := map[string]string{"z0.data.erase_after@dept": day1, "z0.data.erase_after@warden": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Warden{}}, w)
	named := erased(t, ts.URL, "depts", `{"name":"named"}`)
	free := erased(t, ts.URL, "depts", `{"name":"free"}`)
	_, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"live"}`)
	live := idOf(t, b)
	_, _, b = hdo(t, "POST", ts.URL+"/wardens", `{"dept_id":"`+live+`"}`)
	keeper := idOf(t, b)
	// the keeper names the dept 'named' when it is deleted: set by SQL, as a live keeper cannot name a deleted dept through the API
	for _, s := range []string{
		`UPDATE wardens SET dept_id = '` + named + `', deleted_at = now() - interval '9 days' WHERE id = '` + keeper + `'`,
		`UPDATE depts SET deleted_at = now() - interval '9 days' WHERE id IN ('` + named + `', '` + free + `')`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "depts", named) != 1 || rowCount(t, pool, "wardens", keeper) != 1 {
		t.Errorf("the refused keeper or the dept it names was erased: %s", log.String())
	}
	if rowCount(t, pool, "depts", free) != 0 {
		t.Errorf("the dept nobody names stayed: %s", log.String())
	}
}

// G4 F6 (d): a referrer the closure adds that is deleted but not yet past its own window stays, and the dept it names with it: the pass erases a
// due dept together with the due records that name it, never with one that is not due.
func TestAReferrerNotYetDueKeepsWhatItNames(t *testing.T) {
	t.Parallel()
	w := map[string]string{"z0.data.erase_after@dept": day1, "z0.data.erase_after@transfer": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, w)
	dept := func(name string) string {
		_, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"`+name+`"}`)
		return idOf(t, b)
	}
	named, other, free := dept("named"), dept("other"), dept("free")
	_, _, b := hdo(t, "POST", ts.URL+"/transfers", `{"from_id":"`+named+`","to_id":"`+other+`"}`)
	young := idOf(t, b) // deleted 2 days ago: past no floor, so not due
	for _, s := range []string{
		`UPDATE transfers SET deleted_at = now() - interval '2 days' WHERE id = '` + young + `'`,
		`UPDATE depts SET deleted_at = now() - interval '9 days' WHERE id IN ('` + named + `', '` + free + `')`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "depts", named) != 1 || rowCount(t, pool, "transfers", young) != 1 {
		t.Errorf("a referrer not yet due was erased with the dept it names: %s", log.String())
	}
	if rowCount(t, pool, "depts", free) != 0 {
		t.Errorf("the dept nobody names stayed: %s", log.String())
	}
}

// Husk is a resource whose rows refuse the delete of the retention pass and admit everything else, its erase too.
type Husk struct{ Schema }

func (Husk) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

func init() {
	rowsOf[reflect.TypeOf(Husk{})] = `[{"key":"no-pass-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.handler","eq":"z0_retention"}]},"then":{"effect":"deny"}},` + allowRow + `]`
}

// G4 F5 (the correctness review's probe): each retention key of a resource is read on its own. A keep_for whose delete the rows refuse (said in one
// line) does not keep the erase_after of the same resource from erasing the deleted record past its window.
func TestARefusedKeepDoesNotSkipTheEraseOfTheSameResource(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Husk{}}, map[string]string{"z0.data.keep_for@husk": day1, "z0.data.erase_after@husk": day1})
	gone := erased(t, ts.URL, "husks", `{"note":"gone"}`)
	ageDeleted(t, pool, "husks", gone, 9)
	_, _, b := hdo(t, "POST", ts.URL+"/husks", `{"note":"old"}`)
	live := idOf(t, b)
	execSQL(t, pool, `UPDATE husks SET created_at = now() - interval '10 days' WHERE id = $1`, live)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "husks", gone) != 0 {
		t.Errorf("the deleted record past its window stayed: %s", log.String())
	}
	if rowCount(t, pool, "husks", live) != 1 || !strings.Contains(log.String(), "retention of husk") {
		t.Errorf("the live old record or the refusal line is wrong: %q", log.String())
	}
}

// G4 F1: the loop of the app runs the pass. With a short purgeEvery a tick alone, with no call of the pass, erases a due record (G7 moves the
// loop to a schedule: this test follows it).
func TestTheLoopRunsTheRetentionPass(t *testing.T) {
	t.Parallel()
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	tuneOf(t).purgeEvery.Set(20 * time.Millisecond)
	_, ts, pool := retWorld(t, []Interface{Order{}}, map[string]string{"z0.data.erase_after@order": day1})
	id := erased(t, ts.URL, "orders", `{"number":"a"}`)
	ageDeleted(t, pool, "orders", id, 9)
	for end := time.Now().Add(pgtest.Patience); rowCount(t, pool, "orders", id) != 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if rowCount(t, pool, "orders", id) != 0 {
		t.Error("the due record was not erased by the loop of the app")
	}
}

// Law: Reference.due_closure_erasable
// keep_for is the only deleter of a trail a plugin owns: a request's delete or erase of its
// rows is 403 whatever the rows say, the pass deletes (soft) the rows older than keep_for as the plugin's handler and leaves the younger, and
// with no erase_after it erases nothing.
func TestKeepForIsTheOnlyDeleter(t *testing.T) {
	t.Parallel()
	hd, opt := WithPlugin(Plugin{Name: "trail", Handler: Handler{Only: []Need{{Resource: "trail", Op: OpCreate}, {Resource: "trail", Op: OpDelete}}}})
	a, ts, pool := retWorld(t, []Interface{Trail{}}, map[string]string{"z0.data.keep_for@trail": day1}, opt)
	var old, young string
	err := Do(a.Context(t.Context()), AsHandler(hd), func(tx Tx) error {
		o, err := tx.Create("trail", map[string]any{"note": "old"})
		if err != nil {
			return err
		}
		y, err := tx.Create("trail", map[string]any{"note": "young"})
		old, young = o["id"].(string), y["id"].(string)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/trails", `{"note":"forged"}`); c != 403 {
		t.Errorf("a request's create of a trail row: %d %s, want 403", c, b)
	}
	if c, _, b := hdo(t, "DELETE", ts.URL+"/trails/"+young, "", "If-Match", `"1"`); c != 403 {
		t.Errorf("a request's delete of a trail row: %d %s, want 403", c, b)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE trails SET created_at = now() - interval '10 days' WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}
	a.retain(t.Context(), io.Discard)
	deleted := func(id string) bool {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM trails WHERE id = $1 AND deleted_at IS NOT NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !deleted(old) || deleted(young) {
		t.Errorf("after the pass: the old row deleted %t, the young one %t; want true, false", deleted(old), deleted(young))
	}
	if rowCount(t, pool, "trails", old) != 1 {
		t.Errorf("the pass erased a row with no erase_after")
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/trails/"+old+"/erase", "", "If-Match", `"2"`); c != 403 {
		t.Errorf("a request's erase of a deleted trail row: %d %s, want 403", c, b)
	}
}

// ExpiringTally is a Private resource with a required expires_at, as a token is: the pass keeps a row of it until that instant.
type ExpiringTally struct{ Schema }

func (ExpiringTally) Private() bool   { return true }
func (ExpiringTally) Plural() string  { return "tally" }
func (ExpiringTally) Fields() []Field { return []Field{Time("expires_at")} }

func init() { rowsOf[reflect.TypeOf(ExpiringTally{})] = "[" + allowRow + "]" }

// Law: Reference.due_closure_erasable. A Private row with a required expires_at is not erased before it, though it was deleted past erase_after and
// the floor (a used refresh token stays until its end, so its replay still revokes the family); a row whose expires_at has passed is erased by the
// same pass.
func TestAPrivateRowIsKeptUntilItsExpiresAt(t *testing.T) {
	t.Parallel()
	a, _, pool := retWorld(t, []Interface{ExpiringTally{}}, map[string]string{"z0.data.erase_after@expiring_tally": day1})
	put := func(expires string) string {
		var id string
		err := pool.QueryRow(t.Context(), `INSERT INTO tally (id, version, created_at, updated_at, expires_at, deleted_at)
			VALUES (gen_random_uuid(), 1, now(), now(), now() + $1::interval, now() - interval '9 days') RETURNING id`, expires).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	ahead, ended := put("1 day"), put("-1 hour")
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "tally", ahead) != 1 {
		t.Errorf("a row whose expires_at is ahead was erased: %s", log.String())
	}
	if rowCount(t, pool, "tally", ended) != 0 {
		t.Errorf("a row whose expires_at has passed stayed: %s", log.String())
	}
	execSQL(t, pool, `UPDATE tally SET expires_at = now() - interval '1 minute' WHERE id = $1`, ahead)
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "tally", ahead) != 0 {
		t.Errorf("the row stayed after its expires_at: %s", log.String())
	}
}
