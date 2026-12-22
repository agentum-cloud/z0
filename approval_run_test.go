// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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
func feSeed(extra, inputs map[string]string, more ...Interface) []Option {
	ts := openTables()
	for _, s := range more {
		ts = append(ts, table{s, ""})
	}
	var tables []map[string]any
	for _, x := range ts {
		r, _, _ := resourceOf(x.of)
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
		if in := inputs[r.Name]; in != "" {
			tb["inputs"] = json.RawMessage(in)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)}
}

// feApp is an app of feSeed, served in process.
func feApp(t *testing.T, extra map[string]string) *apFix {
	t.Helper()
	return feAppWith(t, apVerify, extra, nil)
}

// feAppWith is feApp with the verifier v, the inputs of the tables of some resources, and the schemas more (each opened like the core ones).
func feAppWith(t *testing.T, v Verifier, extra, inputs map[string]string, more ...Interface) *apFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, v, "https://idp.example.com")}, feSeed(extra, inputs, more...)...)
	schemas := append([]Interface{Bare{}}, more...)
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

// Case 2: a request allows the run it names and nothing else, for the principal that made it.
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

// Case 4, the Part sub-case: a write of a line of a whole bumps the whole, so a request made before it is void, and one made after it runs.
func TestStaleRecordAfterAPartWrite(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, nil, nil, Folio{}, FolioLine{})
	fo := f.make(apAlice, "/folios", `{"title":"a"}`)
	ask := func() string {
		return f.make(apBob, "/approval_requests", `{"operation":"patch_folio","record_id":"`+fo+`","input":{"title":"b"},"expires_at":"`+inAnHour()+`"}`)
	}
	run := func(r string) (int, string) {
		return f.do(apBob, "PATCH", "/folios/"+fo, `{"title":"b"}`, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/folios/"+fo)["version"]), "Approval-Request", r)
	}
	r := ask()
	f.make(apAlice, "/folio_lines", `{"folio_id":"`+fo+`","price":1}`)
	code, b := run(r)
	mustHave(t, "a run after a write of a line of the record", code, b, 409, "approval_refused")
	if f.status(r) != "open" {
		t.Errorf("the refused run left the request %v, want open", f.status(r))
	}
	r = ask()
	code, b = run(r)
	mustHave(t, "a request made after the line write", code, b, 200)
	if f.status(r) != "used" {
		t.Errorf("the request is %v after its run, want used", f.status(r))
	}
}

