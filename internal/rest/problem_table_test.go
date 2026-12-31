// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The table of problem codes is what the server answers: every code is made to answer (a probe of an operation, or one request of the
// router, the headers, the body, a policy rule, the store), the status of the answer is the status of its row, no code the server
// answers is missing from the table, and the retry column is shown to be true. invalid_host and invalid_origin are the root
// package's (the Host and Origin check before the router): its test compares them with this table.

// problemObserved is the top-level code and status of a problem.
func problemObserved(r *httptest.ResponseRecorder) (code string, status int) {
	var p struct {
		Code   string
		Status int
	}
	_ = json.Unmarshal(r.Body.Bytes(), &p)
	return p.Code, r.Code
}

// inUse is the answer to an erase of a deleted note that a run of the flow engine (a resource named flow_run, running) still names; the world
// of the probes has no flow_run, so the check is skipped there.
func inUse(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	allow := func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }
	rs := []model.Resource{
		{Name: "note", Plural: "notes", Judge: allow, Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20}}},
		{Name: "flow_run", Plural: "flow_runs", Judge: allow, Fields: []model.Field{{Name: "record_id", Type: model.String, MaxLength: 40}, {Name: "status", Type: model.String, MaxLength: 20}}},
	}
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	r := call(h, "POST", "/notes", `{"text":"a"}`, nil)
	var rec struct{ ID string }
	if err := json.Unmarshal(r.Body.Bytes(), &rec); err != nil || r.Code != 201 {
		t.Fatalf("setup: %d %s", r.Code, r.Body)
	}
	if r := call(h, "DELETE", "/notes/"+rec.ID, "", map[string]string{"If-Match": `"1"`}); r.Code != 204 {
		t.Fatalf("setup delete: %d %s", r.Code, r.Body)
	}
	if r := call(h, "POST", "/flow_runs", fmt.Sprintf(`{"record_id":%q,"status":%q}`, rec.ID, model.LiveRun[0]), nil); r.Code != 201 {
		t.Fatalf("setup run: %d %s", r.Code, r.Body)
	}
	return call(h, "POST", "/notes/"+rec.ID+"/erase", "", map[string]string{"If-Match": `"2"`})
}

func TestTheProblemTableIsWhatTheServerAnswers(t *testing.T) {
	t.Parallel()
	seen := map[string]map[int]bool{}
	note := func(what string, r *httptest.ResponseRecorder, want string) {
		t.Helper()
		code, status := problemObserved(r)
		if code != want {
			t.Errorf("%s answered %d %q, wanted the code %s", what, status, code, want)
			return
		}
		if seen[code] == nil {
			seen[code] = map[int]bool{}
		}
		seen[code][status] = true
	}

	candidates := []string{"invalid_body", "unsupported_media", "precondition_required", "precondition_failed", "invalid_header", "key_reused", "contention",
		"outcome_unknown", "timeout", "too_many_parameters", "database_refused", "hook_refused", "not_found", "invalid_query", "referenced", "invalid_record", "unknown_reference", "unique_conflict"}
	for _, res := range []string{"client", "deal", "tag"} {
		for _, row := range model.Catalogue(newPbWorld(t).resource(res)) {
			for _, code := range candidates {
				if !possible(res, row, code) {
					continue
				}
				w := newPbWorld(t)
				r := w.probe(res, row, code)
				if got, _ := problemObserved(r); got == code { // the probe of a code a row cannot make is skipped by the row test
					note(res+"."+row.Name+" "+code, r, code)
				}
			}
		}
	}

	w := newPbWorld(t)
	hdr := map[string]string{"If-Match": `"1"`}
	w.deny.Store(true)
	note("a refused delete", w.serve("DELETE", "/deals/"+w.ids["deal"][0], "", hdr), "forbidden")
	w.deny.Store(false)
	w.table.Store(true)
	note("a delete a table could not compute", w.serve("DELETE", "/deals/"+w.ids["deal"][0], "", hdr), "undetermined")
	w.table.Store(false)
	w.scope.Store(true)
	note("a delete that needs a scope", w.serve("DELETE", "/deals/"+w.ids["deal"][0], "", hdr), "insufficient_scope")
	w.scope.Store(false)
	note("an erase under a live flow run", inUse(t), "in_use")
	note("an empty batch", w.serve("POST", "/batch", `{"operations":[]}`, nil), "invalid_batch")
	// invalid_operation is never the top-level code: it is the item of the errors of an invalid_batch, with its own status.
	r := w.serve("POST", "/batch", `{"operations":[{"resource":"nothing","op":"create","body":{}}]}`, nil)
	var batch struct {
		Errors []struct {
			Code   string
			Status int
		}
	}
	if err := json.Unmarshal(r.Body.Bytes(), &batch); err != nil || len(batch.Errors) != 1 {
		t.Fatalf("a batch with a resource that is not there answered %d %s", r.Code, r.Body)
	}
	seen[batch.Errors[0].Code] = map[int]bool{batch.Errors[0].Status: true}
	if batch.Errors[0].Code != "invalid_operation" {
		t.Errorf("the item is %q", batch.Errors[0].Code)
	}
	note("a path that is not there", w.serve("GET", "/nothing", "", nil), "no_such_path")
	note("a method the path does not take", w.serve("PUT", "/clients", "{}", nil), "method_not_allowed")
	note("an Accept the entry does not answer", w.serve("GET", "/", "", map[string]string{"Accept": "application/xml"}), "not_acceptable")
	if r := w.serve("GET", "/clients", "", map[string]string{"Accept": "application/xml"}); r.Code != 200 { // every other address answers any Accept
		t.Errorf("a list with another Accept answered %d", r.Code)
	}
	note("a body over the limit", w.serve("POST", "/clients", `{"name":"`+strings.Repeat("a", maxBody)+`"}`, nil), "body_too_large")
	w.fail = errors.New("x")
	note("a fault of the store", w.serve("POST", "/clients", `{"name":"x"}`, nil), "internal_error")
	w.fail = &model.TooDeep{Field: "parent_id", K: 64}
	note("a write that passes K steps", w.serve("POST", "/clients", `{"name":"x"}`, nil), "chain_too_deep")
	w.fail = model.ErrLastOwner // the store's form of the rule's SQLSTATE (the root's TestARuleOfTheLastOwnerIsA409AfterTheRows, identity's TestGO2TheLastLiveOwnerIsNeverDisabledOrDeleted)
	note("a write that would leave no live owner", w.serve("POST", "/clients", `{"name":"x"}`, nil), "last_owner")
	w.fail = nil
	rec := httptest.NewRecorder()
	Authentication(rec, 401, "")
	note("the authentication of the root", rec, "unauthorized")
	rec = httptest.NewRecorder()
	StepUp(rec, httptest.NewRequest("GET", "/x", nil), "", 0)
	note("a module's step-up (z0.WriteStepUp)", rec, "insufficient_user_authentication")

	table := map[string]Problem{}
	for _, p := range ProblemTable() {
		table[p.Code] = p
	}
	for code, statuses := range seen {
		p, ok := table[code]
		if !ok {
			t.Errorf("the server answers %s, and the table has no row for it", code)
			continue
		}
		if len(statuses) != 1 || !statuses[p.Status] {
			t.Errorf("%s: the server answers %v, the row says %d", code, statuses, p.Status)
		}
	}
	// this world has no decision to try (TestATrialTellsNothingThatIsHidden of the root answers both not_shown), no approval_request (TestRunRefusals of the root answers it) and no outbox (TestABulkRequeueIsABatchOfRetries of the root answers both)
	elsewhere := []string{"invalid_host", "invalid_origin", "approval_refused", "action_refused", "stale", "not_shown", "list_not_shown"}
	for code := range table {
		if _, ok := seen[code]; !ok && !slices.Contains(elsewhere, code) {
			t.Errorf("the table has a row for %s, and no request made the server answer it", code)
		}
	}
	if _, ok := seen["unknown_reference"]; !ok { // reached through a row of deal
		t.Error("unknown_reference was not seen")
	}
}

