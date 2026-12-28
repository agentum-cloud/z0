// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	decide "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- batch_dry_run ----

// Dryling refuses every delete (its rows are noDeleteRows): a dry run of a batch that deletes it is refused like the real one.
type Dryling struct{ Schema }

func (Dryling) Fields() []Field { return []Field{String("name").MaxLen(20).Default("")} }

// A dry run answers what the batch would: the Writer's lines are made inside it and the move answers the record as it left; the
// rule, the hook and the unique-free checks answer as they do for a real batch; and no record, no line is there after it.
func TestADryRunBatchAnswersAndKeepsNothing(t *testing.T) {
	t.Parallel()
	url := writerServer(t, Voucher{}, VoucherLine{}) // a resource with a rule closes the others, so the rule has a server of its own
	const id = "44444444-4444-4444-8444-444444444444"
	batch := func(dry bool, memo, extra string) (int, string) {
		c, _, b := saleCall(t, "POST", url+"/batch", "", `{"dry_run":`+map[bool]string{true: "true", false: "false"}[dry]+`,"operations":[
					{"resource":"vouchers","op":"create","body":{"id":"`+id+`","memo":"`+memo+`"}},
					{"resource":"vouchers","op":"submit","id":"`+id+`","if_match":1}`+extra+`]}`)
		return c, b
	}
	if c, b := batch(true, "m", ""); c != 200 || !strings.Contains(b, `"dry_run":true`) || !strings.Contains(b, `"status":"submitted"`) {
		t.Fatalf("dry run: %d %s, want 200 and the submitted voucher", c, b)
	}
	if c, _, b := saleCall(t, "GET", url+"/vouchers/"+id, "", ""); c != 404 {
		t.Errorf("the voucher of a dry run: %d %s, want 404", c, b)
	}
	if _, _, b := saleCall(t, "GET", url+"/voucher_lines", "", ""); strings.Contains(b, `"side"`) {
		t.Errorf("the Writer's lines of a dry run were kept: %s", b)
	}
	if c, b := batch(true, "bad", ""); c != 422 || !strings.Contains(b, "hook_refused") {
		t.Errorf("a hook refusal in a dry run: %d %s, want 422 hook_refused", c, b)
	}
	dl := `,{"resource":"drylings","op":"delete","id":"` + id + `","if_match":1}`
	if c, b := saleCall2(t, writerServer(t, Dryling{}), dl); c != 403 {
		t.Errorf("a rule refusal in a dry run: %d %s, want 403", c, b)
	}
	if c, b := batch(false, "m", ""); c != 200 || strings.Contains(b, "dry_run") { // the same body, now for real, with its own ids
		t.Fatalf("the real batch after the dry runs: %d %s", c, b)
	}
	if _, _, b := saleCall(t, "GET", url+"/voucher_lines", "", ""); strings.Count(b, `"side"`) != 2 {
		t.Errorf("the real batch made lines %s, want 2", b)
	}
}

// A rule refusal covers a delete of a record that exists: the dry run answers the 403 and the record is still there.
func TestADryRunDeleteOfARecordThatExistsIsRefused(t *testing.T) {
	t.Parallel()
	url := writerServer(t, Dryling{})
	const id = "55555555-5555-4555-8555-555555555555"
	if c, _, b := saleCall(t, "POST", url+"/drylings", "", `{"id":"`+id+`","name":"kept"}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	c, _, b := saleCall(t, "POST", url+"/batch", "", `{"dry_run":true,"operations":[{"resource":"drylings","op":"delete","id":"`+id+`","if_match":1}]}`)
	if c != 403 {
		t.Errorf("a dry run of a refused delete: %d %s, want 403", c, b)
	}
	if c, _, b := saleCall(t, "GET", url+"/drylings/"+id, "", ""); c != 200 || !strings.Contains(b, "kept") {
		t.Errorf("the record after the dry run: %d %s, want it there", c, b)
	}
}

// The example of docs/schema.md is the answer the server gives (its timestamps fixed), so the document shows what happens.
func TestTheDryRunExampleOfTheDocIsTheAnswer(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Order{}}))
	after(t, ts.Close)
	req := `{"dry_run":true,"operations":[{"resource":"orders","op":"create","body":{"id":"44444444-4444-4444-8444-444444444444","number":"A-1"}}]}`
	res, err := http.Post(ts.URL+"/batch", "application/json", strings.NewReader(req))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	got := string(b)
	if res.Header.Get("Idempotent-Replayed") != "" {
		t.Error("a dry run is never a replay, yet it answers Idempotent-Replayed")
	}
	got = regexp.MustCompile(`"(created|updated)_at":"[^"]*"`).ReplaceAllString(got, `"${1}_at":"2026-12-02T10:00:00Z"`)
	doc, err := os.ReadFile("docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{req, strings.TrimSpace(got)} {
		if !strings.Contains(string(doc), "\n"+want+"\n") {
			t.Errorf("docs/schema.md has no line that is\n%s", want)
		}
	}
}

// saleCall2 dry-runs a delete of a resource that has a rule that refuses it, after a create of the same.
func saleCall2(t *testing.T, url, del string) (int, string) {
	t.Helper()
	const id = "44444444-4444-4444-8444-444444444444"
	c, _, b := saleCall(t, "POST", url+"/batch", "", `{"dry_run":true,"operations":[
		{"resource":"drylings","op":"create","body":{"id":"`+id+`","name":"x"}}`+del+`]}`)
	return c, b
}

// PostgreSQL never rolls a sequence back, so a dry run leaves a gap in a numbering a trigger draws from a sequence: the real create after a dry run gets the second number.
func TestADryRunLeavesAGapInASequenceNumberingOnPostgreSQL(t *testing.T) {
	t.Parallel()
	url := saleServer(t, true)
	_, _, b := saleCall(t, "POST", url+"/batch", "", `{"dry_run":true,"operations":[{"resource":"sales","op":"create","body":{"customer":"Ann","qty":1}}]}`)
	if !strings.Contains(b, `"number":"SO-00001"`) {
		t.Fatalf("the dry run: %s, want the first number", b)
	}
	if c, _, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":1}`); c != 201 || !strings.Contains(b, `"number":"SO-00002"`) {
		t.Errorf("the real create after a dry run: %d %s, want the second number (a gap)", c, b)
	}
}