// Case 2 (plan 5, "the AI refund"): Alice's agent asks to set a weight (the amount) of parcel A to 500; Alice, a person and an author of the
// request, confirms (the row counts the votes of persons, not four-eyes); the agent runs it, and the request is used in that transaction.
// Refused, with the request open: 600, parcel B, Alice running the agent's request, the same agent for Bob, another agent for Alice, the
// agent's own vote. An uncited run is refused by the row.
func TestAIRefundConfirmed(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"bale": patchNeedsApproval, "approval": approvePersonOnly}, map[string]string{"bale": votesByPerson}, Bale{})
	a := f.make(apAlice, "/bales", `{"weight":1}`)
	b := f.make(apAlice, "/bales", `{"weight":1}`)
	r := f.make(apAgentAlice, "/approval_requests", `{"operation":"patch_bale","record_id":"`+a+`","input":{"weight":500},"expires_at":"`+inAnHour()+`"}`)
	patch := func(tok, id string, weight int, cite string) (int, string) {
		hdr := []string{"If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/bales/"+id)["version"])}
		if cite != "" {
			hdr = append(hdr, "Approval-Request", cite)
		}
		return f.do(tok, "PATCH", "/bales/"+id, fmt.Sprintf(`{"weight":%d}`, weight), hdr...)
	}
	code, body := patch(apAgentAlice, a, 500, "")
	mustHave(t, "the agent's uncited run", code, body, 403, "needs-approval")
	code, body = patch(apAgentAlice, a, 500, r)
	mustHave(t, "the agent's run before a vote", code, body, 403, "needs-approval")
	code, body = f.vote(apAgentAlice, r)
	mustHave(t, "the agent's own vote", code, body, 403)
	code, body = patch(apAgentAlice, a, 500, r)
	mustHave(t, "the agent's run after its own vote", code, body, 403, "needs-approval")
	if code, body = f.vote(apAlice, r); code != 201 || !strings.Contains(body, `"by_author":true`) {
		t.Fatalf("Alice's vote: %d %s", code, body)
	}
	for _, c := range []struct {
		name, tok, id string
		weight        int
	}{
		{"600 instead of 500", apAgentAlice, a, 600},
		{"another parcel", apAgentAlice, b, 500},
		{"Alice running the agent's request", apAlice, a, 500},
		{"the same agent for Bob", apAgentBob, a, 500},
		{"another agent for Alice", "n-alice.agent.n-y", a, 500},
	} {
		code, body := patch(c.tok, c.id, c.weight, r)
		mustHave(t, c.name, code, body, 409, "approval_refused")
	}
	if f.status(r) != "open" {
		t.Errorf("the refused runs left the request %v, want open", f.status(r))
	}
	code, body = patch(apAgentAlice, a, 500, r)
	mustHave(t, "the agent's run once confirmed", code, body, 200)
	if f.status(r) != "used" || f.get(apAlice, "/bales/"+a)["weight"] != float64(500) {
		t.Errorf("after the run the request is %v and the parcel %v, want used and 500", f.status(r), f.get(apAlice, "/bales/"+a)["weight"])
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
	r := f.make(apBob, "/approval_requests", activateRequest(d, v, inAnHour()))
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("vote: %d %s", code, b)
	}
	f.expire(r)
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

// A run races a withdrawal and a cancel; either the run commits and the other is refused as closed, or the other commits and the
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

// apScoped is apVerify, and a token "scoped:<actor>|<scopes>" is a person whose scopes are checked; apBoth serves REST and MCP.
func apScoped(ctx context.Context, tok string) (Principal, error) {
	if s, ok := strings.CutPrefix(tok, "scoped."); ok {
		raw, _ := base64.RawURLEncoding.DecodeString(s)
		actor, scopes, _ := strings.Cut(string(raw), "|")
		return Principal{Actor: actor, Kind: KindPerson, Scopes: strings.Fields(scopes), Audience: restAud, CheckScopes: true}, nil
	}
	return apVerify(ctx, tok)
}

// scopedTok is the token of actor, a person whose scopes (separated by spaces) are checked.
func scopedTok(actor, scopes string) string {
	return "scoped." + base64.RawURLEncoding.EncodeToString([]byte(actor+"|"+scopes))
}

func apBoth(ctx context.Context, tok string) (Principal, error) {
	p, err := apVerify(ctx, tok)
	p.Audience = bothAud
	return p, err
}

// An approval never replaces a scope. A token that lacks the scope of the operation is refused, with the request approved, and
// the request stays open; the same principal with the scope runs it.
func TestApprovalNeverReplacesScope(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apScoped, nil, nil)
	d, v := f.setup()
	r := f.voted(d, v)
	code, b := f.run(scopedTok("n-bob", "decisions:read"), d, v, r)
	mustHave(t, "a token without the scope", code, b, 403, "insufficient_scope", "decisions:activate")
	if f.status(r) != "open" {
		t.Errorf("a run refused for its scope left the request %v, want open", f.status(r))
	}
	code, b = f.run(scopedTok("n-bob", "decisions:read decisions:activate decision_versions:read"), d, v, r)
	mustHave(t, "the token with the scope", code, b, 200)
}

// Sluice is a record whose open move writes a decision through the Writer, as its Hook: the inner write is no run of the request.
type Sluice struct{ Schema }

func (Sluice) Fields() []Field {
	return []Field{Enum("status").Values("closed", "opened").Default("closed")}
}
func (Sluice) Actions() []Action {
	return []Action{Act("open").Sets("status", "opened").From("closed")}
}
func (Sluice) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "open" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("decision", map[string]any{"name": "inner"})
		return err
	}
}