// The retry column: "same" is exactly the codes a request may meet once and then pass when sent again with its key, "after_read" those
// that pass after the record is read, "later" the read that timed out: slow by its data, it is as slow again at once.
func TestTheRetryOfAProblemIsTrue(t *testing.T) {
	t.Parallel()
	retry := map[string]string{}
	for _, p := range ProblemTable() {
		if p.Retry != "no" {
			retry[p.Code] = p.Retry
		}
	}
	want := map[string]string{"contention": "same", "outcome_unknown": "same", "timeout": "later", "precondition_failed": "after_read", "stale": "after_read"}
	if fmt.Sprint(retry) != fmt.Sprint(want) {
		t.Errorf("the rows that retry are %v, want %v", retry, want)
	}
	for _, code := range []string{model.CodeNotShown, model.CodeListNotShown} { // a trial's, which no request of this world meets
		if i := slices.IndexFunc(ProblemTable(), func(p Problem) bool { return p.Code == code }); i < 0 || ProblemTable()[i].Status != 422 {
			t.Errorf("%s is no 422 of the table", code)
		}
	}
	for _, p := range ProblemTable() {
		if !slices.Contains([]string{"no", "same", "later", "after_read"}, p.Retry) || p.Fix == "" {
			t.Errorf("%s: retry %q, fix %q", p.Code, p.Retry, p.Fix)
		}
	}

	for code, err := range map[string]error{"contention": model.ErrContention, "outcome_unknown": model.ErrOutcomeUnknown, "timeout": fmt.Errorf("%w: %w", model.ErrTimeout, model.ErrContention)} {
		w := newPbWorld(t)
		h := map[string]string{"Idempotency-Key": "k-" + code}
		w.fail = err
		if got, _ := problemObserved(w.serve("POST", "/clients", `{"name":"again"}`, h)); got != code {
			t.Fatalf("%s: the first request answered %q", code, got)
		}
		w.fail = nil
		if r := w.serve("POST", "/clients", `{"name":"again"}`, h); r.Code != 201 {
			t.Errorf("%s: the same request with the same key answered %d %s", code, r.Code, r.Body)
		}
	}

	rd := newPbWorld(t) // a read that timed out is the same request again, later
	rd.failRead = model.ErrTimeout
	if got, _ := problemObserved(rd.serve("GET", "/clients", "", nil)); got != "timeout" {
		t.Fatalf("the first read answered %q", got)
	}
	rd.failRead = nil
	if r := rd.serve("GET", "/clients", "", nil); r.Code != 200 {
		t.Errorf("the same read again answered %d %s", r.Code, r.Body)
	}

	w := newPbWorld(t)
	path := "/deals/" + w.ids["deal"][0]
	body := `{"note":"x"}`
	if got, _ := problemObserved(w.serve("PATCH", path, body, map[string]string{"If-Match": `"99"`})); got != "precondition_failed" {
		t.Fatalf("the stale write answered %q", got)
	}
	etag := w.serve("GET", path, "", nil).Header().Get("ETag")
	if r := w.serve("PATCH", path, body, map[string]string{"If-Match": etag}); r.Code != 200 {
		t.Errorf("after the read the write answered %d %s", r.Code, r.Body)
	}
}