// OpenAPI says the batch takes dry_run (a boolean that is false unless sent) and still needs at least one operation.
func TestTheOpenAPIOfTheBatchHasDryRun(t *testing.T) {
	t.Parallel()
	w := call(handlerFor(t, []Interface{Order{}}), "GET", "/openapi.json", "")
	var doc struct {
		Paths struct {
			Batch struct {
				Post struct {
					RequestBody struct {
						Content map[string]struct {
							Schema struct{ Properties map[string]map[string]any }
						}
					}
				}
			} `json:"/batch"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	props := doc.Paths.Batch.Post.RequestBody.Content["application/json"].Schema.Properties
	if props["dry_run"]["type"] != "boolean" || props["dry_run"]["default"] != false || props["operations"]["minItems"] != float64(1) {
		t.Errorf("the batch request is %v, want dry_run boolean default false and operations minItems 1", props)
	}
}

// run of the batch control passes dry_run through: the record is answered and not kept.
func TestMCPRunsADryRunBatch(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Order{}}))
	after(t, ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	ops := []any{map[string]any{"resource": "orders", "op": "create", "body": map[string]any{"number": "DRY1"}}}
	text, isErr := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"dry_run": true, "operations": ops}})
	if isErr || !strings.Contains(text, `dry_run`) || !strings.Contains(text, `DRY1`) {
		t.Fatalf("dry run: %v %s", isErr, text)
	}
	if c, b := send(t, "GET", ts.URL+"/orders", "", ""); c != 200 || strings.Contains(b, "DRY1") {
		t.Errorf("the list after a dry run: %d %s, want no DRY1", c, b)
	}
}

func init() { rowsOf[reflect.TypeOf(Held{})] = "[" + allowRow + "]" }

// A dry run has no commit, so what PostgreSQL checks only there is not seen: two records that clash on a Deferred() tuple.
func TestADryRunDoesNotSeeWhatTheCommitChecks(t *testing.T) {
	t.Parallel()
	url := writerServer(t, Held{})
	batch := func(dry string) (int, string) {
		c, _, b := saleCall(t, "POST", url+"/batch", "", `{"dry_run":`+dry+`,"operations":[
			{"resource":"helds","op":"create","body":{"seat":"a","kind":"k"}},
			{"resource":"helds","op":"create","body":{"seat":"b","kind":"k"}}]}`)
		return c, b
	}
	if c, b := batch("true"); c != 200 {
		t.Errorf("the dry run: %d %s, want 200", c, b)
	}
	if c, b := batch("false"); c != 409 || !strings.Contains(b, "unique_conflict") {
		t.Errorf("the real batch: %d %s, want 409 unique_conflict", c, b)
	}
}

// ---- body ----

var testBody = Body{String("name").MaxLen(5).MinLen(2), Int("n").Min(1).Max(9).Optional(), Enum("kind").Values("a", "b").Default("a"), String("code").Pattern(`[a-z]+`).Optional()}

// readBody makes the request a Body.Read of the route sees.
func readBody(body, contentType string) (*httptest.ResponseRecorder, map[string]any, bool) {
	req := httptest.NewRequest("POST", "/x", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	rec, ok := testBody.Read(w, req)
	return w, rec, ok
}

func TestBodyRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body, ct string
		code     int
	}{
		"ok":                 {`{"name":"abc","n":3,"kind":"b","code":"xy"}`, "application/json", 200},
		"415":                {`{"name":"abc"}`, "text/plain", 415},
		"no type":            {`{"name":"abc"}`, "", 415},
		"member twice":       {`{"name":"abc","name":"abd"}`, "application/json", 400},
		"case variant":       {`{"Name":"abc"}`, "application/json", 400},
		"trailing data":      {`{"name":"abc"} {}`, "application/json", 400},
		"unknown":            {`{"name":"abc","other":1}`, "application/json", 400},
		"missing":            {`{"n":2}`, "application/json", 400},
		"too long":           {`{"name":"abcdef"}`, "application/json", 400},
		"pattern":            {`{"name":"abc","code":"X1"}`, "application/json", 400},
		"not an object":      {`[1]`, "application/json", 400},
		"413":                {`{"name":"abc","pad":"` + strings.Repeat("x", 1<<16) + `"}`, "application/json", 413},
		"413 by white space": {`{"name":"abc"}` + strings.Repeat(" ", 1<<16), "application/json", 413}, // past the cap is past the cap
		"truncated":          {`{"name":"abc"`, "application/json", 400},                               // under the cap and malformed: 400, not 413
	} {
		w, rec, ok := readBody(c.body, c.ct)
		if c.code == 200 {
			if !ok || rec["name"] != "abc" || rec["code"] != "xy" || w.Code != 200 {
				t.Errorf("%s: ok %v rec %v code %d", name, ok, rec, w.Code)
			}
			continue
		}
		if ok || w.Code != c.code {
			t.Errorf("%s: ok %v, status %d, want %d: %s", name, ok, w.Code, c.code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" { // the refusal describes what was sent: never kept by a cache
			t.Errorf("%s: Cache-Control %q, want no-store", name, cc)
		}
		if strings.Contains(w.Body.String(), "X1") || strings.Contains(w.Body.String(), "xxxxxxxx") {
			t.Errorf("%s: the answer echoes a value: %s", name, w.Body.String())
		}
	}
}

// The cap is twelve bytes for each character of a text field (rg3c-7): a name of MaxLen astral characters, each sent as a JSON escape pair
// (`😀`, twelve bytes), is read, and a body one byte over the cap is 413 wherever the excess lies; the slack beside the fields (4 KiB)
// is too small to hide a cap of one byte a character at this MaxLen.
func TestABodyCapIsTwelveBytesACharacter(t *testing.T) {
	t.Parallel()
	const maxLen = 10000
	b := Body{String("name").MaxLen(maxLen)}
	limit := 4<<10 + len("name") + 16 + 12*maxLen // 4 KiB, then the field's name and punctuation and twelve bytes a character
	astral := `{"name":"` + strings.Repeat(`😀`, maxLen) + `"}`
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"MaxLen astral characters":      {astral, 200},
		"at the cap":                    {astral + strings.Repeat(" ", limit-len(astral)), 200},
		"one byte over, by white space": {astral + strings.Repeat(" ", limit-len(astral)+1), 413},
	} {
		req := httptest.NewRequest("POST", "/x", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rec, ok := b.Read(w, req)
		if w.Code != c.code || ok != (c.code == 200) || c.code == 200 && len([]rune(rec["name"].(string))) != maxLen {
			t.Errorf("%s (%d bytes, cap %d): ok %v, status %d, want %d", name, len(c.body), limit, ok, w.Code, c.code)
		}
	}
}

// TestSchemaAgreesWithCheck: for each modifier at bound-1, bound and bound+1, and for the enum, the pattern, a missing and an extra member,
// the schema (validated by jsonschema-go) and Check accept the same objects.
func TestSchemaAgreesWithCheck(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(testBody.Schema())
	if err != nil {
		t.Fatal(err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("the schema does not resolve: %v\n%s", err, raw)
	}
	for _, body := range []string{
		`{"name":"a"}`, `{"name":"ab"}`, `{"name":"abc"}`, `{"name":"abcde"}`, `{"name":"abcdef"}`,
		`{"name":"abc","n":0}`, `{"name":"abc","n":1}`, `{"name":"abc","n":2}`, `{"name":"abc","n":8}`, `{"name":"abc","n":9}`, `{"name":"abc","n":10}`,
		`{"name":"abc","kind":"a"}`, `{"name":"abc","kind":"b"}`, `{"name":"abc","kind":"c"}`, `{"name":"abc","kind":null}`,
		`{"name":"abc","code":"abc"}`, `{"name":"abc","code":"ab1"}`, `{"name":"abc","code":"1ab"}`, `{"name":"abc","code":""}`,
		`{"name":"abc","n":null}`, `{"name":"abc","code":null}`, `{"name":null}`,
		`{"n":3}`, `{}`, `{"name":"abc","extra":1}`, `{"name":1}`, `{"name":"abc","n":"3"}`, `{"name":"abc","n":1.5}`,
	} {
		var plain map[string]any
		if err := json.Unmarshal([]byte(body), &plain); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(body)))
		dec.UseNumber()
		var numbered map[string]any
		if err := dec.Decode(&numbered); err != nil {
			t.Fatal(err)
		}
		bySchema, byCheck := resolved.Validate(plain) == nil, testBody.Check(numbered) == nil
		if bySchema != byCheck {
			t.Errorf("%s: the schema says %v, Check says %v", body, bySchema, byCheck)
		}
	}
}

// A body holds no field z0 or the database makes (rg3a-7), and a Pattern that only compiles once anchored is refused (rg3a-6).
func TestABodyRefusesWhatItCannotCheck(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		b    Body
		want string
	}{
		"digest":    {Body{String("k").Digest("zk_")}, "made by z0 or the database"},
		"hint":      {Body{String("k").Digest("zk_"), String("h").HintOf("k", 4)}, "made by z0 or the database"},
		"generated": {Body{String("g").MaxLen(5).Generated()}, "made by z0 or the database"},
		"breakout":  {Body{String("p").MaxLen(20).Pattern(`[a-z]+)|(.*`)}, "not an RE2 expression"},
	} {
		if got := strings.Join(c.b.faults(), "; "); !strings.Contains(got, c.want) {
			t.Errorf("%s: faults %q, want %q", name, got, c.want)
		}
	}
}

// ---- body_list ----

// A CodeHolder declares a list of strings in a stored resource, which the start refuses; a CodeSheet declares it in an unstored one.
type CodeHolder struct{ Schema }

func (CodeHolder) Fields() []Field { return []Field{Strings("codes")} }

type CodeSheet struct{ Schema }

func (CodeSheet) Fields() []Field { return []Field{Strings("codes")} }
func (CodeSheet) Unstored() bool  { return true }

// A list of strings is for the Answer of a route (the recovery codes of a confirmed factor): its schema is an array of strings, a route
// that puts one in its Body is refused by the start, naming why (a request list has no size bound), and a stored resource has none.
func TestAStringsFieldIsAnAnswerOnly(t *testing.T) {
	t.Parallel()
	answer := Body{Strings("recovery_codes")}
	props, _ := answer.Schema()["properties"].(map[string]any)
	member, _ := props["recovery_codes"].(map[string]any)
	items, _ := member["items"].(map[string]any)
	if member["type"] != "array" || items["type"] != "string" {
		t.Errorf("the schema of the list is %v, want an array of strings", member)
	}
	if err := answer.Check(map[string]any{"recovery_codes": []any{"a", "b"}}); err != nil {
		t.Errorf("a list of texts: %v", err)
	}
	for name, v := range map[string]any{"a text": "a", "a number in it": []any{1}, "an object": map[string]any{}} {
		if err := answer.Check(map[string]any{"recovery_codes": v}); err == nil {
			t.Errorf("%s was taken as a list of texts", name)
		}
	}
	ok := text("x")
	route := func(b, a Body) Route {
		return Route{Method: "POST", Path: "/codes", ID: "codes", Public: true, Body: b, Answer: a, Handler: ok}
	}
	err := checkOf(routedPlugin(route(Body{Strings("codes")}, nil)))
	if err == nil || !strings.Contains(err.Error(), "a request list has no size bound") || !strings.Contains(err.Error(), "for an Answer only") || exitCode(err) != 2 {
		t.Errorf("a Strings field in a Body: %v (exit %d), want a setup error that names the bound", err, exitCode(err))
	}
	if err := checkOf(routedPlugin(route(Body{String("who").MaxLen(5)}, answer))); err != nil {
		t.Errorf("a Strings field in an Answer: %v", err)
	}
	if _, err := resources([]Interface{CodeHolder{}}); err == nil || !strings.Contains(err.Error(), "for a route's Answer") {
		t.Errorf("a Strings field of a stored resource: %v, want it refused", err)
	}
	if _, err := resources([]Interface{CodeSheet{}}); err != nil {
		t.Errorf("a Strings field of an unstored resource: %v", err)
	}
}

// Pick keeps the members a Body declares: Check of the whole refuses the others, which a form reader (RFC 6749 §3.2) ignores.
func TestBodyPick(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"name": "abc", "kind": "b", "client_id": "x", "grant_type": "y"}
	got := testBody.Pick(rec)
	if want := map[string]any{"name": "abc", "kind": "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Pick = %v, want %v", got, want)
	}
	if len(rec) != 4 {
		t.Errorf("Pick changed rec: %v", rec)
	}
	if testBody.Check(rec) == nil || testBody.Check(got) != nil {
		t.Errorf("Check of the whole = %v, of the pick = %v: want the first refused and the second kept", testBody.Check(rec), testBody.Check(got))
	}
	if got := testBody.Pick(nil); len(got) != 0 {
		t.Errorf("Pick of nil = %v, want nothing", got)
	}
	if got := (Body{nil, String("a")}).Pick(map[string]any{"a": "1", "b": "2"}); !reflect.DeepEqual(got, map[string]any{"a": "1"}) {
		t.Errorf("Pick with a nil field = %v", got)
	}
}

// ---- serializable ----

func serializablePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	return pool
}

// Serializable is the retry rule of core's own writes (internal/postgres, Run), for a module that writes with its own SQL.
func TestSerializableKeepsTheStoreRules(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := context.Background()
	failWith := func(code string, succeedOn int, opts ...TxOption) (runs int, err error) {
		err = Serializable(ctx, pool, func(pgx.Tx) error {
			if runs++; runs == succeedOn {
				return nil
			}
			return &pgconn.PgError{Code: code}
		}, opts...)
		return runs, err
	}
	for _, c := range []struct {
		code      string
		succeedOn int
		wantRuns  int
		wantErr   bool
	}{
		{"40001", 3, 3, false}, // fails twice, then goes through
		{"40P01", 2, 2, false}, // a deadlock is run again too
		{"23505", 2, 2, false}, // a unique violation once
		{"23P01", 2, 2, false},
		{"23505", 0, 2, true}, // a second violation is the answer: PostgreSQL's own error
		{"23P01", 0, 2, true},
		{"22021", 2, 1, true}, // any other error is final
	} {
		runs, err := failWith(c.code, c.succeedOn, RetryFor(time.Minute))
		if runs != c.wantRuns || (err != nil) != c.wantErr {
			t.Errorf("%s succeeding on run %d: %d runs, err %v; want %d runs, error %v", c.code, c.succeedOn, runs, err, c.wantRuns, c.wantErr)
		}
		var pe *pgconn.PgError
		if c.wantErr && (!errors.As(err, &pe) || pe.Code != c.code || errors.Is(err, ErrContention)) {
			t.Errorf("%s: %v is not PostgreSQL's own error", c.code, err)
		}
	}

	// more than ten runs, as long as the budget lasts; a transaction that never serializes ends in ErrContention with PostgreSQL's error inside
	if runs, err := failWith("40001", 26, RetryFor(time.Minute)); err != nil || runs != 26 {
		t.Errorf("%d runs, err %v; want 26 runs and no error", runs, err)
	}
	// The loop gives up only when its next pause (at most 64 ms: 1 to 64 ms once six runs failed) would end at or after the deadline, which is
	// at least start+budget, so it cannot stop before budget-64ms. An upper bound would measure the machine, not the loop.
	const budget, longestPause = 400 * time.Millisecond, 64 * time.Millisecond
	runs := 0
	start := time.Now()
	err := Serializable(ctx, pool, func(pgx.Tx) error { runs++; return &pgconn.PgError{Code: "40001"} }, RetryFor(budget))
	var pe *pgconn.PgError
	if !errors.Is(err, ErrContention) || !errors.As(err, &pe) || pe.Code != "40001" || time.Since(start) < budget-longestPause || runs < 2 {
		t.Errorf("a budget of %v: %d runs after %v, err %v; want ErrContention after at least %v", budget, runs, time.Since(start), err, budget-longestPause)
	}

	// the deadline of the request cuts the budget, put inside the transaction so the answer does not depend on timing
	runs = 0
	dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err = Serializable(dctx, pool, func(pgx.Tx) error {
		if runs++; runs == 3 {
			<-dctx.Done()
		}
		return &pgconn.PgError{Code: "40001"}
	}, RetryFor(time.Minute))
	if !errors.Is(err, ErrContention) || errors.Is(err, context.DeadlineExceeded) || runs != 3 {
		t.Errorf("at the deadline: %d runs, err %v; want 3 runs and ErrContention", runs, err)
	}

	// PostgreSQL reports a deadlock only after deadlock_timeout (1 s): one that takes 2.2 s (it is the FIRST run that is slow, so a machine that
	// is late only makes it later) outlasts the default 2 s, not RetryFor(15s)
	deadlockWait := 2200 * time.Millisecond
	slow := func(runs *int) func(pgx.Tx) error {
		return func(pgx.Tx) error {
			if *runs++; *runs == 1 {
				time.Sleep(deadlockWait) // it stands for the deadlock_timeout of PostgreSQL (1 s) that an attempt takes before it reports 40P01: the retry budget is wall-clock time
				return &pgconn.PgError{Code: "40P01"}
			}
			return nil
		}
	}
	runs = 0
	if err := Serializable(ctx, pool, slow(&runs)); !errors.Is(err, ErrContention) || !errors.Is(err, model.ErrTimeout) || runs != 1 { // the first run outlasted the budget: a timeout too
		t.Errorf("the default budget: %d runs, err %v; want 1 run, ErrContention and ErrTimeout", runs, err)
	}
	runs = 0
	if err := Serializable(ctx, pool, slow(&runs), RetryFor(15*time.Second)); err != nil || runs != 2 {
		t.Errorf("RetryFor(15s): %d runs, err %v; want 2 runs and no error", runs, err)
	}
}

// failing makes the function name(), which raises 40001 in its first n calls (a sequence counts them: a rollback does not reset it, setval does).
func failing(t *testing.T, pool *pgxpool.Pool, name string, n int) {
	t.Helper()
	for _, s := range []string{
		"CREATE SEQUENCE " + name + "_calls",
		fmt.Sprintf(`CREATE FUNCTION %s() RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
		  IF nextval('%s_calls') <= %d THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN true; END $$`, name, name, n),
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
}

// An attempt is judged by PostgreSQL's latest error that is not 25P02 (the first, when no savepoint recovered from one), whatever fn did with it.
func TestTheLatestErrorDecidesTheAttempt(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := context.Background()
	failing(t, pool, "once", 1)
	failing(t, pool, "twice", 2)
	if _, err := pool.Exec(ctx, `CREATE TABLE kept (x int)`); err != nil {
		t.Fatal(err)
	}
	raise := func(code string) string {
		return `DO $$ BEGIN RAISE EXCEPTION 'x' USING ERRCODE = '` + code + `'; END $$`
	}
	mine := errors.New("mine")
	for _, c := range []struct {
		name string
		fn   func(tx pgx.Tx, run int) error
		runs int    // the runs the answer took
		code string // the SQLSTATE of the PgError the answer carries; "" when none
		own  bool   // the answer is mine
		rows int    // the rows of kept at the end
	}{
		{"a swallowed 40001, then a 25P02 returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, "SELECT once()")
			_, err := tx.Exec(ctx, "SELECT 1")
			return err
		}, 2, "", false, 0},
		{"b a swallowed 23514, nil returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, raise("23514"))
			return nil
		}, 1, "23514", false, 0},
		{"c a swallowed 40001, an own error returned", func(tx pgx.Tx, run int) error {
			_, _ = tx.Exec(ctx, "SELECT once()")
			if run == 1 {
				return mine
			}
			return nil
		}, 2, "", false, 0},
		{"c1 a 40001 swallowed through QueryRow and Scan, nil returned", func(tx pgx.Tx, _ int) error {
			var b bool
			_ = tx.QueryRow(ctx, "SELECT once()").Scan(&b)
			return nil
		}, 2, "", false, 0},
		{"c2 a 40001 swallowed through rows Close alone, nil returned", func(tx pgx.Tx, _ int) error {
			rows, _ := tx.Query(ctx, "SELECT once()")
			rows.Close()
			return nil
		}, 2, "", false, 0},
		{"c3 a 40001 swallowed through rows Next to the end, no Close, nil returned", func(tx pgx.Tx, _ int) error {
			rows, _ := tx.Query(ctx, "SELECT once() FROM generate_series(1, 2)")
			for rows.Next() {
			}
			return nil
		}, 2, "", false, 0},
		{"d a swallowed 22012, an own error returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, "SELECT 1/0")
			return mine
		}, 1, "", true, 0},
		{"d' a swallowed 23505 that fn maps to its own error", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, raise("23505"))
			return mine
		}, 1, "", true, 0},
		{"a 40001 a savepoint recovered from is not a retry: the attempt committed", func(tx pgx.Tx, _ int) error {
			for _, s := range []string{"SAVEPOINT s", "SELECT once()", "ROLLBACK TO SAVEPOINT s", "INSERT INTO kept VALUES (1)"} {
				_, _ = tx.Exec(ctx, s)
			}
			return nil
		}, 1, "", false, 1},
		{"the latest error decides: a recovered 23505, then a 40001 that fires twice", func(tx pgx.Tx, _ int) error {
			for _, s := range []string{"SAVEPOINT s", raise("23505"), "ROLLBACK TO SAVEPOINT s", "SELECT twice()"} {
				_, _ = tx.Exec(ctx, s)
			}
			return nil
		}, 3, "", false, 0},
	} {
		for _, s := range []string{"SELECT setval('once_calls', 1, false)", "SELECT setval('twice_calls', 1, false)", "DELETE FROM kept"} {
			if _, err := pool.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		runs := 0
		err := Serializable(ctx, pool, func(tx pgx.Tx) error { runs++; return c.fn(tx, runs) })
		var pe *pgconn.PgError
		gotCode := ""
		if errors.As(err, &pe) {
			gotCode = pe.Code
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM kept`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if runs != c.runs || gotCode != c.code || errors.Is(err, mine) != c.own || (err == nil) != (c.code == "" && !c.own) || rows != c.rows {
			t.Errorf("%s: %d runs, answer %v, %d rows; want %d runs, code %q, own %v, %d rows", c.name, runs, err, rows, c.runs, c.code, c.own, c.rows)
		}
	}
}

// A COMMIT whose answer was lost may have written: it is ErrOutcomeUnknown and fn is never run again.
func TestSerializableLostCommitIsOutcomeUnknownOfZ0(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	runs := 0
	err := Serializable(ctx, pool, func(tx pgx.Tx) error {
		runs++
		var pid int
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
			return err
		}
		for { // the signal is asynchronous: wait until the backend is gone
			var n int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if !errors.Is(err, ErrOutcomeUnknown) || errors.Is(err, ErrContention) || runs != 1 {
		t.Fatalf("a backend killed before COMMIT: %v after %d runs, want ErrOutcomeUnknown and one run", err, runs)
	}
}

// ReadOnlyTx is one snapshot that cannot write; ReadCommittedTx is READ COMMITTED, a deadlock run again; the default is SERIALIZABLE; each carries
// the actor of the context as z0.actor.
func TestSerializableLevelsAndActor(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := WithActor(context.Background(), "user-7")
	state := func(opts ...TxOption) (level, readOnly, actor string) {
		t.Helper()
		err := Serializable(ctx, pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), coalesce(current_setting('z0.actor', true), '')`).Scan(&level, &readOnly, &actor)
		}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return level, readOnly, actor
	}
	if l, ro, a := state(); l != "serializable" || ro != "off" || a != "user-7" {
		t.Errorf("a write: %s %s actor %q", l, ro, a)
	}
	if l, ro, a := state(ReadOnlyTx()); l != "repeatable read" || ro != "on" || a != "user-7" {
		t.Errorf("a read: %s %s actor %q", l, ro, a)
	}
	if l, ro, a := state(ReadCommittedTx()); l != "read committed" || ro != "off" || a != "user-7" {
		t.Errorf("a write that reads nothing it decides by: %s %s actor %q", l, ro, a)
	}
	// a deadlock at READ COMMITTED (a deferred trigger locks a second row at COMMIT) is run again, as at SERIALIZABLE
	runs := 0
	if err := Serializable(ctx, pool, func(pgx.Tx) error {
		if runs++; runs == 1 {
			return &pgconn.PgError{Code: "40P01"}
		}
		return nil
	}, ReadCommittedTx()); err != nil || runs != 2 {
		t.Errorf("a deadlock at READ COMMITTED: %v after %d runs, want nil after 2", err, runs)
	}
	err := Serializable(ctx, pool, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `CREATE TABLE zz (x int)`)
		return e
	}, ReadOnlyTx())
	if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "25006" {
		t.Errorf("a write in a read: %v, want 25006", err)
	}
	// no actor in the context, none in the transaction (a pooled connection that held one reads '', never the old value)
	if err := Serializable(context.Background(), pool, func(tx pgx.Tx) error {
		var a string
		if err := tx.QueryRow(ctx, `SELECT coalesce(current_setting('z0.actor', true), '')`).Scan(&a); err != nil || a != "" {
			t.Errorf("no actor: %q %v", a, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// ---- writable ----

// Wslip is the resource of the tests of the `writable` member of the patch control.
type Wslip struct{ Schema }

func (Wslip) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default(""), Int("amount"), Int("rank").Default(0).Filter(), String("memo").MaxLen(20).Optional()}
}

// wRow is a row of the table of wslips: on these actions (a JSON list), with the conditions conds, giving fields (a JSON list, "" for none listed).
func wRow(key, effect, actions, fields string, conds ...string) string {
	all := append([]string{`{"field":"$request.action","in":` + actions + `}`}, conds...)
	then := `"effect":"` + effect + `"`
	if fields != "" {
		then += `,"fields":` + fields
	}
	return `{"key":"` + key + `","when":{"all":[` + strings.Join(all, ",") + `]},"then":{` + then + `}}`
}

const (
	wCreate = `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
	patchA  = `["patch"]`
	readA   = `["get","list"]`
	wTable  = `[{"name":"wslips","resource":"wslip","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + wCreate + `,`
	wBody = `{"title":"t","note":"n","amount":50,"rank":1}`
)

// wSeed is the seed of a table of wslips of rows (and the row that lets everyone create).
func wSeed(rows ...string) Option {
	return FixtureTables([]byte(wTable + strings.Join(rows, ",") + `]}}]`))
}

// wApp serves wslips under the rows.
func wApp(t *testing.T, mk appMaker, rows ...string) *httptest.Server {
	t.Helper()
	_, ts := mk(t, []Interface{Wslip{}}, wSeed(rows...))
	return ts
}

func newWslip(t *testing.T, ts *httptest.Server, body string, hdr ...string) string {
	t.Helper()
	code, _, out := hdo(t, "POST", ts.URL+"/wslips", body, hdr...)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
		t.Fatalf("create: %d %s", code, out)
	}
	return rec.ID
}

// patchOf is the patch control of the wslip as the document draws it: present says the control is offered, writable says its member is
// there, and names are its fields.
func patchOf(t *testing.T, ts *httptest.Server, id string, hdr ...string) (present, writable bool, names []string) {
	t.Helper()
	code, _, out := hdo(t, "GET", ts.URL+"/wslips/"+id, "", append([]string{"Accept", "application/vnd.z0+json"}, hdr...)...)
	if code != 200 {
		t.Fatalf("get: %d %s", code, out)
	}
	return patchControl(t, out)
}

// patchControl is patchOf of a document: the answer of a get, or of a write that asked for the hypermedia type.
func patchControl(t *testing.T, out string) (present, writable bool, names []string) {
	t.Helper()
	var d struct {
		Controls map[string]map[string]json.RawMessage `json:"_controls"`
	}
	if json.Unmarshal([]byte(out), &d) != nil {
		t.Fatalf("not a document: %s", out)
	}
	c, present := d.Controls["patch"]
	raw, writable := c["writable"]
	if writable && (string(raw) == "null" || json.Unmarshal(raw, &names) != nil || names == nil) {
		t.Fatalf("the member is not a list: %s", out)
	}
	return present, writable, names
}

func wantWritable(t *testing.T, ts *httptest.Server, id string, want ...string) {
	t.Helper()
	present, writable, names := patchOf(t, ts, id)
	if !present || !writable || !slices.Equal(names, want) {
		t.Errorf("patch offered %v, writable member %v %v, want %v", present, writable, names, want)
	}
}

func wantNoMember(t *testing.T, ts *httptest.Server, id string) {
	t.Helper()
	if present, writable, names := patchOf(t, ts, id); !present || writable {
		t.Errorf("patch offered %v, writable member %v %v, want the control with no member", present, writable, names)
	}
}

type wPatch struct {
	id, body string
	code     int
	row      string // the key the refusal names; "" for none
}

func wantPatches(t *testing.T, ts *httptest.Server, cs ...wPatch) {
	t.Helper()
	for _, c := range cs {
		_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+c.id, "")
		code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+c.id, c.body, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
		if code != c.code || !strings.Contains(out, c.row) {
			t.Errorf("patch %s: %d %s, want %d %q", c.body, code, out, c.code, c.row)
		}
	}
}

// The member grants nothing: the patch is judged anew. Listed amount, a deny row on the amount the write leaves refuses it (403 with the
// row), a row on $new against $old refuses a raise; a field the member does not list (given by the patch rows, hidden by the get) passes.
func TestWritableHintOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, deny := range []struct{ key, cond, refused string }{
			{"cap", `{"field":"amount","gt":100}`, `{"amount":200}`},
			{"no-raise", `{"field":"$new.amount","gt":{"ref":"$old.amount"}}`, `{"amount":60}`},
		} {
			ts := wApp(t, mk,
				wRow("read", "allow", readA, `["title","amount","rank"]`),
				wRow("edit", "allow", patchA, `["title","amount","note"]`),
				wRow(deny.key, "deny", patchA, "", deny.cond))
			id := newWslip(t, ts, wBody)
			wantWritable(t, ts, id, "title", "amount")
			wantPatches(t, ts, wPatch{id, deny.refused, 403, deny.key}, wPatch{id, `{"amount":40}`, 200, ""}, wPatch{id, `{"note":"hidden"}`, 200, ""})
		}
	})
}

// The list is the union of the fields of the TRUE allow rows of the patch: a row that is false on the record, and one that cannot be
// judged, give nothing (and the unjudgeable one never frees). A shown field outside the list is refused by the default.
func TestWritableCovers(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		ts := wApp(t, mk,
			wRow("read", "allow", readA, ""),
			wRow("edit", "allow", patchA, `["title","amount"]`),
			wRow("edit-rank", "allow", patchA, `["rank"]`, `{"field":"note","eq":"x"}`),
			wRow("edit-memo", "allow", patchA, "", `{"field":"memo","eq":"x"}`))
		plain, ranked := newWslip(t, ts, wBody), newWslip(t, ts, `{"title":"t","note":"x","amount":50}`)
		wantWritable(t, ts, plain, "title", "amount")
		wantWritable(t, ts, ranked, "title", "amount", "rank")
		wantPatches(t, ts, wPatch{plain, `{"title":"u","amount":5}`, 200, ""}, wPatch{plain, `{"rank":3}`, 403, "default"},
			wPatch{plain, `{"note":"z"}`, 403, "default"}, wPatch{ranked, `{"rank":3}`, 200, ""}, wPatch{ranked, `{"note":"z"}`, 403, "default"})
	})
}

// A field the get hides is never listed, even one the patch rows give; a get that shows everything leaves the patch's list as it is.
func TestWritableMasked(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		hidden := wApp(t, mk, wRow("read", "allow", readA, `["title","amount","rank"]`), wRow("edit", "allow", patchA, `["title","note"]`))
		wantWritable(t, hidden, newWslip(t, hidden, wBody), "title")
		shown := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, `["title"]`))
		wantWritable(t, shown, newWslip(t, shown, wBody), "title")
	})
}

// No member when nothing limits a field: no row lists fields; a true free row beside a true limiting row, on the patch and on the get.
// One side limiting (the patch's rows, or the get's) makes the member.
func TestWritableFree(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name string
			rows []string
			want []string // nil: no member
		}{
			{"none list", []string{wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "")}, nil},
			{"free beside limiting", []string{wRow("read", "allow", readA, ""), wRow("read-t", "allow", readA, `["title"]`),
				wRow("edit", "allow", patchA, ""), wRow("edit-t", "allow", patchA, `["title"]`)}, nil},
			{"patch limits", []string{wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, `["title"]`)}, []string{"title"}},
			{"get limits", []string{wRow("read", "allow", readA, `["title","amount"]`), wRow("edit", "allow", patchA, "")}, []string{"title", "amount"}},
		} {
			ts := wApp(t, mk, c.rows...)
			id := newWslip(t, ts, wBody)
			if c.want == nil {
				wantNoMember(t, ts, id)
			} else {
				wantWritable(t, ts, id, c.want...)
			}
			if t.Failed() {
				t.Fatalf("case %q", c.name)
			}
		}
	})
}

// An absent member says "every field", so it never stands beside a mask that hides a field on this record: a get deny row on `rank gt 5`
// hides every field of a record it is true on (the record is no longer a get's), and the patch that makes it so answers a control that
// lists none; the same patch to a record the deny row leaves alone has no member.
func TestWritableAbsentBesideAMask(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		ts := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("hide", "deny", readA, "", `{"field":"rank","gt":5}`), wRow("edit", "allow", patchA, ""))
		// a patch that hides the record from its writer leaves an answer with no control: the read of the record has none, for it is a 404
		for rank, offered := range map[string]bool{"3": true, "9": false} {
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"rank":`+rank+`}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"), "Accept", "application/vnd.z0+json")
			if code != 200 {
				t.Fatalf("patch: %d %s", code, out)
			}
			present, writable, names := patchControl(t, out)
			if present != offered || writable || len(names) != 0 {
				t.Errorf("rank %s: patch offered %v, member %v %v, want it offered %v, with no member", rank, present, writable, names, offered)
			}
		}
	})
}

// Wrec has a field a patch can never change (Immutable) and one it cannot name (Generated).
type Wrec struct{ Schema }

func (Wrec) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("code").MaxLen(8).Immutable(), Int("num").Generated()}
}

// The list names only the fields a patch body may name: not an Immutable one and not a Generated one, though the rows give them and the
// get shows them; and the core refuses a patch that names them.
func TestWritableNamesOnlyWhatAPatchMayName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		table := strings.NewReplacer(`"wslips"`, `"wrecs"`, `"wslip"`, `"wrec"`).Replace(wTable)
		rows := wRow("read", "allow", readA, `["title","code","num"]`) + `,` + wRow("edit", "allow", patchA, "")
		_, ts := mk(t, []Interface{Wrec{}}, FixtureTables([]byte(table+rows+`]}}]`)))
		code, _, out := hdo(t, "POST", ts.URL+"/wrecs", `{"title":"t","code":"c"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, out)
		}
		code, h, out := hdo(t, "GET", ts.URL+"/wrecs/"+rec.ID, "", "Accept", "application/vnd.z0+json")
		if present, writable, names := patchControl(t, out); code != 200 || !present || !writable || !slices.Equal(names, []string{"title"}) {
			t.Errorf("get: %d, patch offered %v, member %v %v, want [title]", code, present, writable, names)
		}
		for _, c := range []struct{ body, code string }{{`{"code":"d"}`, "immutable"}, {`{"num":9}`, "generated"}} {
			got, _, out := hdo(t, "PATCH", ts.URL+"/wrecs/"+rec.ID, c.body, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
			if got != 400 || !strings.Contains(out, c.code) {
				t.Errorf("patch %s: %d %s, want 400 %s", c.body, got, out, c.code)
			}
		}
	})
}