// bobNeedsCite denies Bob's create of a decision that cites no request.
const bobNeedsCite = `{"key":"bob-needs-cite","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$actor.id","eq":"n-bob"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`

// A citation binds the outer request alone: the decision a Hook writes through the Writer is judged with $request.approval_request NULL,
// whatever the run cites. Without the row, the run commits and uses the request; with it, the inner write is refused and everything rolls back.
func TestCitationBindsOuterOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		extra map[string]string
		want  int
	}{{"no row", nil, 200}, {"a row that asks a citation", map[string]string{"decision": bobNeedsCite}, 403}} {
		f := feAppWith(t, apVerify, c.extra, nil, Sluice{})
		g := f.make(apAlice, "/sluices", `{}`)
		r := f.make(apBob, "/approval_requests", `{"operation":"open_sluice","record_id":"`+g+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		code, b := f.do(apBob, "POST", "/sluices/"+g+"/open", "", "If-Match", `"1.z0"`, "Approval-Request", r)
		mustHave(t, c.name+": Bob opens the gate citing the request", code, b, c.want)
		want, wantStatus := "used", "opened"
		if c.want != 200 {
			want, wantStatus = "open", "closed"
		}
		if f.status(r) != want || f.get(apAlice, "/sluices/"+g)["status"] != wantStatus {
			t.Errorf("%s: the request is %v and the gate %v, want %s and %s", c.name, f.status(r), f.get(apAlice, "/sluices/"+g)["status"], want, wantStatus)
		}
		if code, b := f.do(apBob, "POST", "/decisions", `{"name":"direct"}`); c.extra != nil && code != 403 {
			t.Errorf("%s: Bob's own create of a decision: %d %s, want 403", c.name, code, b)
		}
	}
}

// Bale keeps its writers: a row of its table reads them as $request.writers.
type Bale struct{ Schema }

func (Bale) Fields() []Field { return []Field{Int("weight").Optional()} }
func (Bale) Writers() bool   { return true }

const (
	// votesByPerson is the refund policy, apart from four-eyes: the person who confirms may be an author (Alice, whose agent asked), so no by_author atom;
	// only a vote made by a person counts.
	votesByPerson = `[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"created_kind","eq":"person"}]}}}}]`
	// approvePersonOnly is the row of the shipped table of approval (internal/decision/seeds/decisions.json) that refuses a vote by an agent.
	approvePersonOnly  = `{"key":"approve-person-only","when":{"all":[{"field":"$request.action","in":["create"]},{"any":[{"field":"$request.kind","ne":"person"},{"field":"$actor.via","intersects":{"ref":"$actor.via"}}]}]},"then":{"effect":"deny"}}`
	patchNeedsApproval = `{"key":"needs-approval","when":{"all":[{"field":"$request.action","in":["patch"]},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`
	votesNotWriters    = `[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false},` +
		`{"not":{"field":"created_by","intersects":{"ref":"$request.writers"}}},{"not":{"field":"created_via","intersects":{"ref":"$request.writers"}}}]}}}}]`
)

// Pallet's grade has a Default, the type's own value (std when none): a start with another Pallet is a restart that changes the Default.
type Pallet struct {
	Schema
	grade string
}

func (c Pallet) Fields() []Field {
	return []Field{Int("weight").Optional(), Enum("grade").Values("std", "premium").Default(cmp.Or(c.grade, "std"))}
}

// putNeedsApproval denies a PUT that cites no request with a vote that counts.
const putNeedsApproval = `{"key":"needs-approval","when":{"all":[{"field":"$request.action","in":["update"]},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`

