// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The example four-eyes table (internal/decision/apptest/testdata/examples/decisions-four-eyes.json) on decision: the activation is denied
// unless the request cites an approval_request that has a vote of approve by an account that is not an author of what it activates.
const (
	needsApproval = `{"key":"needs-approval","when":{"all":[{"field":"$request.action","in":["activate"]},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`
	votesInput    = `[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}]`
	daveReadsNone = `{"key":"no-dave","when":{"all":[{"field":"$request.action","in":["get"]},{"field":"$actor.id","eq":"n-dave"}]},"then":{"effect":"deny"}}`
)

// feSeed is the four core tables of the approval tests, open to every request but the activation of a decision (needsApproval); extra adds
// rows to the table of a resource.
func feSeed(extra map[string]string) []Option {
	var tables []map[string]any
	for _, t := range openTables() {
		r, _, _ := resourceOf(t.of)
		rows := "[" + allowRow
		if r.Name == "decision" {
			rows += "," + needsApproval
		}
		if e := extra[r.Name]; e != "" {
			rows += "," + e
		}
		tb := tableOf(rows + "]")
		if r.Name == "decision" {
			tb["inputs"] = json.RawMessage(votesInput)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)}
}

// feApp is an app of feSeed, served in process.
func feApp(t *testing.T, extra map[string]string) *apFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com")}, feSeed(extra)...)
	schemas := []Interface{Bare{}}
	a, err := newEnv(os.Getenv, schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &apFix{t, a}
}

// run is the activation of d by tok, citing r ("" cites none).
func (f *apFix) run(tok, d, v, r string) (int, string) {
	f.t.Helper()
	hdr := []string{"If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/decisions/"+d)["version"])}
	if r != "" {
		hdr = append(hdr, "Approval-Request", r)
	}
	return f.do(tok, "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, hdr...)
}

func (f *apFix) status(r string) any { return f.get(apAlice, "/approval_requests/"+r)["status"] }

// voted is a request by Bob to activate v on d that Alice approved.
func (f *apFix) voted(d, v string) string {
	f.t.Helper()
	r := f.newRequest(d, v)
	if code, b := f.vote(apAlice, r); code != 201 {
		f.t.Fatalf("Alice's vote: %d %s", code, b)
	}
	return r
}

// Case 1: Carol made the version, Bob asks to activate it. Her vote counts nothing (she is an author), Alice's does; the run commits and
// uses the request; an uncited run is refused by the row.
func TestFourEyesActivation(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.newRequest(d, v)
	code, b := f.run(apBob, d, v, "")
	mustHave(t, "an uncited activation", code, b, 403, "needs-approval")
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "a cited request with no vote", code, b, 403, "needs-approval")
	if code, b = f.vote(apCarol, r); code != 201 || !strings.Contains(b, `"by_author":true`) {
		t.Fatalf("Carol's vote: %d %s", code, b)
	}
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the author's vote", code, b, 403, "needs-approval")
	if f.status(r) != "open" {
		t.Errorf("a refused run left the request %v, want open", f.status(r))
	}
	if code, b = f.vote(apAlice, r); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the approved activation", code, b, 200, v)
	if f.status(r) != "used" {
		t.Errorf("the request is %v after its run, want used", f.status(r))
	}
}

// Case 2 (Go-must 3): a request allows the run it names and nothing else, for the principal that made it.
func TestRunRefusals(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	v2 := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
	d2 := f.make(apAlice, "/decisions", `{"name":"d2"}`)
	v3 := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d2+`","table":`+emptyTable+`}`)
	r := f.voted(d, v)
	for _, c := range []struct {
		name, tok, d, v string
	}{
		{"another input", apBob, d, v2},
		{"another record", apBob, d2, v3},
		{"another principal", apAlice, d, v},
		{"the same agent for Bob", apAgentBob, d, v},
		{"the same principal through an agent", "n-bob.person.n-y", d, v},
		{"another kind", "n-bob.agent", d, v},
	} {
		code, b := f.run(c.tok, c.d, c.v, r)
		mustHave(t, c.name, code, b, 409, "approval_refused")
	}
	if f.status(r) != "open" {
		t.Errorf("refused runs left the request %v, want open", f.status(r))
	}
	code, b := f.run(apBob, d, v, "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8")
	mustHave(t, "a request that is not there", code, b, 409, "approval_refused")
	code, b = f.run(apBob, d, v, "not-an-id")
	mustHave(t, "a header that is no id", code, b, 400, "invalid_header")
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the run the request names", code, b, 200)
}