// The mask a wrapper adds after the table counts too: under a table that lists no field, the row of a Redacted setting (stamped open by an
// older release) shows no value, so its patch control lists the fields but the value; the row of an open key has no member.
func TestWritableOfARedactedSetting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
		open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a", "b"}, Live: true}
		_, ts := mk(t, []Interface{HidOvr{}}, plugSettingsResource("hid_ovrs"), plugSettings(hidden, open))
		for key, want := range map[string][]string{"t.net.hosts": {"key", "status", "redacted"}, "t.net.port": nil} {
			code, _, out := hdo(t, "POST", ts.URL+"/hid_ovrs", `{"key":"`+key+`","value":"\"b\"","redacted":false}`)
			var rec struct{ ID string }
			if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
				t.Fatalf("create %s: %d %s", key, code, out)
			}
			code, _, out = hdo(t, "GET", ts.URL+"/hid_ovrs/"+rec.ID, "", "Accept", "application/vnd.z0+json")
			if code != 200 {
				t.Fatalf("get %s: %d %s", key, code, out)
			}
			present, writable, names := patchControl(t, out)
			if !present || writable != (want != nil) || !slices.Equal(names, want) {
				t.Errorf("%s: patch offered %v, member %v %v, want %v", key, present, writable, names, want)
			}
		}
	})
}