// Four-eyes binds to what the write makes (E13 group D, L-1): a request for a PUT that leaves a defaulted field out seals the Default in its
// input, where the approver reads it, and the approved run that leaves it out writes it. A restart that changes the Default while a request is
// open makes the run's body another one: refused, and the request stays open.
func TestAnApprovedReplaceBindsItsDefaults(t *testing.T) {
	t.Parallel()
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com")}, feSeed(map[string]string{"pallet": putNeedsApproval}, map[string]string{"pallet": votesInput}, Pallet{})...)
	u := pgDB(t, []Interface{Bare{}, Pallet{}}, opts...)
	start := func(c Pallet) *apFix {
		pool, err := pgxpool.New(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		a, err := newEnv(os.Getenv, []Interface{Bare{}, c}, append([]Option{WithPool(pool)}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return &apFix{t, a}
	}
	f := start(Pallet{})
	ask := func(c string) string { // Bob asks to PUT weight 2, grade left out; Alice, no author, approves
		r := f.make(apBob, "/approval_requests", `{"operation":"update_pallet","record_id":"`+c+`","input":{"weight":2},"expires_at":"`+inAnHour()+`"}`)
		if code, b := f.vote(apAlice, r); code != 201 {
			t.Fatalf("Alice's vote: %d %s", code, b)
		}
		return r
	}
	run := func(c, r string) (int, string) {
		return f.do(apBob, "PUT", "/pallets/"+c, `{"weight":2}`, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/pallets/"+c)["version"]), "Approval-Request", r)
	}
	c := f.make(apAlice, "/pallets", `{"weight":1,"grade":"premium"}`)
	r := ask(c)
	if in, _ := f.get(apBob, "/approval_requests/"+r)["input"].(map[string]any); in["grade"] != "std" {
		t.Errorf("the request's input is %v, want the Default the PUT writes, grade std", in)
	}
	code, b := run(c, r)
	mustHave(t, "the approved PUT that leaves grade out", code, b, 200, `"grade":"std"`)

	c2 := f.make(apAlice, "/pallets", `{"weight":1,"grade":"premium"}`)
	r2 := ask(c2)
	f = start(Pallet{grade: "premium"}) // the restart
	code, b = run(c2, r2)
	mustHave(t, "the run after a restart changed the Default", code, b, 409, "approval_refused")
	if f.status(r2) != "open" {
		t.Errorf("the refused run left the request %v, want open", f.status(r2))
	}
}

// Four-eyes binds to what the write makes (E13 group D, D1-M1): Sluice's status, which open moves, gets its Default (closed) from the PUT, by
// the caller's mask, when the body leaves it out. A request for a PUT whose input leaves it out is refused 422 required at /input/status, so
// the approved run cannot close an opened sluice that no sealed member shows; named, the value is sealed and the approved PUT stores it.
func TestAReplacesInputNamesAGuardedDefault(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"sluice": putNeedsApproval}, map[string]string{"sluice": votesInput}, Sluice{})
	g := f.make(apAlice, "/sluices", `{}`)
	if code, b := f.do(apAlice, "POST", "/sluices/"+g+"/open", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("Alice opens the sluice: %d %s", code, b)
	}
	ask := func(in string) (int, string) {
		return f.do(apBob, "POST", "/approval_requests", `{"operation":"update_sluice","record_id":"`+g+`","input":`+in+`,"expires_at":"`+inAnHour()+`"}`)
	}
	code, b := ask(`{}`)
	mustHave(t, "a request whose input leaves the guarded status out", code, b, 422, "required", "/input/status")
	code, b = ask(`{"status":"opened"}`)
	var made struct{ ID string }
	if code != 201 || json.Unmarshal([]byte(b), &made) != nil || made.ID == "" {
		t.Fatalf("a request that names the status: %d %s", code, b)
	}
	if code, b := f.vote(apAlice, made.ID); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	code, b = f.do(apBob, "PUT", "/sluices/"+g, `{"status":"opened"}`, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/sluices/"+g)["version"]), "Approval-Request", made.ID)
	mustHave(t, "the approved PUT that names the status", code, b, 200, `"status":"opened"`)
	if f.status(made.ID) != "used" || f.get(apAlice, "/sluices/"+g)["status"] != "opened" {
		t.Errorf("after the run the request is %v and the sluice %v, want used and opened", f.status(made.ID), f.get(apAlice, "/sluices/"+g)["status"])
	}
}

// writer_row_excludes: a target that keeps its writers (a CRUD record, not an immutable version) leaves a writer's vote out only when the
// table says so: Carol, who wrote the parcel after Alice made it, counts without the row and counts nothing with it, Alice neither, Dave does.
func TestWriterRowExcludes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, inputs string
		voters       []string
		want         []int
	}{
		{"without the row", votesInput, []string{apCarol}, []int{200}},
		{"with the row", votesNotWriters, []string{apCarol, apAlice, apDave}, []int{403, 403, 200}},
	} {
		f := feAppWith(t, apVerify, map[string]string{"bale": patchNeedsApproval}, map[string]string{"bale": c.inputs}, Bale{})
		p := f.make(apAlice, "/bales", `{"weight":1}`)
		if code, b := f.do(apCarol, "PUT", "/bales/"+p, `{"weight":2}`, "If-Match", `"1.z0"`); code != 200 {
			t.Fatalf("%s: Carol writes the parcel: %d %s", c.name, code, b)
		}
		for i, voter := range c.voters {
			r := f.make(apBob, "/approval_requests", `{"operation":"patch_bale","record_id":"`+p+`","input":{"weight":9},"expires_at":"`+inAnHour()+`"}`)
			if code, b := f.vote(voter, r); code != 201 {
				t.Fatalf("%s: the vote of %s: %d %s", c.name, voter, code, b)
			}
			code, b := f.do(apBob, "PATCH", "/bales/"+p, `{"weight":9}`, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/bales/"+p)["version"]), "Approval-Request", r)
			mustHave(t, fmt.Sprintf("%s: the run on the vote of %s", c.name, voter), code, b, c.want[i])
		}
	}
}

// The ones who moved the pointer of a decision before count for a later version: moving it makes no one a writer of the version, so the
// vote of Alice and of Carol, who each activated D, is no author's vote for a third version made by Dave.
func TestPointerMoversVote(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d := f.make(apAlice, "/decisions", `{"name":"moved"}`)
	mk := func(maker string) string {
		return f.make(maker, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
	}
	activate := func(runner, voter, v string) {
		t.Helper()
		r := f.make(runner, "/approval_requests", activateRequest(d, v, inAnHour()))
		if code, b := f.vote(voter, r); code != 201 {
			t.Fatalf("the vote of %s: %d %s", voter, code, b)
		}
		if code, b := f.run(runner, d, v, r); code != 200 {
			t.Fatalf("%s activates %s: %d %s", runner, v, code, b)
		}
	}
	activate(apAlice, apBob, mk(apCarol)) // Alice moves the pointer to a version of Carol's
	activate(apCarol, apBob, mk(apDave))  // Carol moves it to a version of Dave's
	v3 := mk(apDave)
	for _, voter := range []string{apAlice, apCarol} {
		r := f.make(apBob, "/approval_requests", activateRequest(d, v3, inAnHour()))
		if code, b := f.vote(voter, r); code != 201 || !strings.Contains(b, `"by_author":false`) {
			t.Fatalf("the vote of %s: %d %s, want by_author false", voter, code, b)
		}
		code, b := f.run(apBob, d, v3, r)
		mustHave(t, "the run on the vote of "+voter, code, b, 200)
		// the pointer is on v3 now: go back to a version of Carol's, by the same two, for the next voter
		activate(apAlice, apBob, mk(apCarol))
	}
}

const (
	createNeedsApproval = `{"key":"needs-approval","when":{"all":[{"field":"$request.action","in":["create"]},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`
	// listSeesCitation denies a list that has a request bound: it shows what a list binds.
	listSeesCitation = `{"key":"list-sees-citation","when":{"all":[{"field":"$request.action","in":["list"]},{"field":"$request.approval_request","ne":null}]},"then":{"effect":"deny"}}`
)

// An approved create runs through MCP: the collection document, read with the header, shows the control the votes unlock.
func TestMCPApprovedCreateRuns(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apBoth, map[string]string{"bale": createNeedsApproval}, map[string]string{"bale": votesInput}, Bale{})
	ts := httptest.NewServer(f.a)
	t.Cleanup(ts.Close)
	cs := mcpAs(t, ts.URL, apBob)
	href := hrefOf(t, cs, "/bales")
	made, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/approval_requests"), "control": "create", "input": map[string]any{
		"operation": "create_bale", "input": map[string]any{"weight": 5}, "expires_at": inAnHour()}})
	var created struct{ Document struct{ ID string } }
	if err := json.Unmarshal([]byte(made), &created); err != nil || isErr || created.Document.ID == "" {
		t.Fatalf("the agent makes the request: %v %s", isErr, made)
	}
	r := created.Document.ID
	run := map[string]any{"href": href, "control": "create", "input": map[string]any{"weight": 5}, "approval_request": r}
	if text, isErr := tool(t, cs, "run", run); !isErr {
		t.Fatalf("a create on an unvoted request: %v %s", isErr, text)
	}
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	text, isErr := tool(t, cs, "run", run)
	if isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("the create citing the voted request: %v %s", isErr, text)
	}
	if f.status(r) != "used" {
		t.Errorf("the request is %v after its MCP run, want used", f.status(r))
	}
}