// Case 3 (F7): a hand-over of the owners cancels every open request, so a run that cites one is refused.
func TestHandOverCancelsRequests(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Bare{}}
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com")}
	u := pgDB(t, schemas, opts...)
	start := func(owners string) *apFix {
		pool, err := pgxpool.New(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		env := func(k string) string {
			if k == "Z0_OWNER" {
				return owners
			}
			return os.Getenv(k)
		}
		a, err := newEnv(env, schemas, append([]Option{WithPool(pool)}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return &apFix{t, a}
	}
	f := start("n-alice,n-bob,n-carol")
	d, v := f.setup()
	r := f.newRequest(d, v)
	f = start("n-alice,n-dave") // the hand-over (the first app is an old replica now)
	if got := f.status(r); got != "cancelled" {
		t.Fatalf("the open request is %v after a hand-over, want cancelled", got)
	}
	code, b := f.run(apAlice, d, v, r)
	mustHave(t, "a cancelled request", code, b, 409)
}

// Case 4: any write of the record after the request voids it, also one that writes the old value back.
func TestStaleRecordVersion(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.voted(d, v)
	for _, title := range []string{"x", ""} {
		patch := `{"title":"` + title + `"}`
		if title == "" {
			patch = `{"title":null}`
		}
		if code, b := f.do(apAlice, "PATCH", "/decisions/"+d, patch, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/decisions/"+d)["version"])); code != 200 {
			t.Fatalf("PATCH %s: %d %s", patch, code, b)
		}
		code, b := f.run(apBob, d, v, r)
		mustHave(t, "a run after a write of the record", code, b, 409, "approval_refused")
	}
}

// Case 5: a request is used once: a second run, a retry with a new Idempotency-Key, a concurrent pair and two items of a batch.
func TestSecondUseRefused(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.voted(d, v)
	code, b := f.run(apBob, d, v, r)
	mustHave(t, "the first run", code, b, 200)
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the second run", code, b, 409, "approval_refused")
	code, b = f.do(apBob, "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`,
		"If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/decisions/"+d)["version"]), "Approval-Request", r, "Idempotency-Key", "second-try")
	mustHave(t, "a retry with a new key", code, b, 409, "approval_refused")
	for i := range 4 { // two runs at once: one wins
		d2 := f.make(apAlice, "/decisions", fmt.Sprintf(`{"name":"pair%d"}`, i))
		v2 := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d2+`","table":`+emptyTable+`}`)
		r2 := f.voted(d2, v2)
		var wg sync.WaitGroup
		got := make([]int, 2)
		start := make(chan struct{})
		for j := range got {
			wg.Go(func() {
				<-start
				got[j], _ = f.run(apBob, d2, v2, r2)
			})
		}
		close(start)
		wg.Wait()
		slices.Sort(got)
		if !slices.Equal(got, []int{200, 409}) {
			t.Errorf("pair %d: two runs of one request answered %v, want one 200 and one 409", i, got)
		}
	}
	// a batch: two items that cite one request are refused as a whole, one item passes
	d3 := f.make(apAlice, "/decisions", `{"name":"batched"}`)
	v3 := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d3+`","table":`+emptyTable+`}`)
	r3 := f.voted(d3, v3)
	item := `{"resource":"decisions","op":"activate","id":"` + d3 + `","if_match":1,"approval_request":"` + r3 + `","body":{"active_version_id":"` + v3 + `"}}`
	code, b = f.do(apBob, "POST", "/batch", `{"operations":[`+item+`,`+item+`]}`)
	mustHave(t, "two items citing one request", code, b, 409, "approval_refused")
	if f.status(r3) != "open" {
		t.Errorf("a refused batch left the request %v, want open", f.status(r3))
	}
	code, b = f.do(apBob, "POST", "/batch", `{"operations":[`+item+`]}`)
	mustHave(t, "one item citing the request", code, b, 200)
	if f.status(r3) != "used" {
		t.Errorf("the request is %v after its batch, want used", f.status(r3))
	}
}