// Fail closed: a control the rule leaves out has no member; a control that stays with no verdict (a deny row no row decides, a token that
// lacks the scope of the patch: the server answers its 403 on submit) offers no field, and never the absent member that says every one.
func TestWritableFailClosed(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		none := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", `{"field":"note","eq":"other"}`))
		if present, writable, _ := patchOf(t, none, newWslip(t, none, wBody)); present || writable {
			t.Errorf("the only allow row is false: patch offered %v with a member %v", present, writable)
		}
		undecided := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, ""), wRow("deny-memo", "deny", patchA, "", `{"field":"memo","eq":"x"}`))
		// a deny row no row decides (a NULL memo): the probe has no verdict, so the control stays with the empty list (a hint, never the
		// absent member that says every field); the write itself is refused, as it was
		id := newWslip(t, undecided, wBody)
		present, writable, names := patchOf(t, undecided, id)
		if !present || !writable || len(names) != 0 {
			t.Errorf("an undecided deny row: patch offered %v with a member %v %v, want the control with writable []", present, writable, names)
		}
		wantPatches(t, undecided, wPatch{id, `{"title":"u"}`, 403, "deny-memo"})
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Scopes: []string{"wslips:read", "wslips:create"}, Audience: bothAud, CheckScopes: true}, nil
		}
		_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"),
			wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "")))
		bearer := []string{"Authorization", "Bearer a"}
		present, writable, names = patchOf(t, ts, newWslip(t, ts, wBody, bearer...), bearer...)
		if !present || !writable || len(names) != 0 {
			t.Errorf("a token without the scope: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
	})
}