// A list binds a citation only when it is a request about the collection (no record_id) of this principal: a request about a record binds
// nothing on a list, so the list sees NULL.
func TestListBindsOnlyACollectionRequest(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"bale": listSeesCitation}, nil, Bale{})
	p := f.make(apAlice, "/bales", `{"weight":1}`)
	exp := `"expires_at":"` + inAnHour() + `"`
	forCollection := f.make(apBob, "/approval_requests", `{"operation":"create_bale","input":{"weight":5},`+exp+`}`)
	forRecord := f.make(apBob, "/approval_requests", `{"operation":"patch_bale","record_id":"`+p+`","input":{"weight":9},`+exp+`}`)
	code, b := f.do(apBob, "GET", "/bales", "", "Approval-Request", forRecord)
	mustHave(t, "a list citing a request about a record", code, b, 200)
	code, b = f.do(apBob, "GET", "/bales", "", "Approval-Request", forCollection)
	mustHave(t, "a list citing a request about the collection", code, b, 403, "list-sees-citation")
	code, b = f.do(apAlice, "GET", "/bales", "", "Approval-Request", forCollection)
	mustHave(t, "a list citing another principal's request", code, b, 200)

	// the controls of the listed rows stay unbound: a row's patch needs votes, and a voted collection request unlocks none of them.
	g := feAppWith(t, apVerify, map[string]string{"bale": patchNeedsApproval}, map[string]string{"bale": votesInput}, Bale{})
	q := g.make(apAlice, "/bales", `{"weight":1}`)
	rc := g.make(apBob, "/approval_requests", `{"operation":"create_bale","input":{"weight":5},`+exp+`}`)
	rr := g.make(apBob, "/approval_requests", `{"operation":"patch_bale","record_id":"`+q+`","input":{"weight":9},`+exp+`}`)
	for _, r := range []string{rc, rr} {
		if code, b := g.vote(apAlice, r); code != 201 {
			t.Fatalf("Alice's vote: %d %s", code, b)
		}
	}
	patchOffered := func(path, cite string) bool {
		code, b := g.do(apBob, "GET", path, "", "Accept", "application/vnd.z0+json", "Approval-Request", cite)
		if code != 200 {
			t.Fatalf("GET %s citing %s: %d %s", path, cite, code, b)
		}
		var doc struct {
			Controls map[string]any `json:"_controls"`
			Items    []struct {
				Controls map[string]any `json:"_controls"`
			} `json:"_items"`
		}
		if err := json.Unmarshal([]byte(b), &doc); err != nil {
			t.Fatal(err)
		}
		if path == "/bales" {
			if len(doc.Items) == 0 {
				t.Fatalf("the list is empty: %s", b)
			}
			_, ok := doc.Items[0].Controls["patch"]
			return ok
		}
		_, ok := doc.Controls["patch"]
		return ok
	}
	if !patchOffered("/bales/"+q, rr) {
		t.Error("the record citing its voted request lacks patch")
	}
	for _, cite := range []string{rc, rr} {
		if patchOffered("/bales", cite) {
			t.Errorf("a listed row offers patch with %s cited, want none", cite)
		}
	}
}