// Case 6: a withdrawn vote counts no more, and a reject never counts.
func TestWithdrawnVoteStopsCounting(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.newRequest(d, v)
	_, b := f.vote(apAlice, r)
	var vote struct{ ID string }
	if json.Unmarshal([]byte(b), &vote) != nil || vote.ID == "" {
		t.Fatalf("Alice's vote: %s", b)
	}
	if code, b := f.do(apAlice, "DELETE", "/approvals/"+vote.ID, "", "If-Match", `"1.z0"`); code != 204 {
		t.Fatalf("withdraw: %d %s", code, b)
	}
	code, b := f.run(apBob, d, v, r)
	mustHave(t, "a run after the withdrawal", code, b, 403, "needs-approval")
	code, b = f.do(apDave, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"reject"}`)
	mustHave(t, "a reject", code, b, 201)
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "a run with a reject only", code, b, 403, "needs-approval")
	code, b = f.vote(apAlice, r)
	mustHave(t, "a vote again", code, b, 201)
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the run once voted", code, b, 200)
}

// Case 7: after expires_at the run is refused and no vote is taken.
func TestExpiredRequest(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.make(apBob, "/approval_requests", activateRequest(d, v, time.Now().Add(1500*time.Millisecond).UTC().Format(time.RFC3339Nano)))
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("vote: %d %s", code, b)
	}
	time.Sleep(1600 * time.Millisecond)
	code, b := f.run(apBob, d, v, r)
	mustHave(t, "a run after the end", code, b, 409, "approval_refused")
	code, b = f.vote(apCarol, r)
	mustHave(t, "a vote after the end", code, b, 422, "request_closed")
}

// split_breaks: a run the table refuses after the check leaves the request open; the retry, once voted, succeeds. A GET that cites the request
// shows the control once the votes suffice (that is how a client finds it).
func TestUncitedRefusedAndFailedRunLeavesOpen(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.newRequest(d, v)
	code, b := f.run(apBob, d, v, r)
	mustHave(t, "an unvoted run", code, b, 403, "needs-approval")
	if f.status(r) != "open" {
		t.Errorf("a refused run left the request %v, want open", f.status(r))
	}
	controls := func() string {
		code, body := f.do(apBob, "GET", "/decisions/"+d, "", "Accept", "application/vnd.z0+json", "Approval-Request", r)
		if code != 200 {
			t.Fatalf("GET with the header: %d %s", code, body)
		}
		var doc struct {
			Controls map[string]any `json:"_controls"`
		}
		_ = json.Unmarshal([]byte(body), &doc)
		return fmt.Sprint(slices.Sorted(func(yield func(string) bool) {
			for k := range doc.Controls {
				if !yield(k) {
					return
				}
			}
		}))
	}
	if got := controls(); strings.Contains(got, "activate") {
		t.Errorf("the controls show activate before a vote: %s", got)
	}
	f.vote(apAlice, r)
	if got := controls(); !strings.Contains(got, "activate") {
		t.Errorf("the controls lack activate once the votes suffice: %s", got)
	}
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the retry", code, b, 200)
}

// Go-must 10: a run races a withdrawal and a cancel; either the run commits and the other is refused as closed, or the other commits and the
// run is refused.
func TestRunRacePairs(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	for i, kind := range []string{"withdraw", "cancel", "withdraw", "cancel"} {
		d := f.make(apAlice, "/decisions", fmt.Sprintf(`{"name":"race%d"}`, i))
		v := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
		r := f.newRequest(d, v)
		_, b := f.vote(apAlice, r)
		var vote struct{ ID string }
		_ = json.Unmarshal([]byte(b), &vote)
		var run, other int
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Go(func() { <-start; run, _ = f.run(apBob, d, v, r) })
		wg.Go(func() {
			<-start
			if kind == "withdraw" {
				other, _ = f.do(apAlice, "DELETE", "/approvals/"+vote.ID, "", "If-Match", `"1.z0"`)
			} else {
				other, _ = f.do(apBob, "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", `"1.z0"`)
			}
		})
		close(start)
		wg.Wait()
		ok := other == 204 || other == 200 // the withdrawal or the cancel committed
		switch {
		case run == 200 && ok, run != 200 && !ok:
			t.Errorf("%s race %d: the run answered %d and the %s %d: want exactly one of them to commit", kind, i, run, kind, other)
		}
	}
}

// (a) of the P1 review: a version the requester cannot read is answered as one that is not stored, before the raw row is read for its maker.
func TestAuthorsReadThroughTheRequestersGetter(t *testing.T) {
	t.Parallel()
	f := feApp(t, map[string]string{"decision_version": daveReadsNone})
	d, v := f.setup()
	missing := "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"
	_, gone := f.do(apDave, "POST", "/approval_requests", activateRequest(d, missing, inAnHour()))
	code, unread := f.do(apDave, "POST", "/approval_requests", activateRequest(d, v, inAnHour()))
	if code != 422 || !strings.Contains(unread, "/input/active_version_id") || !strings.Contains(unread, "unknown_reference") || !strings.Contains(gone, "unknown_reference") {
		t.Errorf("a version Dave cannot read: %d %s; a missing one: %s: want the same unknown_reference", code, unread, gone)
	}
	if code, b := f.do(apBob, "POST", "/approval_requests", activateRequest(d, v, inAnHour())); code != 201 {
		t.Errorf("Bob, who reads it: %d %s", code, b)
	}
}

// (b) of the P1 review: the check of one vote an account reads every vote of the request, not the first page: Alice's vote is the 201st.
func TestOneVoteChecksEveryVote(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.newRequest(d, v)
	for i := range 200 {
		if code, b := f.vote(fmt.Sprintf("n-v%d.person", i), r); code != 201 {
			t.Fatalf("vote %d: %d %s", i, code, b)
		}
	}
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	code, b := f.vote(apAgentAlice, r)
	mustHave(t, "Alice's agent after 200 other votes and Alice's", code, b, 422, "one_vote")
}