// A probe with no verdict keeps the control with the empty list: a rule that fails, and a refusal a stronger login lifts (the write is the
// 401 that carries the step-up).
//
//testhygiene:serial writes Assembled, package state other tests share
func TestWritableWithNoVerdict(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		t.Cleanup(func() { decide.Assembled = nil }) // the postgres half is skipped inside wApp, before the reset below: the hook must not outlive the subtest
		// The rule fails only once the app is up: the seed's activation checks the handlers' Needs (z0_flow's among them, a patch of wslip) against
		// the table going in force, and a rule that gives no verdict there refuses the activation (as an API activation is refused); the seed of a
		// failing rule is no longer stored. Around wraps the step's allow too, so the flag keeps the rule whole until the app is up.
		var broken atomic.Bool
		decide.Assembled = func(j *decide.Judge) {
			j.Around = func(_ string, rule model.JudgeFunc) model.JudgeFunc {
				return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
					if broken.Load() && req.Op == model.OpPatch {
						return model.Deny(), errors.New("the rule failed")
					}
					return rule(ctx, rd, req)
				}
			}
		}
		failing := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, ""))
		decide.Assembled = nil
		id := newWslip(t, failing, wBody) // a create is no patch
		broken.Store(true)
		t.Cleanup(func() { broken.Store(false) })
		if present, writable, names := patchOf(t, failing, id); !present || !writable || len(names) != 0 {
			t.Errorf("a rule that fails: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Audience: bothAud, Claims: map[string]any{"amr": []string{"pwd"}}}, nil
		}
		_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"),
			wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", `{"field":"$request.amr","has":"mfa"}`)))
		bearer := []string{"Authorization", "Bearer a"}
		if present, writable, names := patchOf(t, ts, newWslip(t, ts, wBody, bearer...), bearer...); !present || !writable || len(names) != 0 {
			t.Errorf("a refusal a stronger login lifts: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
	})
}