// mcpAs is an MCP client of the app at url, signed in as tok.
func mcpAs(t *testing.T, url, tok string) *mcp.ClientSession {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: url + "/mcp", OAuthHandler: &stepUpHandler{token: tok}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// Case 1 through MCP: run takes approval_request, sent on the read of the document and on the write. The control is not offered while the
// votes do not suffice; once they do, the run commits and uses the request.
func TestMCPRunCitesTheRequest(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apBoth, nil, nil)
	ts := httptest.NewServer(f.a)
	t.Cleanup(ts.Close)
	d, v := f.setup()
	cs := mcpAs(t, ts.URL, apBob) // whoever signs in to /mcp acts as an agent: the request is made by that agent, so it must be run by it
	href := hrefOf(t, cs, "/decisions") + "/" + d
	made, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/approval_requests"), "control": "create", "input": map[string]any{
		"operation": "activate_decision", "record_id": d, "input": map[string]any{"active_version_id": v}, "expires_at": inAnHour()}})
	var created struct{ Document struct{ ID string } }
	if err := json.Unmarshal([]byte(made), &created); err != nil || isErr || created.Document.ID == "" {
		t.Fatalf("the agent makes the request: %v %s", isErr, made)
	}
	r := created.Document.ID
	args := func(cite string) map[string]any {
		a := map[string]any{"href": href, "control": "activate", "input": map[string]any{"active_version_id": v}, "version": f.get(apAlice, "/decisions/"+d)["version"]}
		if cite != "" {
			a["approval_request"] = cite
		}
		return a
	}
	text, isErr := tool(t, cs, "run", args(r))
	if !isErr || !strings.Contains(text, "not offered now") {
		t.Fatalf("a run on an unvoted request: %v %s", isErr, text)
	}
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	if text, isErr = tool(t, cs, "run", args("")); !isErr {
		t.Errorf("a run that cites nothing: %s, want a refusal", text)
	}
	text, isErr = tool(t, cs, "run", args(r))
	if isErr || !strings.Contains(text, `"status":200`) {
		t.Fatalf("the run citing the voted request: %v %s", isErr, text)
	}
	if f.status(r) != "used" {
		t.Errorf("the request is %v after its MCP run, want used", f.status(r))
	}
	// the other cases through MCP: a second run of a used request and a run of a cancelled one are refused
	if text, isErr = tool(t, cs, "run", args(r)); !isErr {
		t.Errorf("a second MCP run of a used request: %s, want a refusal", text)
	}
	d2 := f.make(apAlice, "/decisions", `{"name":"d2"}`)
	v2 := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d2+`","table":`+emptyTable+`}`)
	made, isErr = tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/approval_requests"), "control": "create", "input": map[string]any{
		"operation": "activate_decision", "record_id": d2, "input": map[string]any{"active_version_id": v2}, "expires_at": inAnHour()}})
	if err := json.Unmarshal([]byte(made), &created); err != nil || isErr || created.Document.ID == "" {
		t.Fatalf("the agent makes a second request: %v %s", isErr, made)
	}
	r2 := created.Document.ID
	if code, b := f.vote(apAlice, r2); code != 201 {
		t.Fatalf("Alice's vote on the second request: %d %s", code, b)
	}
	if code, b := f.do(apBob, "POST", "/approval_requests/"+r2+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	run2 := map[string]any{"href": hrefOf(t, cs, "/decisions") + "/" + d2, "control": "activate", "input": map[string]any{"active_version_id": v2},
		"version": f.get(apAlice, "/decisions/"+d2)["version"], "approval_request": r2}
	if text, isErr = tool(t, cs, "run", run2); !isErr {
		t.Errorf("an MCP run of a cancelled request: %s, want a refusal", text)
	}
}
