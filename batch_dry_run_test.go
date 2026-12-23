// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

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
	t.Cleanup(ts.Close)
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
	t.Cleanup(ts.Close)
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