// marked adds "anonymous": true to a row built by wRow.
func marked(row string) string { return strings.Replace(row, `,"when"`, `,"anonymous":true,"when"`, 1) }

// A visitor's list comes from the rows that admit a visitor, for the patch and the get alike: a row not marked "anonymous": true
// gives it nothing, and without such a row of the patch the control is left out.
func TestWritableOfAVisitor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		anon := `{"field":"$request.anonymous","eq":true}`
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Audience: bothAud}, nil
		}
		for _, c := range []struct {
			name string
			rows []string
			want []string // nil: no control
		}{
			{"visitor row and a signed-in row", []string{marked(wRow("read", "allow", readA, "", anon)), marked(wRow("edit", "allow", patchA, `["title"]`, anon)),
				wRow("edit-in", "allow", patchA, `["title","note"]`, `{"field":"$actor.present","eq":true}`)}, []string{"title"}},
			{"no row of the patch for a visitor", []string{marked(wRow("read", "allow", readA, "", anon)),
				wRow("edit-in", "allow", patchA, `["title","note"]`, `{"field":"$actor.present","eq":true}`)}, nil},
		} {
			_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"), WithAnonymous(), wSeed(c.rows...))
			id := newWslip(t, ts, wBody, "Authorization", "Bearer a")
			present, writable, names := patchOf(t, ts, id)
			if present != (c.want != nil) || writable != (c.want != nil) || !slices.Equal(names, c.want) {
				t.Errorf("%s: patch offered %v, member %v %v, want %v", c.name, present, writable, names, c.want)
			}
		}
	})
}

