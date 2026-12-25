// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tokens of the approval tests: "actor.kind[.via]". The actors are n-ids, whose scopes z0 does not check.
const (
	apAlice      = "n-alice.person"
	apBob        = "n-bob.person"
	apCarol      = "n-carol.person"
	apDave       = "n-dave.person"
	apAgentAlice = "n-alice.agent.n-x" // the agent n-x acting for Alice
	apAgentBob   = "n-bob.agent.n-x"   // the same agent acting for Bob
)

func apVerify(_ context.Context, tok string) (Principal, error) {
	p := strings.SplitN(tok, ".", 3)
	if len(p) < 2 {
		return Principal{}, ErrInvalidToken
	}
	out := Principal{Actor: p[0], Kind: ParseKind(p[1]), Audience: restAud}
	if len(p) == 3 {
		out.Via = p[2]
	}
	return out, nil
}

// apFix is an app whose core tables are open (tables of its own: no owner is declared) but for the ones a test changes, served in process.
type apFix struct {
	t *testing.T
	a *App
}

// apApp is an app with the core tables a test names; with none it declares the owners (n-alice, n-bob, n-carol) and so has core's shipped tables.
func apApp(t *testing.T, tables ...table) *apFix {
	t.Helper()
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com")}
	getenv := os.Getenv
	if len(tables) == 0 {
		getenv = func(k string) string {
			if k == "Z0_OWNER" {
				return "n-alice,n-bob,n-carol"
			}
			return os.Getenv(k)
		}
	} else {
		opts = append(opts, seedTables(tables...)...)
	}
	schemas := []Interface{Bare{}}
	a, err := newEnv(getenv, schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &apFix{t, a}
}

func allowAll() string { return "[" + allowRow + "]" }

// openTables are the four core tables of the approval tests, each open to every request.
func openTables() []table {
	return []table{{decision{}, allowAll()}, {decisionVersion{}, allowAll()}, {approvalRequest{}, allowAll()}, {approval{}, allowAll()}}
}

// do sends one request as the holder of tok (a Bearer) and answers the status and the body.
func (f *apFix) do(tok, method, path, body string, hdr ...string) (int, string) {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.a.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// make creates a record as tok and answers its id.
func (f *apFix) make(tok, path, body string) string {
	f.t.Helper()
	code, b := f.do(tok, "POST", path, body)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); code != 201 || err != nil || rec.ID == "" {
		f.t.Fatalf("POST %s %s as %s: %d %s", path, body, tok, code, b)
	}
	return rec.ID
}

func (f *apFix) get(tok, path string) map[string]any {
	f.t.Helper()
	code, b := f.do(tok, "GET", path, "")
	var rec map[string]any
	if err := json.Unmarshal([]byte(b), &rec); code != 200 || err != nil {
		f.t.Fatalf("GET %s: %d %s", path, code, b)
	}
	return rec
}

// emptyTable is a decision table of no rows that core accepts.
const emptyTable = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[]}`

// apSetup makes a decision D and a version V of it, made by Carol.
func (f *apFix) setup() (d, v string) {
	f.t.Helper()
	d = f.make(apAlice, "/decisions", `{"name":"d1"}`)
	v = f.make(apCarol, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
	return d, v
}

func inAnHour() string { return time.Now().Add(time.Hour).UTC().Format(time.RFC3339) }

// expire ends the request r now: its expires_at is put an hour into the past in the store (a create refuses a past end, and a test never waits
// for one).
func (f *apFix) expire(r string) {
	f.t.Helper()
	if err := f.a.store.Do(f.t.Context(), func(tx model.Tx) error {
		rec, _, err := tx.Get("approval_request", r)
		if err != nil {
			return err
		}
		rec["expires_at"] = model.TimeText(time.Now().Add(-time.Hour))
		return tx.Update("approval_request", rec)
	}); err != nil {
		f.t.Fatal(err)
	}
}

// activateRequest is the body of a request to activate v on d.
func activateRequest(d, v, expires string) string {
	return `{"operation":"activate_decision","record_id":"` + d + `","input":{"active_version_id":"` + v + `"},"expires_at":"` + expires + `"}`
}

func mustHave(t *testing.T, what string, code int, body string, want int, subs ...string) {
	t.Helper()
	if code != want {
		t.Errorf("%s: %d %s, want %d", what, code, body, want)
		return
	}
	for _, s := range subs {
		if !strings.Contains(body, s) {
			t.Errorf("%s: the answer %s lacks %q", what, body, s)
		}
	}
}

// Law: ApprovalRequest.activation_binds_snapshot. Core stamps resource, record_version and authors (the requester, and the maker of the
// version the input names); a body that names one is refused.
func TestApprovalRequestStamps(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	r := f.make(apBob, "/approval_requests", activateRequest(d, v, inAnHour()))
	rec := f.get(apBob, "/approval_requests/"+r)
	if rec["resource"] != "decision" || rec["status"] != "open" || rec["operation"] != "activate_decision" {
		t.Errorf("the request is %v, want the decision's activate, open", rec)
	}
	if got := f.get(apBob, "/decisions/"+d)["version"]; rec["record_version"] != got {
		t.Errorf("record_version is %v, the decision is at %v", rec["record_version"], got)
	}
	var authors []string
	for _, a := range rec["authors"].([]any) {
		authors = append(authors, a.(string))
	}
	slices.Sort(authors)
	if !slices.Equal(authors, []string{"n-bob", "n-carol"}) {
		t.Errorf("authors are %v, want Bob (the requester) and Carol (who made the version)", authors)
	}
	if in, _ := rec["input"].(map[string]any); in["active_version_id"] != v || len(in) != 1 {
		t.Errorf("input is %v, want the body the run must send", rec["input"])
	}
	for _, field := range []string{`"resource":"user"`, `"record_version":9`, `"authors":["n-bob"]`} {
		body := strings.Replace(activateRequest(d, v, inAnHour()), `{"operation"`, `{`+field+`,"operation"`, 1)
		code, b := f.do(apBob, "POST", "/approval_requests", body)
		mustHave(t, "a body that names "+field, code, b, 400, "generated")
	}
	// a request with no target: the create of a decision, its input prepared and kept
	r2 := f.make(apBob, "/approval_requests", `{"operation":"create_decision","input":{"name":"d2"},"expires_at":"`+inAnHour()+`"}`)
	if rec := f.get(apBob, "/approval_requests/"+r2); rec["record_version"] != nil || rec["resource"] != "decision" {
		t.Errorf("a create has no record_version: %v", rec)
	}
}

// The requests that could never run are refused when they are made.
func TestApprovalRequestRefusals(t *testing.T) {
	t.Parallel()
	dave := `{"key":"no-dave","when":{"all":[{"field":"$request.action","in":["get"]},{"field":"$actor.id","eq":"n-dave"}]},"then":{"effect":"deny"}}`
	tables := openTables()
	tables[0] = table{decision{}, "[" + allowRow + "," + dave + "]"} // Dave reads no decision
	f := apApp(t, tables...)
	d, v := f.setup()
	missing := "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"
	future := inAnHour()
	body := func(op, rest string) string {
		return `{"operation":"` + op + `",` + rest + `"expires_at":"` + future + `"}`
	}
	post := func(tok, b string) (int, string) { return f.do(tok, "POST", "/approval_requests", b) }
	for _, c := range []struct{ name, body, ptr, code string }{
		{"an unknown operation", body("nope", `"input":{},`), "/operation", "unknown_operation"},
		{"a read", body("get_decision", `"record_id":"`+d+`","input":{},`), "/operation", "unknown_operation"},
		{"no record_id", body("activate_decision", `"input":{"active_version_id":"`+v+`"},`), "/record_id", "required"},
		{"a record for a collection", body("create_decision", `"record_id":"`+d+`","input":{"name":"x"},`), "/record_id", "no_target"},
		{"a record that is not there", body("activate_decision", `"record_id":"`+missing+`","input":{"active_version_id":"`+v+`"},`), "/record_id", "unknown_reference"},
		{"a body the operation refuses", body("create_decision", `"input":{},`), "/input", "required"},
		{"a wrong type in the body", body("create_decision", `"input":{"name":5},`), "/input/name", "wrong_type"},
		{"a version that is not stored", body("activate_decision", `"record_id":"`+d+`","input":{"active_version_id":"`+missing+`"},`), "/input/active_version_id", "unknown_reference"},
		{"a body for an operation with none", body("delete_decision", `"record_id":"`+d+`","input":{"x":1},`), "/input", "no_input"},
		{"a past end", `{"operation":"create_decision","input":{"name":"x"},"expires_at":"2020-01-01T00:00:00Z"}`, "/expires_at", "in_past"},
		{"a status that is not open", body("create_decision", `"input":{"name":"x"},"status":"used",`), "/status", "generated"},
	} {
		code, b := post(apBob, c.body)
		mustHave(t, c.name, code, b, 422, c.ptr, c.code)
	}
	// a record the requester cannot read is answered as one that is not there
	_, gone := post(apDave, body("activate_decision", `"record_id":"`+missing+`","input":{"active_version_id":"`+v+`"},`))
	code, unread := post(apDave, body("activate_decision", `"record_id":"`+d+`","input":{"active_version_id":"`+v+`"},`))
	if code != 422 || !strings.Contains(unread, "unknown_reference") || !strings.Contains(gone, "unknown_reference") {
		t.Errorf("a decision Dave cannot read: %d %s; a missing one: %s: want the same answer", code, unread, gone)
	}
}

// Law: ApprovalRequest.cancel_from_open. A client cannot write status but by the action: cancel goes from open, once.
func TestApprovalRequestLife(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	r := f.make(apBob, "/approval_requests", activateRequest(d, v, inAnHour()))
	code, b := f.do(apBob, "PATCH", "/approval_requests/"+r, `{"status":"used"}`, "If-Match", `"1.z0"`) // only core writes used; a PATCH to cancelled is the cancel itself
	mustHave(t, "PATCH status used", code, b, 400, "action_refused")
	code, b = f.do(apBob, "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", `"1.z0"`)
	mustHave(t, "cancel", code, b, 200, `"cancelled"`)
	code, b = f.do(apBob, "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", `"2.z0"`)
	mustHave(t, "a second cancel", code, b, 400, "action_refused")
}

func (f *apFix) vote(tok, r string) (int, string) {
	return f.do(tok, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
}

// newRequest makes a request to activate a version of d, by Bob, and answers its id.
func (f *apFix) newRequest(d, v string) string {
	f.t.Helper()
	return f.make(apBob, "/approval_requests", activateRequest(d, v, inAnHour()))
}

// Law: ApprovalRequest.one_account_one_vote. The account is the actor and the agents it acts through: a person and their agent are one
// vote, an agent acting for two people is one account for both, and two writers at once leave one vote.
func TestOneVotePerAccount(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	r := f.newRequest(d, v)
	code, b := f.vote(apAlice, r)
	mustHave(t, "Alice's vote", code, b, 201)
	code, b = f.vote(apAgentAlice, r)
	mustHave(t, "Alice's agent after Alice", code, b, 422, "one_vote")
	r2 := f.newRequest(d, v)
	code, b = f.vote(apAgentAlice, r2)
	mustHave(t, "the agent for Alice", code, b, 201)
	code, b = f.vote(apAgentBob, r2)
	mustHave(t, "the same agent for Bob", code, b, 422, "one_vote")
	code, b = f.vote(apAlice, r2)
	mustHave(t, "Alice after her agent", code, b, 422, "one_vote")
	code, b = f.vote(apCarol, r2)
	mustHave(t, "another account", code, b, 201)
	// two votes of one account at once: one wins; the other, run again after the conflict, sees it and is refused. A 503 is the bounded refusal
	// of a write PostgreSQL could not serialize within the retry budget (a loaded machine): the client sends it again, as a client would.
	for i := range 5 {
		r := f.newRequest(d, v)
		var wg sync.WaitGroup
		got := make([]int, 2)
		start := make(chan struct{})
		for j, tok := range []string{apAlice, apAgentAlice} {
			wg.Go(func() {
				<-start
				for end := time.Now().Add(pgtest.Patience); ; {
					if got[j], _ = f.vote(tok, r); got[j] != http.StatusServiceUnavailable || time.Now().After(end) {
						return
					}
				}
			})
		}
		close(start)
		wg.Wait()
		slices.Sort(got)
		if !slices.Equal(got, []int{201, 422}) {
			t.Errorf("pair %d: the two votes of one account answered %v, want one 201 and one 422", i, got)
		}
	}
}

// Law: ApprovalRequest.vote_life. A vote is never changed or restored; it is withdrawn while the request is open; a closed request takes none.
func TestVoteLife(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	r := f.newRequest(d, v)
	id := func(tok string) string {
		code, b := f.vote(tok, r)
		var rec struct{ ID string }
		if code != 201 || json.Unmarshal([]byte(b), &rec) != nil {
			t.Fatalf("vote as %s: %d %s", tok, code, b)
		}
		return rec.ID
	}
	a := id(apAgentAlice)
	if code, b := f.do(apAlice, "PATCH", "/approvals/"+a, `{"reason":"x"}`, "If-Match", `"1.z0"`); code != 405 {
		t.Errorf("PATCH of a vote: %d %s, want 405", code, b)
	}
	// Alice withdraws her agent's vote, then votes herself
	if code, b := f.do(apAlice, "DELETE", "/approvals/"+a, "", "If-Match", `"1.z0"`); code != 204 {
		t.Errorf("Alice withdraws her agent's vote: %d %s", code, b)
	}
	if code, b := f.do(apAlice, "POST", "/approvals/"+a+"/restore", "", "If-Match", `"2.z0"`); code != 404 {
		t.Errorf("restore of a withdrawn vote: %d %s, want 404: no such path", code, b)
	}
	b2 := id(apAlice)
	// a cancelled request takes no vote and lets none be withdrawn
	if code, b := f.do(apBob, "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	code, b := f.vote(apCarol, r)
	mustHave(t, "a vote on a cancelled request", code, b, 422, "request_closed")
	code, b = f.do(apAlice, "DELETE", "/approvals/"+b2, "", "If-Match", `"1.z0"`)
	mustHave(t, "a withdrawal after the cancel", code, b, 422, "request_closed")
	// an expired request takes no vote
	short := f.make(apBob, "/approval_requests", activateRequest(d, v, inAnHour()))
	f.expire(short)
	code, b = f.vote(apCarol, short)
	mustHave(t, "a vote on an expired request", code, b, 422, "request_closed")
}

// Law: ApprovalRequest.one_account_one_vote. by_author is the voter's account meeting the authors: Carol made the version, Alice did not.
func TestVoteByAuthor(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	r := f.newRequest(d, v)
	for tok, want := range map[string]bool{apCarol: true, apAlice: false, apAgentBob: true} { // Bob asked: the agent acting for Bob is Bob
		code, b := f.vote(tok, r)
		var rec struct {
			ID       string
			ByAuthor bool `json:"by_author"`
		}
		if code != 201 || json.Unmarshal([]byte(b), &rec) != nil || rec.ByAuthor != want {
			t.Errorf("the vote of %s: %d %s, want by_author %v", tok, code, b, want)
		}
	}
}

// The default tables (R12, case 7b): only a person votes, until the row that says so is removed; and a vote is withdrawn by its own account.
func TestSeedPersonOnlyVote(t *testing.T) {
	t.Parallel()
	f := apApp(t)
	d := f.make(apAlice, "/decisions", `{"name":"d1"}`)
	r := f.make(apBob, "/approval_requests", `{"operation":"patch_decision","record_id":"`+d+`","input":{"title":"t"},"expires_at":"`+inAnHour()+`"}`)
	code, b := f.vote(apAgentAlice, r)
	mustHave(t, "an agent's vote under the shipped table", code, b, 403, "approve-person-only")
	code, b = f.vote("n-alice.person.n-client", r) // a person's token that carries a via: a client acting for the person
	mustHave(t, "a person's vote through a client under the shipped table", code, b, 403, "approve-person-only")
	// the owner puts a table without that row in force
	var list struct {
		Items []struct {
			ID      string
			Version int
		}
	}
	code, b = f.do(apAlice, "GET", "/decisions?name=approvals-access", "")
	if code != 200 || json.Unmarshal([]byte(b), &list) != nil || len(list.Items) != 1 {
		t.Fatalf("the decision approvals-access: %d %s", code, b)
	}
	table := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"owners","when":{"field":"$request.action","in":["get","list","create","delete"]},"then":{"effect":"allow"}}]}`
	v := f.make(apAlice, "/decision_versions", `{"decision_id":"`+list.Items[0].ID+`","table":`+table+`}`)
	code, b = f.do(apAlice, "POST", "/decisions/"+list.Items[0].ID+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", `"`+strconv.Itoa(list.Items[0].Version)+`.z0"`)
	if code != 200 {
		t.Fatalf("activate: %d %s", code, b)
	}
	code, b = f.vote(apAgentAlice, r)
	mustHave(t, "an agent's vote once the row is gone", code, b, 201)
}