// selects counts the SELECT (and WITH) statements a pool sends: the reads of the document of a get and of the probe of its controls. A pgx tracer, so
// that the count needs no seam in the app (the memo it tests is the engine's, above the store). A statement on z0_outbox is not counted: the
// runner of the app claims once a second, a WITH of its own beside the request.
type selects struct{ n *atomic.Int64 }

func (s selects) count(sql string) {
	if q := strings.ToUpper(strings.TrimSpace(sql)); (strings.HasPrefix(q, "SELECT") || strings.HasPrefix(q, "WITH")) && !strings.Contains(q, `"Z0_OUTBOX"`) { // a path is a recursive WITH
		s.n.Add(1)
	}
}

func (s selects) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.count(d.SQL)
	return ctx
}
func (selects) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (selects) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (s selects) TraceBatchQuery(_ context.Context, _ *pgx.Conn, d pgx.TraceBatchQueryData) {
	s.count(d.SQL)
}
func (selects) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// The list costs no rule call and at most one read for each distinct condition that reads data (through the memo of the probe): with rows
// that give fields on a count of the records of the same rank (two groups of fields on the one aggregate) the get of the document reads
// once more than with rows that list none, and that read serves both.
func TestWritableReadsThroughTheMemo(t *testing.T) {
	t.Parallel()
	const inputs = `[{"name":"n","value":{"count":{"resource":"wslip","where":{"field":"rank","eq":{"ref":"$record.rank"}}}}}]`
	onPostgres(t, func(t *testing.T, _ appMaker) {
		run := func(titleFields, rankFields, amountFields string) (reads int64, names []string) {
			var n atomic.Int64
			mk := func(t *testing.T, s []Interface, o ...Option) (*App, *httptest.Server) {
				return postgresAppWith(t, func(c *pgxpool.Config) { c.ConnConfig.Tracer = selects{&n} }, s, o...)
			}
			rows := []string{wRow("read", "allow", readA, ""),
				wRow("edit", "allow", patchA, titleFields, `{"field":"title","eq":"t"}`),
				wRow("edit-n", "allow", patchA, rankFields, `{"field":"$input.n","gte":1}`),
				wRow("edit-m", "allow", patchA, amountFields, `{"field":"$input.n","gte":2}`)}
			seed := strings.Replace(wTable, `"table":{`, `"table":{"inputs":`+inputs+`,`, 1) + strings.Join(rows, ",") + `]}}]`
			_, ts := mk(t, []Interface{Wslip{}}, FixtureTables([]byte(seed)))
			id := newWslip(t, ts, wBody)
			n.Store(0)
			_, _, names = patchOf(t, ts, id)
			return n.Load(), names
		}
		without, _ := run("", "", "")
		with, names := run(`["title"]`, `["rank"]`, `["amount"]`)
		if with != without+1 || !slices.Equal(names, []string{"title", "rank"}) {
			t.Errorf("reads of a get: %d without fields, %d with (want one more); list %v, want [title rank]", without, with, names)
		}
	})
}

// A patch of a stored record under a row that reads the record sends the same SELECTs as under a row that does not: the judge no longer
// reads the record again to test it against the scope (core's admits tests the record the write read, once).
func TestAWriteOfAStoredRecordReadsItOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, _ appMaker) {
		run := func(conds ...string) int64 {
			var n atomic.Int64
			_, ts := postgresAppWith(t, func(c *pgxpool.Config) { c.ConnConfig.Tracer = selects{&n} }, []Interface{Wslip{}},
				wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", conds...)))
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			n.Store(0)
			if code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"note":"m"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); code != 200 {
				t.Fatalf("patch: %d %s", code, out)
			}
			return n.Load()
		}
		if dependent, plain := run(`{"field":"title","eq":"t"}`), run(); dependent != plain {
			t.Errorf("a patch reads %d times under a row of the record, %d under a row of the request alone", dependent, plain)
		}
	})
}

// Wnode has a self edge, for a `path` input.
type Wnode struct{ Schema }

func (Wnode) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default(""), Int("amount"), Int("rank").Default(0).Filter(), String("memo").MaxLen(20).Optional()}
}
func (Wnode) Edges() []Edge { return []Edge{To("parent", Wnode{}).Optional()} }

// A mask condition that reads a list (a `values` or a `path` input) is read once for a record, however many fields it masks: the get
// shows only the title when no row frees it, and the one free row's condition covers four more fields, and the probe of the patch asks
// it for each of them and for the rows that give fields. The patch control costs one read more than the get without it.
func TestWritableReadsAListOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, _ appMaker) {
		for _, c := range []struct{ name, input, cond string }{
			{"values", `{"name":"v","value":{"values":{"resource":"wnode","field":"id","where":{"field":"rank","eq":{"ref":"$record.rank"}}}}}`, `{"field":"id","in":{"ref":"$input.v"}}`},
			{"path", `{"name":"v","value":{"path":{"resource":"wnode","edge":"parent_id","from":{"ref":"$record.parent_id"}}}}`, `{"field":"parent_id","in":{"ref":"$input.v"}}`},
		} {
			run := func(patchRow bool) int64 {
				var n atomic.Int64
				mk := func(t *testing.T, s []Interface, o ...Option) (*App, *httptest.Server) {
					return postgresAppWith(t, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = selects{&n} }, s, o...)
				}
				rows := []string{wRow("read-t", "allow", readA, `["title"]`), wRow("read", "allow", readA, "", c.cond)}
				if patchRow {
					rows = append(rows, wRow("edit", "allow", patchA, ""))
				}
				table := strings.NewReplacer(`"wslips"`, `"wnodes"`, `"wslip"`, `"wnode"`).Replace(wTable)
				seed := strings.Replace(table, `"table":{`, `"table":{"inputs":[`+c.input+`],`, 1) + strings.Join(rows, ",") + `]}}]`
				_, ts := mk(t, []Interface{Wnode{}}, FixtureTables([]byte(seed)))
				post := func(body string) string {
					code, _, out := hdo(t, "POST", ts.URL+"/wnodes", body)
					var rec struct{ ID string }
					if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
						t.Fatalf("%s: create: %d %s", c.name, code, out)
					}
					return rec.ID
				}
				parent := post(wBody)
				id := post(`{"title":"t","note":"n","amount":50,"rank":1,"parent_id":"` + parent + `"}`)
				n.Store(0)
				code, _, out := hdo(t, "GET", ts.URL+"/wnodes/"+id, "", "Accept", "application/vnd.z0+json")
				if code != 200 {
					t.Fatalf("%s: get: %d %s", c.name, code, out)
				}
				if present, _, _ := patchControl(t, out); present != patchRow {
					t.Fatalf("%s: patch control offered %v, want %v: %s", c.name, present, patchRow, out)
				}
				return n.Load()
			}
			without, with := run(false), run(true)
			if with != without+1 {
				t.Errorf("%s: reads of a get: %d without the patch row, %d with (want one more)", c.name, without, with)
			}
		}
	})
}

// The probe's one evaluation gives the list: the rule is asked as many times with the rows' fields as without.
//
//testhygiene:serial writes Assembled, package state other tests share
func TestWritableNoExtraWork(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		run := func(patchFields string) (asks int) {
			decide.Assembled = func(j *decide.Judge) {
				j.Around = func(_ string, rule model.JudgeFunc) model.JudgeFunc {
					return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
						if req.Op == model.OpPatch {
							asks++
						}
						return rule(ctx, rd, req)
					}
				}
			}
			defer func() { decide.Assembled = nil }()
			ts := wApp(t, mk, wRow("read", "allow", readA, ""),
				wRow("edit", "allow", patchA, patchFields, `{"field":"title","eq":"t"}`),
				wRow("edit-memo", "allow", patchA, patchFields, `{"field":"memo","eq":"x"}`))
			id := newWslip(t, ts, wBody)
			asks = 0
			patchOf(t, ts, id)
			return asks
		}
		without, with := run(""), run(`["title"]`)
		if without != 1 || with != without {
			t.Errorf("rule asks of the patch of one probe: %d without fields, %d with; want 1 and the same", without, with)
		}
	})
}
