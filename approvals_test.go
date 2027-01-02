// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentum-cloud/z0/internal/testdb"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- approval_cite ----

// The engine binds only a citation that internal/approval verified: a write by its own check, a read by the read-only one. A route that
// neither wraps answers 400 to the header.

// An upload is no write that Cited wraps: it cannot cite a request, whoever's it is.
func TestUploadCitingARequestIsRefused(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, nil, nil, Claim{})
	d, v := f.setup()
	r := f.voted(d, v)
	png := "\x89PNG\r\n\x1a\n"
	code, b := f.do(apBob, "POST", "/claims/receipt/upload", png, "Content-Type", "image/png", "Approval-Request", r)
	mustHave(t, "an upload citing an approved request", code, b, 400, "invalid_header")
	code, b = f.do(apBob, "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
	mustHave(t, "the same upload citing none", code, b, 201)
	if f.status(r) != "open" {
		t.Errorf("the request is %v, want open", f.status(r))
	}
}

// A batch is no write that cites: the header on /batch answers 400 (it would silently bind nothing), and the member of an item is the road.
func TestBatchHeaderCitingARequestIsRefused(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	r := f.voted(d, v)
	item := `{"resource":"decisions","op":"activate","id":"` + d + `","if_match":1,"body":{"active_version_id":"` + v + `"}}`
	code, b := f.do(apBob, "POST", "/batch", `{"operations":[`+item+`]}`, "Approval-Request", r)
	mustHave(t, "a batch whose header cites an approved request", code, b, 400, "invalid_header")
	if f.status(r) != "open" {
		t.Errorf("the request is %v, want open", f.status(r))
	}
}

// A write of another operation that cites an approved request is refused by the check, before its table is asked: the votes are never seen.
func TestAnotherOperationCitingARequestIsRefused(t *testing.T) {
	t.Parallel()
	f := feApp(t, map[string]string{"decision": `{"key":"saw-the-request","when":{"all":[{"field":"$request.action","in":["create"]},{"not":{"field":"$request.approval_request","eq":null}}]},"then":{"effect":"deny"}}`})
	d, v := f.setup()
	r := f.voted(d, v)
	code, b := f.do(apBob, "POST", "/decisions", `{"name":"other"}`, "Approval-Request", r)
	mustHave(t, "a create citing a request for an activation", code, b, 409, "approval_refused")
	if strings.Contains(b, "saw-the-request") {
		t.Errorf("the table of the create saw the request: %s", b)
	}
	if f.status(r) != "open" {
		t.Errorf("the request is %v, want open", f.status(r))
	}
}

// A get that cites a request binds it only when the request is the actor's own, for this resource and this record: otherwise
// $request.approval_request is NULL, the control stays hidden, and the answer is the one of a get that cites nothing.
func TestReadBindsOnlyAVerifiedCitation(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	d2 := f.make(apAlice, "/decisions", `{"name":"d2"}`)
	r := f.voted(d, v) // Bob's request, approved by Alice
	shows := func(tok, id, cite string) bool {
		t.Helper()
		hdr := []string{"Accept", "application/vnd.z0+json"}
		if cite != "" {
			hdr = append(hdr, "Approval-Request", cite)
		}
		code, body := f.do(tok, "GET", "/decisions/"+id, "", hdr...)
		if code != 200 {
			t.Fatalf("GET %s as %s: %d %s", id, tok, code, body)
		}
		var doc struct {
			Controls map[string]any `json:"_controls"`
		}
		_ = json.Unmarshal([]byte(body), &doc)
		_, ok := doc.Controls["activate"]
		return ok
	}
	for _, c := range []struct {
		name, tok, id, cite string
		want                bool
	}{
		{"the author of the request, for its record", apBob, d, r, true},
		{"the author, citing none", apBob, d, "", false},
		{"another actor citing the request", apDave, d, r, false},
		{"the author, for another record", apBob, d2, r, false},
		{"a request that is not there", apBob, d, "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8", false},
	} {
		if got := shows(c.tok, c.id, c.cite); got != c.want {
			t.Errorf("%s: the control activate shown %v, want %v", c.name, got, c.want)
		}
	}
	if code, b := f.run(apBob, d, v, r); code != 200 {
		t.Errorf("the run of the request after the reads: %d %s", code, b)
	}
}

// ---- approval_erase ----

// approvedBale makes Bob's request for the create of a bale of weight 5, with why he asks, has Alice approve it, and has Bob create the bale citing it: the id of
// the request and of the bale.
func approvedBale(t *testing.T, f *apFix) (request, bale string) {
	t.Helper()
	request = f.make(apBob, "/approval_requests", `{"operation":"create_bale","input":{"weight":5},"reason":"Bale for Lan","expires_at":"`+inAnHour()+`"}`)
	if code, b := f.vote(apAlice, request); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	code, b := f.do(apBob, "POST", "/bales", `{"weight":5}`, "Approval-Request", request)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("the approved create: %d %s", code, b)
	}
	return request, rec.ID
}

// Law: Audit.erase_scrubs. The request of a create names no record until the create has made one, so the run
// stamps the id of the record it made into the request's record_id (in its own transaction), and the erase of that record masks the input
// the request holds and takes its reason away; a record not erased leaves its request as it is.
func TestAnApprovedCreateIsMaskedByTheEraseOfItsRecord(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"bale": createNeedsApproval}, map[string]string{"bale": votesInput}, Bale{})
	kept, keptBale := approvedBale(t, f)
	gone, goneBale := approvedBale(t, f)
	for _, r := range []struct{ request, bale string }{{kept, keptBale}, {gone, goneBale}} {
		if got := f.stored(r.request)["record_id"]; got != r.bale {
			t.Fatalf("the used request names %v, want the bale %s it made", got, r.bale)
		}
	}
	if code, b := f.do(apBob, "DELETE", "/bales/"+goneBale, "", "If-Match", `"1.z0"`); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if code, b := f.do(apBob, "POST", "/bales/"+goneBale+"/erase", "", "If-Match", `"2.z0"`); code != 204 {
		t.Fatalf("erase: %d %s", code, b)
	}
	if got := f.stored(gone)["input"]; !jsonEq(got, `{"weight":{"changed":true}}`) {
		t.Errorf("the input of the erased bale's request is %v, want it masked", got)
	}
	if got := f.stored(kept)["input"]; !jsonEq(got, `{"weight":5}`) {
		t.Errorf("the input of the request of a bale that was not erased is %v, want it as it was", got)
	}
	if got, other := f.stored(gone)["reason"], f.stored(kept)["reason"]; got != nil || other != "Bale for Lan" {
		t.Errorf("the reasons are %v and %v, want none of the erased bale's and the other as it was", got, other)
	}
}

// jsonEq says whether got, a stored member, is the JSON want.
func jsonEq(got any, want string) bool {
	var w any
	_ = json.Unmarshal([]byte(want), &w) // marshalling both sorts the keys
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(w)
	return string(a) == string(b)
}

// ---- approval_hidden ----

// PinVault has a Secret member: its pin is write-only, and no answer holds it.
type PinVault struct{ Schema }

func (PinVault) Plural() string { return "pin_vaults" }
func (PinVault) Fields() []Field {
	return []Field{String("label").MaxLen(40).Optional(), String("pin").MaxLen(40).Optional().Secret()}
}

// Notary's Hook answers, in its note, whether the rules let Dave create a decision and a notary: two questions asked inside the write.
type Notary struct{ Schema }

func (Notary) Plural() string  { return "notaries" }
func (Notary) Fields() []Field { return []Field{String("note").MaxLen(40).Optional()} }
func (Notary) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		dave := Principal{Actor: "n-dave", Kind: KindPerson}
		d := Allowed(ctx, Request{Resource: "decision", Op: OpCreate, New: map[string]any{"name": "x"}}, dave) == nil
		n := Allowed(ctx, Request{Resource: "notary", Op: OpCreate, New: map[string]any{}}, dave) == nil
		rec["note"] = fmt.Sprintf("%v,%v", d, n)
		return nil
	}
}

const daveNeedsRequest = `{"key":"dave-needs-request","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$actor.id","eq":"n-dave"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`

// request makes Bob's request for op on record (body of its input given as JSON) and answers the status and the answer.
func (f *apFix) request(op, record, input string) (int, string) {
	rec := ""
	if record != "" {
		rec = `"record_id":"` + record + `",`
	}
	return f.do(apBob, "POST", "/approval_requests", `{"operation":"`+op+`",`+rec+`"input":`+input+`,"expires_at":"`+inAnHour()+`"}`)
}

// stored is the request r as the store holds it, raw, read as a write reads it: its sealed secrets opened.
func (f *apFix) stored(r string) model.Record {
	f.t.Helper()
	var rec model.Record
	err := f.a.store.Do(f.t.Context(), func(tx model.Tx) (err error) {
		rec, _, err = tx.Get("approval_request", r)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return rec
}

func approvalIDOf(t *testing.T, body string) string {
	t.Helper()
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); err != nil || rec.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return rec.ID
}

// Law: Secret.outputs_independent_of_secrets. A request names a Secret member in its input: no stored value, no answer (get, list, the
// create's own) holds the value or its digest; the input shows only that the member is set. A run of the same value passes and marks the
// request used; a run of another value, or of the member left out, is a 409.
func TestApprovalInputHoldsNoSecret(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, nil, nil, PinVault{})
	const pin = "TOPSECRET-123"
	l := f.make(apBob, "/pin_vaults", `{"label":"a","pin":"first"}`)
	code, b := f.request("patch_pin_vault", l, `{"pin":"`+pin+`","label":"b"}`)
	mustHave(t, "a request naming a Secret member", code, b, 201, `"pin":true`, `"label":"b"`)
	r := approvalIDOf(t, b)
	digest := model.DigestHex(`"` + pin + `"`)
	answers := []string{b}
	for _, tok := range []string{apBob, apAlice, apDave} {
		_, got := f.do(tok, "GET", "/approval_requests/"+r, "")
		_, list := f.do(tok, "GET", "/approval_requests", "")
		answers = append(answers, got, list)
	}
	for _, a := range answers {
		if strings.Contains(a, pin) || strings.Contains(a, digest) || strings.Contains(a, `"secrets"`) {
			t.Errorf("an answer holds the secret, its digest or the member that keeps it: %s", a)
		}
	}
	rec := f.stored(r)
	if raw, _ := json.Marshal(rec); strings.Contains(string(raw), pin) {
		t.Errorf("the stored request holds the clear value: %s", raw)
	}
	if got := rec["secrets"].(map[string]any)["pin"]; got != digest {
		t.Errorf("the stored digest is %v, want core's digest of the value", got)
	}
	patch := func(body string) (int, string) {
		return f.do(apBob, "PATCH", "/pin_vaults/"+l, body, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/pin_vaults/"+l)["version"]), "Approval-Request", r)
	}
	code, b = patch(`{"pin":"another","label":"b"}`)
	mustHave(t, "a run of another value", code, b, 409, "approval_refused")
	code, b = patch(`{"label":"b"}`)
	mustHave(t, "a run with the member left out", code, b, 409, "approval_refused")
	if f.status(r) != "open" {
		t.Errorf("refused runs left the request %v, want open", f.status(r))
	}
	code, b = patch(`{"pin":"` + pin + `","label":"b"}`)
	mustHave(t, "a run of the same value", code, b, 200)
	if f.status(r) != "used" {
		t.Errorf("the request is %v after its run, want used", f.status(r))
	}
	// a create of a collection keeps its Secret member the same way
	code, b = f.request("create_pin_vault", "", `{"pin":"`+pin+`"}`)
	mustHave(t, "a request for a create", code, b, 201, `"pin":true`)
	if strings.Contains(b, pin) {
		t.Errorf("the answer holds the secret: %s", b)
	}
}

// The secrets of a request are sealed at rest, as every Secret is: the column holds neither the digest
// nor JSON, and opens with the key at the request's own address to the digests. A request that hides a member but holds no secrets entry
// for it (its secrets sealed with no entry for the member, or put to NULL, by SQL) is refused at the run, 409, with the right value too.
// A wrong value is a 409 as before: TestApprovalInputHoldsNoSecret.
// Law: Sealed.dump_opens_nothing
// Law: Sealed.no_kek_fails_closed
func TestApprovalSecretsAreSealed(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, nil, nil, PinVault{})
	const pin = "SEALED-PIN-9"
	l := f.make(apBob, "/pin_vaults", `{"label":"a","pin":"first"}`)
	code, b := f.request("patch_pin_vault", l, `{"pin":"`+pin+`"}`)
	mustHave(t, "a request naming a Secret member", code, b, 201, `"pin":true`)
	r := approvalIDOf(t, b)
	digest := model.DigestHex(`"` + pin + `"`)
	var raw string
	f.rawDo(func(tx pgx.Tx) error {
		return tx.QueryRow(f.t.Context(), `SELECT secrets FROM approval_requests WHERE id = $1`, r).Scan(&raw)
	})
	if strings.Contains(raw, digest) || json.Valid([]byte(raw)) {
		t.Errorf("the stored secrets are not sealed: %s", raw)
	}
	if p, _, err := testKeys.Open(model.ResApprovalRequest, "secrets", r, raw); err != nil || !jsonEq(json.RawMessage(p), `{"pin":"`+digest+`"}`) {
		t.Errorf("the secrets open to %s %v", p, err)
	}
	noEntry, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", r, map[string]any{}) // sealed at its own address, with no entry for pin
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		v    any
	}{{"a sealed secrets with no entry for the member", noEntry}, {"a NULL secrets", nil}} {
		f.rawDo(func(tx pgx.Tx) error {
			_, err := tx.Exec(f.t.Context(), `UPDATE approval_requests SET secrets = $2 WHERE id = $1`, r, c.v)
			return err
		})
		code, b = f.do(apBob, "PATCH", "/pin_vaults/"+l, `{"pin":"`+pin+`"}`, "If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, "/pin_vaults/"+l)["version"]), "Approval-Request", r)
		mustHave(t, "a run of a request with "+c.name, code, b, 409, "approval_refused")
	}
}

// Law: ApprovalRequest.never_widens. The citation a write verified binds for that write's resource and principal alone: a question a Hook
// asks inside it for another principal, for another resource, or for another record meets $request.approval_request NULL, so a row that
// denies it without a citation still denies it.
func TestCitationBindsOnlyForItsOwnResourceAndPrincipal(t *testing.T) {
	t.Parallel()
	row := map[string]string{"decision": daveNeedsRequest, "notary": daveNeedsRequest}
	f := feAppWith(t, apVerify, row, nil, Notary{})
	if code, b := f.do(apDave, "POST", "/decisions", `{"name":"d"}`); code != 403 {
		t.Fatalf("Dave's own create without a citation: %d %s, want 403", code, b)
	}
	code, b := f.request("create_notary", "", `{}`)
	mustHave(t, "a request for a create of a notary", code, b, 201)
	r := approvalIDOf(t, b)
	code, b = f.do(apBob, "POST", "/notaries", `{}`, "Approval-Request", r)
	mustHave(t, "the cited create", code, b, 201, `"note":"false,false"`)
}

// Courier's Hook answers, in its note, whether the rules let Bob (the principal of the write) patch the stored courier named in other: a
// question about another record of the same resource, asked inside a create.
type Courier struct{ Schema }

func (Courier) Plural() string { return "couriers" }
func (Courier) Fields() []Field {
	return []Field{String("other").MaxLen(40).Optional(), String("note").MaxLen(40).Optional()}
}
func (Courier) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		other, _ := rec["other"].(string)
		if req.Op != OpCreate || other == "" {
			return nil
		}
		bob := Principal{Actor: "n-bob", Kind: KindPerson}
		q := Request{Resource: "courier", Op: OpPatch, Old: map[string]any{"id": other}, New: map[string]any{"note": "x"}}
		rec["note"] = fmt.Sprintf("%v", Allowed(ctx, q, bob) == nil)
		return nil
	}
}

// Law: ApprovalRequest.never_widens. The citation of a collection operation (a create: no record) binds no question about a stored record of
// the same resource that a Hook asks inside it, for the same principal: $request.approval_request is NULL there.
func TestCollectionCitationBindsNoStoredRecord(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"courier": `{"key":"patch-needs-request","when":{"all":[{"field":"$request.action","in":["patch"]},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`}, nil, Courier{})
	w := f.make(apBob, "/couriers", `{}`)
	in := `{"other":"` + w + `"}`
	code, b := f.request("create_courier", "", in)
	mustHave(t, "a request for a create of a courier", code, b, 201)
	r := approvalIDOf(t, b)
	code, b = f.do(apBob, "POST", "/couriers", in, "Approval-Request", r)
	mustHave(t, "the cited create", code, b, 201, `"note":"false"`)
}

// Law: ApprovalRequest.one_account_one_vote. A caller no row lets vote is told the same whatever the request is: one that is not there, one
// that is open, one that is cancelled.
func TestVoteAnswersACallerTheTableRefusesTheSameWhateverTheRequestIs(t *testing.T) {
	t.Parallel()
	f := feApp(t, map[string]string{"approval": `{"key":"no-dave","when":{"field":"$actor.id","eq":"n-dave"},"then":{"effect":"deny"}}`})
	d, v := f.setup()
	open := f.newRequest(d, v)
	cancelled := f.newRequest(d, v)
	if code, b := f.do(apBob, "POST", "/approval_requests/"+cancelled+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	for name, r := range map[string]string{"missing": "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8", "open": open, "cancelled": cancelled} {
		code, b := f.vote(apDave, r)
		if code != 403 {
			t.Errorf("Dave's vote on a request that is %s: %d %s, want 403", name, code, b)
		}
	}
	// a withdrawal by a caller the table refuses is refused by the table as well, once the request is closed too
	code, b := f.vote(apAlice, open)
	mustHave(t, "Alice's vote", code, b, 201)
	id := approvalIDOf(t, b)
	if code, b = f.do(apBob, "POST", "/approval_requests/"+open+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	code, b = f.do(apDave, "DELETE", "/approvals/"+id, "", "If-Match", `"1.z0"`)
	mustHave(t, "a withdrawal by Dave of a vote on a cancelled request (the table hides the vote from Dave)", code, b, 404)
}

// A get that cites a request binds it only for the record it names and for the principal that made it (actor, via and kind); a list has no
// record and binds none.
func TestReadBindingIsOneRecordAndOnePrincipal(t *testing.T) {
	t.Parallel()
	f := feApp(t, map[string]string{"decision": `{"key":"bob-reads-bound","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"n-bob"},{"field":"$request.approval_request","ne":null}]},"then":{"effect":"deny"}}`})
	d, v := f.setup()
	d2 := f.make(apAlice, "/decisions", `{"name":"d2"}`)
	r := f.voted(d, v)
	for _, c := range []struct {
		name, tok, path, cite string
		want                  int
	}{
		{"Bob citing his request for its record: bound, so the row denies", apBob, "/decisions/" + d, r, 403},
		{"Bob citing none", apBob, "/decisions/" + d, "", 200},
		{"Bob's list citing it: no record, binds none", apBob, "/decisions", r, 200},
		{"Bob, for another record: not bound", apBob, "/decisions/" + d2, r, 200},
		{"Bob's agent (the same actor, another kind and via): not bound", apAgentBob, "/decisions/" + d, r, 200},
	} {
		var hdr []string
		if c.cite != "" {
			hdr = []string{"Approval-Request", c.cite}
		}
		if code, b := f.do(c.tok, "GET", c.path, "", hdr...); code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, code, b, c.want)
		}
	}
}

// The record of a request is stored in its canonical form (lower case), the form a run's route gives, so a request made with an upper-case id
// can be run.
func TestRequestRecordIDIsCanonical(t *testing.T) {
	t.Parallel()
	f := feApp(t, nil)
	d, v := f.setup()
	code, b := f.do(apBob, "POST", "/approval_requests", `{"operation":"activate_decision","record_id":"`+strings.ToUpper(d)+`","input":{"active_version_id":"`+v+`"},"expires_at":"`+inAnHour()+`"}`)
	mustHave(t, "a request for an upper-case record id", code, b, 201, `"record_id":"`+d+`"`)
	r := approvalIDOf(t, b)
	if code, b = f.vote(apAlice, r); code != 201 {
		t.Fatalf("vote: %d %s", code, b)
	}
	code, b = f.run(apBob, d, v, r)
	mustHave(t, "the run of it", code, b, 200)
}

// ---- approval_request ----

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
	after(t, a.Close)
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
	do := f.a.store.Do
	if s, ok := f.a.store.(interface {
		ControlWrite(context.Context, func(model.Tx) error) error
	}); ok {
		do = s.ControlWrite
	}
	if err := do(f.t.Context(), func(tx model.Tx) error {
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

// The reason of a request is its requester's own: kept as it was sent, of 500 characters at most, never changed, and in nothing that a run is held
// against, so the same run passes with one, with another and with none.
func TestTheReasonOfARequestDecidesNothing(t *testing.T) {
	t.Parallel()
	f := apApp(t, openTables()...)
	d, v := f.setup()
	with := func(reason string) string {
		return strings.Replace(activateRequest(d, v, inAnHour()), `{"operation"`, `{"reason":`+reason+`,"operation"`, 1)
	}
	code, b := f.do(apBob, "POST", "/approval_requests", with(`"`+strings.Repeat("x", 501)+`"`))
	mustHave(t, "a reason of 501 characters", code, b, 400, "/reason", "too_long")
	r := f.make(apBob, "/approval_requests", with(`"Early, to keep the price"`))
	rec := f.get(apAlice, "/approval_requests/"+r)
	if rec["reason"] != "Early, to keep the price" || rec["created_by"] != "n-bob" {
		t.Errorf("whoever votes reads %v", rec)
	}
	if in, _ := rec["input"].(map[string]any); len(in) != 1 {
		t.Errorf("the reason is in the input: %v", rec["input"])
	}
	code, b = f.do(apBob, "PATCH", "/approval_requests/"+r, `{"reason":"another"}`, "If-Match", `"1.z0"`)
	mustHave(t, "a reason changed", code, b, 400, "immutable")
	for i, reason := range []string{`"Early, to keep the price"`, `"Nobody should"`, `null`} {
		d := f.make(apAlice, "/decisions", fmt.Sprintf(`{"name":"own-%d"}`, i))
		v := f.make(apCarol, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
		r := f.make(apBob, "/approval_requests", strings.Replace(activateRequest(d, v, inAnHour()), `{"operation"`, `{"reason":`+reason+`,"operation"`, 1))
		code, b := f.do(apBob, "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", `"1.z0"`, "Approval-Request", r)
		mustHave(t, "the run of a request with the reason "+reason, code, b, 200, v)
		if got := f.get(apBob, "/approval_requests/"+r)["status"]; got != "used" {
			t.Errorf("the request with the reason %s is %v after its run", reason, got)
		}
	}
	// a yes has a reason of its own, as a no has
	code, b = f.do(apAlice, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve","reason":"As we said"}`)
	mustHave(t, "a yes with a reason", code, b, 201, "As we said")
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

// A client cannot write status but by the action: cancel goes from open, once.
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
	code, b = f.vote("n-alice.agent.n-y", r2)
	mustHave(t, "a different agent for Alice", code, b, 422, "one_vote")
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

// A vote is never changed or restored; it is withdrawn while the request is open; a closed request takes none.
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

// The default tables: only a person votes, until the row that says so is removed; and a vote is withdrawn by its own account.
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

// ownedApp is an app with core's first tables, whose owners are n-alice, n-bob and n-carol, over the verifier v (none: no sign-in at all).
func ownedApp(t *testing.T, v Verifier, opts ...Option) *apFix {
	t.Helper()
	if v != nil {
		opts = append(opts, WithAuth(authRes, v, "https://idp.example.com"))
	}
	schemas := []Interface{Bare{}}
	a, err := newEnv(envOf("Z0_OWNER", "n-alice,n-bob,n-carol"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &apFix{t, a}
}

// putInForce is a parent whose activate puts a version in force: what makes one, and the versions of it.
var putInForce = []struct{ parents, versions, operation, version string }{
	{"/decisions", "/decision_versions", "activate_decision", `{"decision_id":"%s","table":` + emptyTable + `}`},
	{"/flows", "/flow_versions", "activate_flow", `{"flow_id":"%s","definition":{"steps":[{"stepId":"a","delay":"1h"}]}}`},
}

// Core's first tables: an owner in person puts a table or a flow in force at once, as ever. Whoever acts for an owner and is no person (an agent, a
// key, a service, a person's token through a client) needs the yes of a person on the request it cites. The
// owner whose agent it is may give it; a no, a yes for another version and the agent's own vote are none, and the batch asks the same.
func TestAnActivationAskedByNoPersonWaitsForAPerson(t *testing.T) {
	t.Parallel()
	f := ownedApp(t, apVerify)
	const row = `"a-person-confirms"`
	for _, c := range putInForce {
		d := f.make(apAlice, c.parents, `{"name":"d1"}`)
		v := f.make(apAgentAlice, c.versions, fmt.Sprintf(c.version, d)) // an agent drafts
		v2 := f.make(apAgentAlice, c.versions, fmt.Sprintf(c.version, d))
		activate := func(tok, version, cite string) (int, string) {
			hdr := []string{"If-Match", fmt.Sprintf(`"%v.z0"`, f.get(apAlice, c.parents+"/"+d)["version"])}
			if cite != "" {
				hdr = append(hdr, "Approval-Request", cite)
			}
			return f.do(tok, "POST", c.parents+"/"+d+"/activate", `{"active_version_id":"`+version+`"}`, hdr...)
		}
		for what, tok := range map[string]string{"an agent": apAgentAlice, "a key": "n-alice.agent", "a service": "n-alice.service", "a client with a person's token": "n-alice.person.n-x"} {
			code, b := activate(tok, v, "")
			mustHave(t, c.operation+" by "+what, code, b, 403, row)
		}
		item := `{"operations":[{"resource":"` + c.parents[1:] + `","op":"activate","id":"` + d + `","if_match":1,"body":{"active_version_id":"` + v + `"}}]}`
		code, b := f.do(apAgentAlice, "POST", "/batch", item)
		mustHave(t, c.operation+" in a batch", code, b, 403, row)

		r := f.make(apAgentAlice, "/approval_requests", `{"operation":"`+c.operation+`","record_id":"`+d+`","input":{"active_version_id":"`+v+`"},"expires_at":"`+inAnHour()+`"}`)
		code, b = f.vote(apAgentAlice, r)
		mustHave(t, "the agent's own vote", code, b, 403, "approve-person-only")
		if code, b = f.do(apBob, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"reject"}`); code != 201 {
			t.Fatalf("Bob's no: %d %s", code, b)
		}
		code, b = activate(apAgentAlice, v, r)
		mustHave(t, c.operation+" on a no", code, b, 403, row)
		if code, b = f.vote(apAlice, r); code != 201 || !strings.Contains(b, `"by_author":true`) { // her agent asked, so she is an author: her yes counts
			t.Fatalf("Alice's yes: %d %s", code, b)
		}
		code, b = activate(apAgentAlice, v2, r)
		mustHave(t, c.operation+" of another version", code, b, 409, "approval_refused")
		code, b = activate(apAgentAlice, v, r)
		mustHave(t, c.operation+" on Alice's yes", code, b, 200, v)
		code, b = activate(apAlice, v2, "")
		mustHave(t, c.operation+" by Alice in person", code, b, 200, v2)
	}
}

// The same rows over /mcp, where whoever signs in is an agent, and in a handler: its write is refused whoever it is for, though a row of the app admits it.
func TestNoRoadGoesRoundThePersonWhoConfirms(t *testing.T) {
	t.Parallel()
	h, reg := plugHandler(Handler{Name: "helper"})
	admits := seedOf(coreWithRows(t, `{"name":"helper-decisions","resource":"decision","table":{"rows":[
		{"key":"helper","when":{"all":[{"field":"$request.handler","eq":"helper"},{"field":"$request.action","in":["get","activate"]}]},"then":{"effect":"allow"}}]}}`))
	f := ownedApp(t, apBoth, reg, admits)
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	d, v := f.setup()
	cs := mcpAs(t, ts.URL, apAlice)
	run := map[string]any{"href": hrefOf(t, cs, "/decisions") + "/" + d, "control": "activate", "input": map[string]any{"active_version_id": v}, "version": 1}
	if text, isErr := tool(t, cs, "run", run); !isErr || !strings.Contains(text, "not offered now") {
		t.Errorf("an activation over /mcp: %v %s", isErr, text)
	}

	// the one road there is, to its end: the agent asks, the owner says yes in person, and the agent's run cites it
	made, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/approval_requests"), "control": "create", "input": map[string]any{
		"operation": "activate_decision", "record_id": d, "input": map[string]any{"active_version_id": v}, "expires_at": inAnHour()}})
	var asked struct{ Document struct{ ID string } }
	if err := json.Unmarshal([]byte(made), &asked); err != nil || isErr || asked.Document.ID == "" {
		t.Fatalf("the agent asks for the yes: %v %s", isErr, made)
	}
	run["approval_request"] = asked.Document.ID
	if text, isErr := tool(t, cs, "run", run); !isErr {
		t.Errorf("a run on a request nobody has answered: %s", text)
	}
	if code, b := f.vote(apAlice, asked.Document.ID); code != 201 {
		t.Fatalf("Alice's yes: %d %s", code, b)
	}
	if text, isErr := tool(t, cs, "run", run); isErr || !strings.Contains(text, `"status":200`) {
		t.Errorf("the run that cites Alice's yes: %v %s", isErr, text)
	}
	d = f.make(apAlice, "/decisions", `{"name":"d2"}`)
	v = f.make(apCarol, "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)
	alice := Principal{Actor: "n-alice", Kind: KindPerson}
	agent := Principal{Actor: "n-alice", Kind: KindAgent, Via: "n-x"}
	for what, as := range map[string]Authority{
		"the handler as itself":       AsHandler(h),
		"the handler for an agent":    AsHandlerFor(h, agent),
		"code that acts for an agent": As(agent),
		"the handler for a person":    AsHandlerFor(h, alice),
		"code that acts for a person": As(alice),
	} {
		err := Do(f.a.Context(t.Context()), as, func(tx Tx) error {
			_, err := tx.Action("decision", d, "activate", map[string]any{"active_version_id": v})
			return err
		})
		if !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), onlyRequests) {
			t.Errorf("%s: %v, want it refused: only a request writes a rule", what, err)
		}
	}
	if code, b := f.run(apAlice, d, v, ""); code != 200 {
		t.Errorf("Alice in person, by a request: %d %s", code, b)
	}
}

// A caller of no kind is not asked for a yes: in an app with no sign-in nobody could give it, and its owner would be shut out. The table cannot see
// whether other callers have a kind, so a token of no kind activates beside persons too (docs/policy-reference.md says what follows).
func TestAnOwnerOfAnAppWithNoSignInActivates(t *testing.T) {
	t.Parallel()
	f := ownedApp(t, nil)
	as := func(want int, method, path, body string, hdr ...string) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		f.a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "n-alice")))
		var rec map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		return rec
	}
	d, _ := as(201, "POST", "/decisions", `{"name":"d1"}`)["id"].(string)
	v, _ := as(201, "POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+emptyTable+`}`)["id"].(string)
	as(200, "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", `"1.z0"`)

	g := ownedApp(t, apVerify)
	d, v = g.setup()
	code, b := g.do("n-alice.none", "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", `"1.z0"`)
	mustHave(t, "an activation with a token of no kind", code, b, 200)
}

// ---- approval_run ----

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
	return []Option{FixtureTables(b)}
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
	after(t, a.Close)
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

// Case 3: a hand-over of the owners cancels every open request, so a run that cites one is refused.
func TestHandOverCancelsRequests(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Bare{}}
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com")}
	poolOption := pgStore(t, schemas, opts...)
	start := func(owners string) *apFix {
		env := func(k string) string {
			if k == "Z0_OWNER" {
				return owners
			}
			return os.Getenv(k)
		}
		a, err := newEnv(env, schemas, append([]Option{poolOption}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		after(t, a.Close)
		return &apFix{t, a}
	}
	f := start("n-alice,n-bob,n-carol")
	d, v := f.setup()
	r := f.newRequest(d, v)
	pool := newConfig([]Option{poolOption}).pool
	var business string
	if err := pool.QueryRow(t.Context(), `INSERT INTO approval_requests (id,version,created_at,updated_at,operation,resource,input,authors,expires_at,status) VALUES(gen_random_uuid(),1,now(),now(),'create_bare','bare','{}','[]',now()+interval '1 hour','open') RETURNING id::text`).Scan(&business); err != nil {
		t.Fatal(err)
	}
	f = start("n-alice,n-dave")
	var status string
	if err := pool.QueryRow(t.Context(), "SELECT status FROM approval_requests WHERE id=$1", business).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("business request after hand-over: %s %v", status, err)
	} // the hand-over (the first app is an old replica now)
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

// Case 2, the refund an agent proposes: Alice's agent asks to set a weight (the amount) of parcel A to 500; Alice, a person and an author of the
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

// A version the requester cannot read is answered as one that is not stored, before the raw row is read for its maker.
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

// The check of one vote an account reads every vote of the request, not the first page: Alice's vote is the 201st.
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

// Sluice is a record whose open move writes a deed through the Writer, as its Hook: the inner write is no run of the request.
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
		_, err := WriterFrom(ctx).Create("deed", map[string]any{"note": "inner"})
		return err
	}
}

// bobNeedsCite denies Bob's create of a deed that cites no request.
const bobNeedsCite = `{"key":"bob-needs-cite","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$actor.id","eq":"n-bob"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`

// A citation binds the outer request alone: the deed a Hook writes through the Writer is judged with $request.approval_request NULL,
// whatever the run cites. Without the row, the run commits and uses the request; with it, the inner write is refused and everything rolls back.
func TestCitationBindsOuterOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		extra map[string]string
		want  int
	}{{"no row", nil, 200}, {"a row that asks a citation", map[string]string{"deed": bobNeedsCite}, 403}} {
		f := feAppWith(t, apVerify, c.extra, nil, Sluice{}, Deed{})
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
		if code, b := f.do(apBob, "POST", "/deeds", `{"note":"direct"}`); c.extra != nil && code != 403 {
			t.Errorf("%s: Bob's own create of a deed: %d %s, want 403", c.name, code, b)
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

// Four-eyes binds to what the write makes: a request for a PUT that leaves a defaulted field out seals the Default in its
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
		after(t, pool.Close)
		a, err := newEnv(os.Getenv, []Interface{Bare{}, c}, append([]Option{WithPool(pool)}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		after(t, a.Close)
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

// Four-eyes binds to what the write makes: Sluice's status, which open moves, gets its Default (closed) from the PUT, by
// the caller's mask, when the body leaves it out. A request for a PUT whose input leaves it out is refused 422 required at /input/status, so
// the approved run cannot close an opened sluice that no sealed member shows; named, the value is sealed and the approved PUT stores it.
func TestAReplacesInputNamesAGuardedDefault(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"sluice": putNeedsApproval}, map[string]string{"sluice": votesInput}, Sluice{}, Deed{})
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
	after(t, ts.Close)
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

// A token that may not find or make a request is told what the scope is for and which ones asking takes, and those are enough to ask, to look and to run. A scope of
// anything else is named alone, as before.
func TestATokenThatMayNotAskForAnApprovalIsToldWhatItNeeds(t *testing.T) {
	t.Parallel()
	const asks = "An approval_request asks for a write that waits for the yes of a person: a token that asks for one needs approval_requests:list, approval_requests:create and approval_requests:read"
	var scopes atomic.Value
	verify := func(ctx context.Context, tok string) (Principal, error) {
		p, err := apBoth(ctx, tok)
		if tok == apBob {
			p.CheckScopes, p.Scopes = true, strings.Fields(scopes.Load().(string))
		}
		return p, err
	}
	scopes.Store("bales:list bales:create approval_requests:create")
	f := feAppWith(t, verify, map[string]string{"bale": createNeedsApproval}, map[string]string{"bale": votesInput}, Bale{})
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, apBob)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href, requests := hrefOf(t, cs, "/bales"), hrefOf(t, cs, "/approval_requests")
	ask := map[string]any{"href": requests, "control": "create", "input": map[string]any{"operation": "create_bale", "input": map[string]any{"weight": 5}, "expires_at": inAnHour()}}
	got := refusedRun(t, cs, ask)
	if detail, _ := got.Document["detail"].(string); got.Document["scope"] != "approval_requests:list" || !strings.Contains(detail, asks) {
		t.Errorf("an agent that may not find the requests: %v", got.Document)
	}
	scopes.Store("bales:list approval_requests:list")
	code, b := f.do(apBob, "POST", "/approval_requests", `{"operation":"create_bale","input":{"weight":5},"expires_at":"`+inAnHour()+`"}`)
	mustHave(t, "a token that may not make one", code, b, 403, `"scope":"approval_requests:create"`, asks)
	if code, b = f.do(apBob, "POST", "/bales", `{"weight":5}`); code != 403 || strings.Contains(b, "approval_requests:") {
		t.Errorf("a write that is no request: %d %s", code, b)
	}

	scopes.Store("bales:list bales:create approval_requests:list approval_requests:create approval_requests:read")
	made, isErr := tool(t, cs, "run", ask)
	var created struct{ Document struct{ ID string } }
	if err := json.Unmarshal([]byte(made), &created); err != nil || isErr || created.Document.ID == "" {
		t.Fatalf("with the scopes that were named: %v %s", isErr, made)
	}
	r := created.Document.ID
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": requests + "/" + r}); isErr {
		t.Errorf("the agent looks at its request: %s", text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"weight": 5}, "approval_request": r}); isErr || !strings.Contains(text, `"status":201`) {
		t.Errorf("the run of what was approved: %v %s", isErr, text)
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
	after(t, ts.Close)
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
	if !isErr || !strings.Contains(text, "not offered now") || !strings.Contains(text, "does not have their votes yet") {
		t.Fatalf("a run on an unvoted request: %v %s", isErr, text)
	}
	if text, isErr = tool(t, cs, "run", args("")); !isErr || !strings.Contains(text, "waits for the approval of others") || !strings.Contains(text, "with operation activate_decision") {
		t.Errorf("a run that cites nothing, of an action that waits: %v %s; want what to do", isErr, text)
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

// ---- approval_waits ----

// Waiver keeps its writers. hold is never empty, later may be, and a table hides either from a reader.
type Waiver struct{ Schema }

func (Waiver) Fields() []Field {
	return []Field{Enum("status").Values("draft", "approved", "declined").Default("draft").Strict(), Int("amount").Optional(), Bool("hold").Default(false),
		Bool("later").Optional(), String("owner").MaxLen(40).Optional()}
}
func (Waiver) Writers() bool { return true }
func (Waiver) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("draft"), Act("settle").Input("amount"), Act("reopen").Sets("status", "draft").From("approved"),
		Act("decline").Sets("status", "declined").From("draft").Input("amount")}
}

// Clerk says who is a clerk, as a membership does: a table counts the records of the caller.
type Clerk struct{ Schema }

func (Clerk) Fields() []Field {
	return []Field{String("who").MaxLen(40).Filter(), Bool("lead").Default(false), Int("rank").Default(0), String("team").MaxLen(20).Optional().Filter(), Bool("review").Optional(),
		String("boss").MaxLen(40).Optional().Filter()}
}

// Rumour is a record that nobody but n-dave reads.
type Rumour struct{ Schema }

func (Rumour) Fields() []Field { return []Field{String("name").MaxLen(20)} }

// waitsVerify is apVerify with a sign-in by password for n-eve, a checked token with no scope to approve for n-fay, and one with none to read for n-gus.
func waitsVerify(ctx context.Context, tok string) (Principal, error) {
	p, err := apVerify(ctx, tok)
	switch p.Actor {
	case "n-eve":
		p.Claims = map[string]any{"token_kind": "access", "amr": []string{"pwd"}, "auth_time": time.Now().Unix()}
	case "n-fay":
		p.Scopes = []string{"waivers:read"}
	case "n-gus":
		p.Scopes = []string{"waivers:create", "waivers:update", "waivers:approve"}
	}
	return p, err
}

const (
	waEveryone = `{"key":"everyone","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	// waMasked shows no hold, no later and no owner to a reader, and allows everything else.
	waMasked = `{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["status","amount","created_by"]}},` +
		`{"key":"writes","when":{"field":"$request.action","not_in":["get","list"]},"then":{"effect":"allow"}}`
	waVotes = `{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}`
)

// waDeny is a deny row of the approve; waAllow an allow row of it.
func waDeny(key, when string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","eq":"approve"},` + when + `]},"then":{"effect":"deny"}}`
}
func waAllow(key, when string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","eq":"approve"},` + when + `]},"then":{"effect":"allow"}}`
}

func waLacks(n int) string {
	return `{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":` + strconv.Itoa(n) + `}]}`
}

// waCount is an input that counts the records of a resource, and waCounted the votes with what else they are counted by.
func waCount(name, resource, where string) string {
	return `{"name":"` + name + `","value":{"count":{"resource":"` + resource + `","where":` + where + `}}}`
}
func waCounted(more string) string { return waCount("votes", "approval", `{"all":[`+waVotes+more+`]}`) }

// waFix is an app of waivers and clerks whose tables a test changes.
type waFix struct {
	*apFix
	decisions map[string]string // by resource
}

func waApp(t *testing.T) waFix {
	t.Helper()
	schemas := []Interface{Waiver{}, Clerk{}, Rumour{}}
	opts := append([]Option{WithAuth(authRes, waitsVerify, "https://idp.example.com"), WithAnonymous()}, seedTables(append(openTables(), table{Waiver{}, allowAll()}, table{Clerk{}, allowAll()},
		table{Rumour{}, `[{"key":"dave","when":{"field":"$actor.id","eq":"n-dave"},"then":{"effect":"allow"}}]`})...)...)
	one := pgStoreWith(t, func(c *pgxpool.Config) { c.MaxConns = 1 }, schemas, opts...) // a question asked on a second connection would wait for ever
	a, err := newEnv(os.Getenv, schemas, append([]Option{one}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := waFix{&apFix{t, a}, map[string]string{}}
	var list struct {
		Items []struct{ ID, Resource string }
	}
	if code, b := f.do(apDave, "GET", "/decisions", ""); code != 200 || json.Unmarshal([]byte(b), &list) != nil {
		t.Fatalf("the decisions: %d %s", code, b)
	}
	for _, d := range list.Items {
		f.decisions[d.Resource] = d.ID
	}
	return f
}

// rules puts a table in force.
func (f waFix) rules(resource, inputs string, rows ...string) {
	f.t.Helper()
	d := f.decisions[resource]
	v := f.make(apDave, "/decision_versions", `{"decision_id":"`+d+`","table":{"hit":"PRIORITY","inputs":[`+inputs+`],"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[`+strings.Join(rows, ",")+`]}}`)
	if code, b := f.run(apDave, d, v, ""); code != 200 {
		f.t.Fatalf("the table of %s: %d %s", resource, code, b)
	}
}

// approve asks for the approve of a waiver and answers the 403's row and whether it says that others may approve it.
func (f waFix) approve(tok, id string) (code int, row string, approvable bool, body string) {
	f.t.Helper()
	code, body = f.do(tok, "POST", "/waivers/"+id+"/approve", "", "If-Match", `"1.z0"`)
	var p struct {
		Row        string
		Approvable bool
	}
	_ = json.Unmarshal([]byte(body), &p)
	return code, p.Row, p.Approvable, body
}

// waits is the names of what the document of a waiver says to wait, and its controls.
func (f waFix) waits(tok, id string, hdr ...string) (names []string, controls map[string]map[string]any) {
	f.t.Helper()
	code, b := f.do(tok, "GET", "/waivers/"+id, "", append([]string{"Accept", "application/vnd.z0+json"}, hdr...)...)
	var doc struct {
		Waits    []struct{ Name string }   `json:"_approvable"`
		Controls map[string]map[string]any `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		f.t.Fatalf("the waiver as %s: %d %s", tok, code, b)
	}
	for _, w := range doc.Waits {
		names = append(names, w.Name)
	}
	return names, doc.Controls
}

// refused is what the document of a waiver says of the steps that are somebody else's, as `name sets decision row`, and its text.
func (f waFix) refused(tok, id string) (steps []string, doc string) {
	f.t.Helper()
	code, b := f.do(tok, "GET", "/waivers/"+id, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Steps []struct{ Name, Sets, Decision, Row string } `json:"_refused"`
	}
	if err := json.Unmarshal([]byte(b), &d); code != 200 || err != nil {
		f.t.Fatalf("the waiver as %s: %d %s", tok, code, b)
	}
	for _, s := range d.Steps {
		steps = append(steps, strings.Join([]string{s.Name, s.Sets, s.Decision, s.Row}, " "))
	}
	return steps, b
}

// The document of a record names the step that its state takes and the rows refuse this caller, with the table and the row that the 403 of the same request
// names: nothing of one that is offered, of one the state does not take, or of an action that moves no field, which is no step.
// Law: Controls.told_same
func TestTheDocumentSaysWhichStepIsSomebodyElses(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	reads := `{"key":"reads","when":{"field":"$request.action","in":["get","list","create"]},"then":{"effect":"allow"}}`
	fourEyes := waDeny("four-eyes", `{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}`)
	for name, c := range map[string]struct {
		rows []string
		who  string
		want []string
	}{
		"a row that refuses who wrote it": {rows: []string{waEveryone, fourEyes}, who: apBob, want: []string{"approve status allow-waiver four-eyes"}},
		"their agent":                     {rows: []string{waEveryone, fourEyes}, who: apAgentBob, want: []string{"approve status allow-waiver four-eyes"}},
		"somebody else, who may":          {rows: []string{waEveryone, fourEyes}, who: apCarol},
		"no row allows it":                {rows: []string{reads}, who: apCarol, want: []string{"approve status allow-waiver default", "decline status allow-waiver default"}}, // (and settle, which moves nothing, is not said)
		"the first of two":                {rows: []string{waEveryone, waDeny("never", `{"field":"amount","gte":1}`), fourEyes}, who: apBob, want: []string{"approve status allow-waiver never"}},
		"a deny row, and none allows it":  {rows: []string{reads, fourEyes}, who: apBob, want: []string{"approve status allow-waiver four-eyes", "decline status allow-waiver default"}}, // (the row says what refuses, and not that nothing else would)
	} {
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", `{"amount":5,"owner":"n-alice"}`)
		f.rules("waiver", "", c.rows...)
		got, doc := f.refused(c.who, id)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the document says %q, want %q: %s", name, got, c.want, doc)
		}
		if len(c.want) == 0 {
			continue
		}
		if code, row, _, body := f.approve(c.who, id); code != 403 || !strings.HasSuffix(c.want[0], " "+row) || !strings.Contains(body, `"decision":"allow-waiver"`) {
			t.Errorf("%s: the document says %q, and the 403 is %d %s", name, c.want, code, body)
		}
		if _, list, _ := strings.Cut(must200(f, c.who, "/waivers"), "_items"); strings.Contains(list, "_refused") {
			t.Errorf("%s: a list says it too: %s", name, list)
		}
	}
	// the state of the record takes no approve any more, and nobody is told of one; the way back is refused by its own row
	f.rules("waiver", "", waEveryone)
	id := f.make(apBob, "/waivers", `{"amount":5}`)
	if code, _, _, body := f.approve(apCarol, id); code != 200 {
		t.Fatalf("the approve: %d %s", code, body)
	}
	f.rules("waiver", "", waEveryone, fourEyes, `{"key":"approved-stays","when":{"field":"$request.action","eq":"reopen"},"then":{"effect":"deny"}}`)
	if got, doc := f.refused(apBob, id); !slices.Equal(got, []string{"reopen status allow-waiver approved-stays"}) {
		t.Errorf("an approved waiver says %q: %s", got, doc)
	}
	// a row on the status alone fires on the stored record and not on the one that the step leaves: one of the two is enough
	f.rules("waiver", "", waEveryone, `{"key":"no-way-back","when":{"all":[{"field":"$request.action","eq":"reopen"},{"field":"status","eq":"approved"}]},"then":{"effect":"deny"}}`)
	if got, doc := f.refused(apBob, id); !slices.Equal(got, []string{"reopen status allow-waiver no-way-back"}) {
		t.Errorf("an approved waiver, by the stored status, says %q: %s", got, doc)
	}
	// a visitor, who reads the record, is told of no step: who has no token is asked for one
	f.rules("waiver", "", `{"key":"approved-stays","when":{"field":"$request.action","eq":"reopen"},"then":{"effect":"deny"}}`, `{"key":"visitors","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`)
	r := httptest.NewRequest("GET", "http://localhost/waivers/"+id, nil)
	r.Header.Set("Accept", "application/vnd.z0+json")
	w := httptest.NewRecorder()
	f.a.ServeHTTP(w, r)
	if doc := w.Body.String(); w.Code != 200 || !strings.Contains(doc, `"status":"approved"`) || strings.Contains(doc, "_refused") || strings.Contains(doc, `"reopen"`) {
		t.Errorf("the document for a visitor: %d %s", w.Code, doc)
	}
}

// Suitcase has a Hook that weighs it in each write, and a table that sends none that is not weighed.
type Suitcase struct{ Schema }

func (Suitcase) Fields() []Field {
	return []Field{Enum("status").Values("packed", "sent").Default("packed").Strict(), Bool("weighed").Default(false)}
}

func (Suitcase) Actions() []Action {
	return []Action{Act("send").Sets("status", "sent").From("packed")}
}

func (Suitcase) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["status"] == "sent" {
			rec["weighed"] = true
		}
		return nil
	}
}

const notWeighed = `[` + allowRow + `,{"key":"not-weighed","title":"Cân trước khi gửi","when":{"all":[{"field":"$request.action","eq":"send"},{"field":"$new.weighed","eq":false}]},"then":{"effect":"deny"}}]`

// A step that a module claims, or serves too, is the module's to speak of, also where the rows refuse it: the document says nothing of it. The 403 names the row
// where the route asks the rows, and none where the claim refuses.
func TestAStepThatAModuleClaimsOrServesIsNotSaid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		routes []Route
		row    bool
	}{
		"claimed": {nil, false},
		"served": {[]Route{{Method: "POST", Path: "/suitcases/{id}/send", ID: "send_suitcase", AsksRows: true,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })}}, true},
	} {
		_, post := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: []Need{{"suitcase", "send"}}}, Routes: c.routes})
		a, err := pgNew(t, []Interface{Suitcase{}}, append(seedTables(table{Suitcase{}, notWeighed}), asAnn, post)...)
		if err != nil {
			t.Fatal(err)
		}
		after(t, a.Close)
		url := serveApp(t, a)
		id := mkRec(t, url, "suitcases", `{}`)
		if c, _, doc := hdo(t, "GET", url+"/suitcases/"+id, "", "Accept", "application/vnd.z0+json"); c != 200 || !strings.Contains(doc, `"patch"`) || strings.Contains(doc, `"send"`) {
			t.Errorf("%s: the document: %d %s, want no word of the send", name, c, doc)
		}
		if code, _, b := hdo(t, "POST", url+"/suitcases/"+id+"/send", "", "If-Match", `"1"`); code != 403 || strings.Contains(b, `"row":"not-weighed","row_title":"Cân trước khi gửi"`) != c.row {
			t.Errorf("%s: the send: %d %s, want a 403 that names the row: %t", name, code, b, c.row)
		}
	}
}

// The Hook of the resource is not run for what the document says: it names the row on the record as it is, and the step itself may pass.
func TestAStepIsSaidWithoutTheHook(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Suitcase{}}, append(seedTables(table{Suitcase{}, notWeighed}), asAnn)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	url := serveApp(t, a)
	id := mkRec(t, url, "suitcases", `{}`)
	if c, _, doc := hdo(t, "GET", url+"/suitcases/"+id, "", "Accept", "application/vnd.z0+json"); c != 200 || !strings.Contains(doc, `"row":"not-weighed","row_title":"Cân trước khi gửi","sets":"status"`) {
		t.Errorf("the document: %d %s", c, doc)
	}
	if c, _, b := hdo(t, "POST", url+"/suitcases/"+id+"/send", "", "If-Match", `"1"`); c != 200 || !strings.Contains(b, `"weighed":true`) {
		t.Errorf("the step, whose Hook weighs it: %d %s", c, b)
	}
}

func must200(f waFix, tok, path string) string {
	f.t.Helper()
	code, b := f.do(tok, "GET", path, "", "Accept", "application/vnd.z0+json")
	if code != 200 {
		f.t.Fatalf("GET %s: %d %s", path, code, b)
	}
	return b
}

// Whether the document says a step, and which row, follows from what its reader may know: of worlds that differ in what they may not read alone, it says the same.
// Law: Controls.refused_tells_nothing_new
func TestAStepThatHangsOnWhatIsHiddenIsNotSaid(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	const held, nobody = `{"field":"hold","eq":true}`, `{"key":"nobody","when":{"field":"$actor.id","eq":"n-nobody"},"then":{"effect":"allow"}}`
	never := waDeny("never", `{"field":"amount","gte":1}`)
	leads := waCount("leads", "clerk", `{"field":"lead","eq":true}`)
	mine := waCount("mine", "clerk", `{"field":"who","eq":{"ref":"$actor.id"}}`)
	noLead := waDeny("no-lead", `{"field":"$input.leads","lt":1}`)
	reads := `{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["status","amount"]}}`
	both := []string{`{"amount":5,"hold":true}`, `{"amount":5,"hold":false}`}
	later := []string{`{"amount":5}`, `{"amount":5,"later":true}`, `{"amount":5,"later":false}`}
	for name, c := range map[string]struct {
		inputs  string
		rows    []string
		bodies  []string // the waivers, which differ in what is hidden
		clerks  string   // the row of who may list the clerks
		lead    bool     // the same again with a clerk who is a lead, and with none
		want    string
		decline string // of the step decline, which takes the amount; "" when it is offered or not said
	}{
		"a hidden hold":                                                    {rows: []string{waMasked, waDeny("held", held)}, bodies: both},
		"the hold is shown":                                                {rows: []string{waEveryone, waDeny("held", held)}, bodies: both[:1], want: "held"},
		"a row before it hangs on the hold":                                {rows: []string{waMasked, waDeny("held", held), never}, bodies: both},
		"the same, and the hold is shown":                                  {rows: []string{waEveryone, waDeny("held", held), never}, bodies: both[1:], want: "never"},
		"a row behind it hangs on the hold":                                {rows: []string{waMasked, never, waDeny("held", held)}, bodies: both, want: "never"},
		"an allow row that hangs on the hold":                              {rows: []string{reads, waAllow("held-is-free", held)}, bodies: both, decline: "default"},
		"a row for somebody else hangs on the hold":                        {rows: []string{waMasked, waDeny("held", `{"field":"$actor.id","eq":"n-alice"},`+held), never}, bodies: both, want: "never"},
		"no row allows it, and one reads a hidden field that may be empty": {rows: []string{reads, waDeny("later", `{"field":"later","eq":true}`)}, bodies: later, decline: "default"},
		"a count of records they may not list":                             {inputs: leads, rows: []string{waEveryone, noLead}, bodies: both, clerks: nobody, lead: true},
		"no such record, or a hidden hold":                                 {inputs: leads, rows: []string{waMasked, waDeny("no-lead-or-held", `{"any":[{"field":"$input.leads","lt":1},`+held+`]}`)}, bodies: both, clerks: nobody, lead: true},
		"a count of records they may list":                                 {inputs: leads, rows: []string{waEveryone, noLead}, bodies: both, want: "no-lead"},
		"a count of the records about them, in a list that is not shown":   {inputs: mine, rows: []string{waEveryone, waDeny("clerks-only", `{"field":"$input.mine","lt":1}`)}, bodies: both, clerks: nobody, want: "clerks-only"},
		"a row that nobody can judge":                                      {rows: []string{waEveryone, waDeny("later", `{"field":"later","eq":true}`)}, bodies: later[:1]},
	} {
		f.rules("clerk", "", cmp.Or(c.clerks, waEveryone))
		worlds := map[string]bool{}
		for _, lead := range []bool{false, true} {
			if lead && !c.lead {
				continue
			}
			if lead {
				f.rules("clerk", "", waEveryone)
				f.make(apDave, "/clerks", `{"who":"n-dave","lead":true}`)
				f.rules("clerk", "", c.clerks)
			}
			for _, body := range c.bodies {
				f.rules("waiver", "", waEveryone)
				id := f.make(apBob, "/waivers", body)
				f.rules("waiver", c.inputs, c.rows...)
				got, doc := f.refused(apCarol, id)
				var want []string
				if c.want != "" {
					want = append(want, "approve status allow-waiver "+c.want)
				}
				if c.decline != "" {
					want = append(want, "decline status allow-waiver "+c.decline)
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s, %s, a lead clerk %t: the document says %q, want %q: %s", name, body, lead, got, want, doc)
				}
				worlds[strings.Join(got, ";")] = true
			}
		}
		if len(worlds) != 1 {
			t.Errorf("%s: the document tells the hidden worlds apart: %v", name, worlds)
		}
		if c.lead { // no lead clerk is left for the next case
			f.rules("clerk", "", waEveryone)
			var list struct{ Items []struct{ ID string } }
			_, plain := f.do(apDave, "GET", "/clerks", "")
			if err := json.Unmarshal([]byte(plain), &list); err != nil {
				t.Fatal(err)
			}
			for _, one := range list.Items {
				if code, b := f.do(apDave, "DELETE", "/clerks/"+one.ID, "", "If-Match", `"1.z0"`); code != 204 {
					t.Fatalf("the delete of a clerk: %d %s", code, b)
				}
			}
		}
	}
}

// What is told is what the get shows: the mask is not asked again of the record as the caller sees it, nor of the one that the step leaves. A mask that opens on a
// field it hides, or with the step, would say of a hidden owner that there is none, and that this refuses a step that the same person can take.
// Law: Controls.refused_is_so
func TestAMaskThatReadsWhatItHidesMakesNoStep(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	get := `{"field":"$request.action","in":["get","list"]}`
	closed := `{"key":"closed","when":` + get + `,"then":{"effect":"allow","fields":["status","amount"]}},{"key":"writes","when":{"field":"$request.action","not_in":["get","list"]},"then":{"effect":"allow"}}`
	needsOwner := waDeny("needs-owner", `{"field":"owner","eq":null}`)
	for name, opens := range map[string]string{"while a hidden field is empty": `{"field":"later","eq":null}`, "with the step": `{"field":"status","eq":"approved"}`} {
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", `{"amount":5,"owner":"n-alice","later":true}`)
		f.rules("waiver", waCounted(""), `{"key":"open","when":{"all":[`+get+`,`+opens+`]},"then":{"effect":"allow"}}`, closed, needsOwner)
		if got, doc := f.refused(apCarol, id); len(got) != 0 {
			t.Errorf("a record that is shown whole %s: the document says %q: %s", name, got, doc)
		}
		// nor is it said to wait for a vote, which would not lift the row that refuses a record with an owner
		f.rules("waiver", waCounted(""), `{"key":"open","when":{"all":[`+get+`,`+opens+`]},"then":{"effect":"allow"}}`, closed, waDeny("needs-a-vote", waLacks(1)), waDeny("owned", `{"field":"owner","ne":null}`))
		if names, _ := f.waits(apCarol, id); len(names) != 0 {
			t.Errorf("a record that is shown whole %s: the document says that %q waits", name, names)
		}
		f.rules("waiver", "", `{"key":"open","when":{"all":[`+get+`,`+opens+`]},"then":{"effect":"allow"}}`, closed, needsOwner)
		if code, _, _, body := f.approve(apCarol, id); code != 200 {
			t.Errorf("a record that is shown whole %s: the approve is %d %s, want 200", name, code, body)
		}
	}
	// an allow row that hangs on what is hidden, on the one of the two records that no deny row refuses: the 403 names a row or another, and the document none
	for _, hold := range []bool{true, false} {
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", fmt.Sprintf(`{"amount":5,"hold":%t}`, hold))
		if code, _, _, body := f.approve(apCarol, id); code != 200 {
			t.Fatalf("the approve: %d %s", code, body)
		}
		f.rules("waiver", "", `{"key":"reads","when":`+get+`,"then":{"effect":"allow","fields":["status","amount"]}}`, `{"key":"free","when":{"all":[{"field":"$request.action","eq":"reopen"},{"field":"hold","eq":false}]},"then":{"effect":"allow"}}`,
			`{"key":"no-way-back","when":{"all":[{"field":"$request.action","eq":"reopen"},{"field":"status","eq":"approved"}]},"then":{"effect":"deny"}}`)
		if got, doc := f.refused(apCarol, id); len(got) != 0 {
			t.Errorf("a reopen that a hidden hold %t has a part in: the document says %q: %s", hold, got, doc)
		}
	}
}

// An empty field that the get shows is told: the condition that shows it is true on what the person sees, and reads nothing that is empty there. So the word on
// one's own record stays, and the step is said where the empty field refuses it.
// Law: Controls.word_waits
func TestAnEmptyFieldOfOnesOwnRecordIsTold(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	get := `{"field":"$request.action","in":["get","list"]}`
	mask := func(when string) string {
		return `{"key":"own","when":{"all":[` + get + `,` + when + `]},"then":{"effect":"allow"}},{"key":"others","when":` + get + `,"then":{"effect":"allow","fields":["status","amount","created_by"]}},` +
			`{"key":"writes","when":{"field":"$request.action","not_in":["get","list"]},"then":{"effect":"allow"}}`
	}
	own, owned, needsOwner := `{"field":"created_by","eq":{"ref":"$actor.id"}}`, waDeny("owned", `{"field":"owner","ne":null}`), waDeny("needs-owner", `{"field":"owner","eq":null}`)
	for name, c := range map[string]struct {
		who, mask, body string
		waits           bool     // under the rows that want a vote and refuse an owner
		refused         []string // under the row that wants an owner
	}{
		"one's own, with no owner":          {apBob, own, `{"amount":5}`, true, []string{"approve status allow-waiver needs-owner"}},
		"one's own, with an owner":          {apBob, own, `{"amount":5,"owner":"n-alice"}`, false, nil},
		"another's, whose owner is hidden":  {apCarol, own, `{"amount":5}`, false, nil},
		"another's, who has one":            {apCarol, own, `{"amount":5,"owner":"n-alice"}`, false, nil},
		"shown while a hidden one is empty": {apBob, `{"field":"later","eq":null}`, `{"amount":5}`, false, nil},
		"shown by one of two, an empty one": {apBob, `{"any":[` + own + `,{"field":"later","eq":null}]}`, `{"amount":5}`, false, nil},
	} {
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", c.body)
		f.rules("waiver", waCounted(""), mask(c.mask), waDeny("needs-a-vote", waLacks(1)), owned)
		if names, _ := f.waits(c.who, id); slices.Contains(names, "approve") != c.waits {
			t.Errorf("%s: the document says that %q waits, want the approve %t", name, names, c.waits)
		}
		f.rules("waiver", "", mask(c.mask), needsOwner)
		if got, doc := f.refused(c.who, id); !slices.Equal(got, c.refused) {
			t.Errorf("%s: the document says %q, want %q: %s", name, got, c.refused, doc)
		}
	}
}

// A token that writes and may not read goes on by the controls of the answer, those that it has the scope for.
func TestAWriteByATokenThatMayNotReadHasItsControls(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	f.rules("waiver", "", waEveryone)
	code, b := f.do("n-gus.person", "POST", "/waivers", `{"amount":5}`, "Accept", "application/vnd.z0+json")
	var doc struct {
		ID       string
		Controls map[string]any `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 201 || err != nil || doc.Controls["approve"] == nil || doc.Controls["patch"] == nil {
		t.Fatalf("the answer of the create: %d %s, want its controls", code, b)
	}
	if code, b := f.do("n-gus.person", "GET", "/waivers/"+doc.ID, ""); code != 403 {
		t.Errorf("the token reads: %d %s, want 403", code, b)
	}
	if code, b := f.do("n-gus.person", "POST", "/waivers/"+doc.ID+"/approve", "", "If-Match", `"1.z0"`); code != 200 {
		t.Errorf("the approve that the answer offered: %d %s", code, b)
	}
}

// Where one row refuses the record that a step leaves and another row the stored record, the document says no step: which of them the 403 names may hang on what
// the caller may not see, as on who wrote the record.
// Law: Controls.refused_tells_nothing_new
func TestAStepThatTwoRowsRefuseIsNotSaid(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	reads := `{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["status","amount"]}}`
	everybody, leads := waAllow("everybody", `{"field":"$actor.present","eq":true}`), waCount("leads", "clerk", `{"field":"lead","eq":true}`)
	toApproved, fromDraft := waDeny("not-to-approved", `{"field":"status","eq":"approved"}`), waDeny("not-from-draft", `{"field":"status","eq":"draft"}`)
	cases := map[string]struct {
		inputs string
		rows   []string
		named  int  // how many rows the 403s name, whoever wrote it and whether there is a lead clerk
		said   bool // by the document
	}{
		"one row":            {"", []string{everybody, toApproved}, 1, true},
		"two rows":           {"", []string{everybody, toApproved, fromDraft}, 1, false},
		"and a hidden count": {leads, []string{waAllow("with-a-lead", `{"field":"$input.leads","gte":1}`), toApproved, fromDraft}, 1, false},
		"and none allows it": {"", []string{waAllow("alice", `{"field":"$actor.id","eq":"n-alice"}`), toApproved, fromDraft}, 1, false},
		"and the writers":    {"", []string{everybody, toApproved, fromDraft, waDeny("alice-wrote", `{"field":"$request.writers","has":"n-alice"}`)}, 2, false},
	}
	named := map[string]map[string]bool{}
	for _, lead := range []bool{false, true} {
		f.rules("clerk", "", waEveryone)
		if lead {
			f.make(apDave, "/clerks", `{"who":"n-dave","lead":true}`)
		}
		f.rules("clerk", "", `{"key":"nobody","when":{"field":"$actor.id","eq":"n-nobody"},"then":{"effect":"allow"}}`)
		for name, c := range cases {
			for _, writer := range []string{apBob, apAlice} {
				f.rules("waiver", "", waEveryone)
				id := f.make(writer, "/waivers", `{"amount":5}`)
				f.rules("waiver", c.inputs, append([]string{reads}, c.rows...)...)
				steps, doc := f.refused(apCarol, id)
				_, row, _, _ := f.approve(apCarol, id)
				if named[name] == nil {
					named[name] = map[string]bool{}
				}
				named[name][row] = true
				if said := slices.ContainsFunc(steps, func(s string) bool { return strings.HasPrefix(s, "approve ") }); said != c.said {
					t.Errorf("%s, a lead clerk %t, written by %s: the document says the step %t, want %t: %s and the 403 names %s", name, lead, writer, said, c.said, doc, row)
				}
			}
		}
	}
	for name, c := range cases {
		if len(named[name]) != c.named {
			t.Errorf("%s: the 403s name %v, want %d", name, named[name], c.named)
		}
	}
}

// A step whose refusal reads what the request brings is not said to be somebody else's: the same person takes it, with the value the row asks for.
// Law: Controls.refused_tells_nothing_new
func TestAStepThatTheInputDecidesIsNotSaid(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	reads := `{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	row := func(key, when, effect string) string {
		return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","eq":"decline"},` + when + `]},"then":{"effect":"` + effect + `"}}`
	}
	approves := waAllow("approves", `{"field":"$actor.present","eq":true}`)
	for name, c := range map[string]struct {
		rows []string
		want []string
		code int // of the decline with the amount 5
	}{
		"a deny row on an amount that is missing": {rows: []string{waEveryone, row("needs-an-amount", `{"field":"$new.amount","eq":null}`, "deny")}, code: 200},
		"an allow row on the amount":              {rows: []string{reads, approves, row("five", `{"field":"$new.amount","eq":5}`, "allow")}, code: 200},
		"the same by the bare name":               {rows: []string{reads, approves, row("five", `{"field":"amount","eq":5}`, "allow")}, code: 200},
		"a row that reads none of it":             {rows: []string{waEveryone, row("not-you", `{"field":"$actor.id","eq":"n-carol"}`, "deny")}, want: []string{"decline status allow-waiver not-you"}, code: 403},
	} {
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", `{}`)
		f.rules("waiver", "", c.rows...)
		if got, doc := f.refused(apCarol, id); !slices.Equal(got, c.want) {
			t.Errorf("%s: the document says %q, want %q: %s", name, got, c.want, doc)
		}
		if name == "the same by the bare name" { // (a row on a bare field is judged on the stored record too, which has no amount yet)
			continue
		}
		if code, b := f.do(apCarol, "POST", "/waivers/"+id+"/decline", `{"amount":5}`, "If-Match", `"1.z0"`); code != c.code {
			t.Errorf("%s: the decline with an amount: %d %s, want %d", name, code, b, c.code)
		}
	}
}

// The answer of a write says what the read of the same record says: its controls, the fields they take and the steps of somebody else.
// Law: Controls.refused_tells_nothing_new
func TestTheAnswerOfAWriteSaysWhatTheReadSays(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	hyper := []string{"Accept", "application/vnd.z0+json"}
	parts := func(body string) string {
		t.Helper()
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		return string(doc["_controls"]) + string(doc["_refused"]) + string(doc["_approvable"])
	}
	seen := map[string]string{}
	for name, rows := range map[string][]string{
		"a hidden hold": {waMasked, waDeny("held", `{"field":"hold","eq":true}`)},
		"shown":         {waEveryone, waDeny("held", `{"field":"hold","eq":true}`)},
	} {
		for _, hold := range []bool{true, false} {
			f.rules("waiver", "", waEveryone)
			id := f.make(apBob, "/waivers", fmt.Sprintf(`{"amount":5,"hold":%t}`, hold))
			f.rules("waiver", "", rows...)
			code, wrote := f.do(apCarol, "PATCH", "/waivers/"+id, `{"amount":6}`, append([]string{"If-Match", `"1.z0"`, "Content-Type", "application/merge-patch+json"}, hyper...)...)
			if code != 200 {
				t.Fatalf("%s: the patch: %d %s", name, code, wrote)
			}
			read := parts(must200(f, apCarol, "/waivers/"+id))
			if got := parts(wrote); got != read {
				t.Errorf("%s, hold %t: the answer of the write has\n%s\nand the read\n%s", name, hold, got, read)
			}
			seen[fmt.Sprint(name, hold)] = strings.ReplaceAll(read, id, "ID")
		}
	}
	if seen["a hidden holdtrue"] != seen["a hidden holdfalse"] || seen["showntrue"] == seen["shownfalse"] {
		t.Errorf("the hold is told by the controls where it is hidden, or not where it is shown: %v", seen)
	}
	// the answer of a delete offers what may be done with a deleted record
	f.rules("waiver", "", waEveryone)
	gone := f.make(apBob, "/waivers", `{"amount":5}`)
	if code, b := f.do(apBob, "DELETE", "/waivers/"+gone, "", append([]string{"If-Match", `"1.z0"`}, hyper...)...); code != 200 || !strings.Contains(parts(b), `"restore"`) {
		t.Errorf("the answer of a delete: %d %s, want the control restore", code, b)
	}
	// who may write a record and not read it back is offered nothing by the answer
	f.rules("waiver", "", `{"key":"drops","when":{"field":"$request.action","in":["create","patch","approve"]},"then":{"effect":"allow"}}`)
	if code, b := f.do(apCarol, "POST", "/waivers", `{"amount":1}`, hyper...); code != 201 || !strings.HasPrefix(parts(b), "{}") {
		t.Errorf("a record that its maker may not read: %d %s, want no control", code, b)
	}
}

// What is said to wait is refused now and passes for one run that everybody else approved, and it is said only where it tells the caller nothing
// that the refusal and the facts told to them do not. Each case is a table, who asks, and whether the 403 and the document give the word. The words that lie
// (the rows lifted whole, each test answered by itself, the asker as a voter) and those that tell a hidden value are among the cases with none.
// Law: Controls.word_waits
// Law: Controls.word_tells_nothing_new
func TestWhatWaitsForASecondPerson(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	needs, votes := waDeny("needs-a-vote", waLacks(1)), waCounted("")
	fourEyes := waDeny("four-eyes", `{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}`)
	mine := `{"field":"who","eq":{"ref":"$actor.id"}}`
	f.make(apDave, "/clerks", `{"who":"n-carol"}`)
	f.make(apDave, "/clerks", `{"who":"n-dave","lead":true}`)
	const all, none = "all", "none"
	type tc struct {
		name, inputs string
		rows         []string
		who          string
		word         bool
		row          string // that the 403 names, "" when any
		clerks       string // who may list the clerks: all, none, or the rows of their table
		doc          string // "" when the document says what the 403 does
	}
	cases := []tc{
		{name: "a rule that wants a vote", inputs: votes, rows: []string{waEveryone, needs}, word: true, row: "needs-a-vote"},
		{name: "who asks wrote it, and another row refuses them whatever the votes", inputs: votes, rows: []string{waEveryone, needs, fourEyes}, who: apBob},
		{name: "who asks wrote nothing, and the same rows", inputs: votes, rows: []string{waEveryone, needs, fourEyes}, word: true},
		{name: "an agent of who wrote it", inputs: votes, rows: []string{waEveryone, needs, fourEyes}, who: apAgentBob},
		{name: "the row that wants the vote refuses the author too", inputs: votes, rows: []string{waEveryone, waDeny("both", `{"any":[`+waLacks(1)+`,{"field":"created_by","eq":{"ref":"$actor.id"}}]}`)}, who: apBob},
		{name: "allowed only while nothing is cited", inputs: votes, rows: []string{waAllow("uncited", `{"field":"$request.approval_request","eq":null}`), `{"key":"reads","when":{"field":"$request.action","ne":"approve"},"then":{"effect":"allow"}}`, needs}},
		{name: "the one whose vote it wants is who asks", inputs: waCounted(`,{"field":"created_by","eq":"n-carol"}`), rows: []string{waEveryone, needs}},
		{name: "the one whose vote it wants is somebody else", inputs: waCounted(`,{"field":"created_by","eq":"n-carol"}`), rows: []string{waEveryone, needs}, who: apBob, word: true},
		{name: "who asks has to vote", inputs: waCounted(`,{"field":"created_by","eq":{"ref":"$actor.id"}}`), rows: []string{waEveryone, needs}},
		{name: "two of two people", inputs: waCounted(`,{"field":"created_by","in":["n-alice","n-dave"]}`), rows: []string{waEveryone, waDeny("two", waLacks(2))}, word: true},
		{name: "three of two people", inputs: waCounted(`,{"field":"created_by","in":["n-alice","n-dave"]}`), rows: []string{waEveryone, waDeny("three", waLacks(3))}},
		{name: "votes of no writer", inputs: waCounted(`,{"not":{"field":"created_by","intersects":{"ref":"$request.writers"}}}`), rows: []string{waEveryone, needs, fourEyes}, word: true},
		{name: "a vote of a writer", inputs: waCounted(`,{"field":"created_by","intersects":{"ref":"$request.writers"}}`), rows: []string{waEveryone, needs}},
		{name: "a named person who may have written it", inputs: waCounted(`,{"field":"created_by","eq":"n-alice"},{"not":{"field":"created_by","intersects":{"ref":"$request.writers"}}}`), rows: []string{waEveryone, needs}},
		{name: "a vote with a reason", inputs: waCounted(`,{"field":"reason","eq":"read"}`), rows: []string{waEveryone, needs}},
		{name: "nobody rejects", inputs: votes + "," + waCount("against", "approval", `{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"reject"}]}`),
			rows: []string{waEveryone, needs, waDeny("rejected", `{"field":"$request.approval_request","ne":null},{"field":"$input.against","gte":1}`)}, word: true},
		{name: "an allow row that counts the votes", inputs: votes, rows: []string{`{"key":"reads","when":{"field":"$request.action","ne":"approve"},"then":{"effect":"allow"}}`, waAllow("voted", `{"field":"$input.votes","gte":1}`)}, word: true},
		{name: "a row that cannot be judged with nothing cited", inputs: votes, rows: []string{waEveryone, waDeny("bare", `{"field":"$input.votes","lt":1}`)}, word: true, row: "bare"},
		{name: "a second factor and a vote", inputs: votes, rows: []string{waEveryone, needs, waDeny("second-factor", `{"field":"$request.amr","lacks":"mfa"}`)}, who: "n-eve.person"},
		{name: "a token with no scope for it", inputs: votes, rows: []string{waEveryone, needs}, who: "n-fay.person"},
		{name: "refused for good", rows: []string{waEveryone, waDeny("never", `{"field":"amount","gte":1}`)}},
		{name: "a request that is somebody's", inputs: votes, rows: []string{waEveryone, needs, waDeny("odd", `{"field":"$request.approval_request","eq":"0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"}`)}},

		{name: "a hidden hold after the row named", inputs: votes, rows: []string{waMasked, needs, waDeny("held", `{"field":"hold","eq":true}`)}, row: "needs-a-vote"},
		{name: "the hold is shown", inputs: votes, rows: []string{waEveryone, needs, waDeny("held", `{"field":"hold","eq":true}`)}, word: true},
		{name: "a hidden hold in the row that allows", inputs: votes, rows: []string{`{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["status"]}}`, waAllow("free", `{"field":"hold","eq":false}`), needs}},
		{name: "a hidden hold that may be empty, before the row named", inputs: votes, rows: []string{waMasked, waDeny("held", `{"field":"later","eq":true}`), needs}},
		{name: "a hidden hold that is never empty, before the row named", inputs: votes, rows: []string{waMasked, waDeny("held", `{"field":"hold","eq":true}`), needs}, word: true, row: "needs-a-vote", doc: none},
		{name: "a hidden hold in the row named itself", inputs: votes, rows: []string{waMasked, waDeny("both", `{"any":[`+waLacks(1)+`,{"field":"hold","eq":true}]}`)}},
		{name: "a hidden hold in a row for somebody else", inputs: votes, rows: []string{waMasked, needs, waDeny("held", `{"field":"$actor.id","eq":"n-alice"},{"field":"hold","eq":true}`)}, word: true},
		{name: "a voter who is not the owner, who is hidden", inputs: waCounted(`,{"field":"created_by","ne":{"ref":"$record.owner"}}`), rows: []string{waMasked, needs}},
		{name: "a voter who is not the owner, who is shown", inputs: waCounted(`,{"field":"created_by","ne":{"ref":"$record.owner"}}`), rows: []string{waEveryone, needs}, word: true},
		{name: "the writers against somebody else's id", inputs: votes, rows: []string{waMasked, needs, waDeny("not-alice", `{"field":"$request.writers","has":"n-alice"}`)}},

		{name: "a count of who asks, which no list shows", inputs: votes + "," + waCount("mine", "clerk", mine), rows: []string{waEveryone, needs, waDeny("clerks-only", `{"field":"$input.mine","lt":1}`)}, clerks: none, word: true},
		{name: "a count of who asks by another field of theirs, which no list shows, that holds", inputs: votes + "," + waCount("lead", "clerk", `{"all":[`+mine+`,{"field":"lead","eq":true}]}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.lead","gte":1}`)}, who: apDave, clerks: none},
		{name: "a count of who asks by another field of theirs, which no list shows, that does not hold", inputs: votes + "," + waCount("lead", "clerk", `{"all":[`+mine+`,{"field":"lead","eq":true}]}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.lead","gte":1}`)}, clerks: none},
		{name: "a count of who asks by another field of theirs, in a group", inputs: votes + "," + waCount("lead", "clerk", `{"all":[`+mine+`,{"any":[{"field":"lead","eq":true},{"field":"who","eq":"n-nobody"}]}]}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.lead","gte":1}`)}, clerks: none},
		{name: "a count of who asks by another field of theirs, which the list shows", inputs: votes + "," + waCount("lead", "clerk", `{"all":[`+mine+`,{"field":"lead","eq":true}]}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.lead","gte":1}`)}, clerks: all, word: true},
		{name: "a field of the record of who asks, which no list shows", inputs: votes + `,{"name":"rank","value":{"max":{"resource":"clerk","field":"rank","where":` + mine + `}}}`, rows: []string{waEveryone, needs, waDeny("high", `{"field":"$input.rank","gt":5}`)}, clerks: none},
		{name: "a count of who asks by a hidden field of the record", inputs: votes + "," + waCount("mine", "clerk", `{"all":[`+mine+`,{"field":"lead","eq":{"ref":"$record.hold"}}]}`), rows: []string{waMasked, needs, waDeny("clerks-only", `{"field":"$input.mine","lt":1}`)}, clerks: all},
		{name: "a count of others, which no list shows", inputs: votes + "," + waCount("leads", "clerk", `{"field":"lead","eq":true}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.leads","lt":1}`)}, clerks: none},
		{name: "a count of others, whom the list shows", inputs: votes + "," + waCount("leads", "clerk", `{"field":"lead","eq":true}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.leads","lt":1}`)}, clerks: all, word: true},
		{name: "a count of others, whom the list shows to a clerk", inputs: votes + "," + waCount("leads", "clerk", `{"field":"lead","eq":true}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.leads","lt":1}`)},
			clerks: `{"key":"clerks","when":{"field":"$input.mine","gte":1},"then":{"effect":"allow"}}`, word: true},
		{name: "a count of others, of whom the list shows some", inputs: votes + "," + waCount("leads", "clerk", `{"field":"lead","eq":true}`), rows: []string{waEveryone, needs, waDeny("no-lead", `{"field":"$input.leads","lt":1}`)},
			clerks: `{"key":"own","when":{"field":"who","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}`},
		{name: "a count by an input of a hidden field, written on the left", inputs: votes + "," + waCount("same", "clerk", `{"field":"who","eq":{"ref":"$record.owner"}}`) + "," + waCount("leads", "clerk", `{"all":[{"field":"$input.same","gte":9},{"field":"who","eq":"n-dave"}]}`),
			rows: []string{waMasked, needs, waDeny("no-lead", `{"field":"$input.leads","gte":1}`)}, clerks: all},
	}
	for _, c := range cases {
		who := cmp.Or(c.who, apCarol)
		f.rules("waiver", "", waEveryone)
		id := f.make(apBob, "/waivers", `{"amount":5,"owner":"n-alice"}`)
		switch c.clerks {
		case "", all:
			f.rules("clerk", "", waEveryone)
		case none:
			f.rules("clerk", "", `{"key":"nobody","when":{"field":"$actor.id","eq":"n-nobody"},"then":{"effect":"allow"}}`)
		default:
			f.rules("clerk", waCount("mine", "clerk", mine), c.clerks)
		}
		f.rules("waiver", c.inputs, c.rows...)
		code, row, word, body := f.approve(who, id)
		if code != 403 || word != c.word || c.row != "" && row != c.row || strings.Contains(body, `"approvable":false`) {
			t.Errorf("%s: %d %s, want a 403 of %q that says approvable %v", c.name, code, body, c.row, c.word)
		}
		names, controls := f.waits(who, id)
		if want := c.word && c.doc != none; slices.Contains(names, "approve") != want || controls["approve"] != nil {
			t.Errorf("%s: the document says %v waits (want approve: %v), with the control %v", c.name, names, want, controls["approve"])
		}
		if !c.word {
			continue
		}
		// never false: the votes of the others let the same request pass
		r := f.make(who, "/approval_requests", `{"operation":"approve_waiver","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		for _, v := range []string{apAlice, apDave, apCarol} {
			if v != who {
				if code, b := f.vote(v, r); code != 201 {
					t.Fatalf("%s: the vote of %s: %d %s", c.name, v, code, b)
				}
			}
		}
		if code, b := f.do(who, "POST", "/waivers/"+id+"/approve", "", "If-Match", `"1.z0"`, "Approval-Request", r); code != 200 {
			t.Errorf("%s: it was said to wait, and with the votes of the others it is %d %s", c.name, code, b)
		}
	}
}

// A record about the caller may hold what they may not read (that they are under review, say). What the rows ask of it changes no byte of what the
// caller is told: not of the 403, not of the document, whether the flag is set or not.
// Law: Controls.word_tells_nothing_new
func TestAFlagOnTheRecordOfWhoAsksIsNotTold(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	f.rules("waiver", "", waEveryone)
	id := f.make(apBob, "/waivers", `{"amount":5}`)
	clerk := f.make(apDave, "/clerks", `{"who":"n-carol"}`)
	f.rules("clerk", "", `{"key":"dave","when":{"field":"$actor.id","eq":"n-dave"},"then":{"effect":"allow"}}`)
	f.rules("waiver", waCounted("")+","+waCount("review", "clerk", `{"all":[{"field":"who","eq":{"ref":"$actor.id"}},{"field":"lead","eq":true}]}`),
		waEveryone, waDeny("needs-a-vote", waLacks(1)), waDeny("under-review", `{"field":"$input.review","gte":1}`))
	told := func() string {
		_, _, _, refusal := f.approve(apCarol, id)
		code, doc := f.do(apCarol, "GET", "/waivers/"+id, "", "Accept", "application/vnd.z0+json")
		if code != 200 || !strings.Contains(refusal, "needs-a-vote") || strings.Contains(refusal+doc, "approvable") {
			t.Fatalf("the refusal %s and the document %d %s: want the row that asks for a vote, and no word", refusal, code, doc)
		}
		return refusal + doc
	}
	before := told()
	if code, b := f.do(apDave, "PATCH", "/clerks/"+clerk, `{"lead":true}`, "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("the flag: %d %s", code, b)
	}
	if after := told(); after != before {
		t.Errorf("the flag changes what they are told:\n%s\n%s", before, after)
	}
}

// What the rows read of other records is told to who asks where their own list and a get of theirs would give it, by the rows alone. Each case is a table of the
// clerks, a read of them and two worlds. Of a read that is told the word and the step are right in both; of one that is not, whoever asks sees one list in both
// worlds, and what they are told is the same byte for byte: the 403, `near` in it, and the document.
// Law: Controls.told_read_same
func TestAReadIsToldWhereWhoAsksCouldMakeIt(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	f.rules("waiver", "", waEveryone)
	id := f.make(apAlice, "/waivers", `{"amount":5}`)
	const reads, mine, team = `{"field":"$request.action","in":["get","list"]}`, `{"field":"who","eq":{"ref":"$actor.id"}}`, `{"field":"team","in":["accounting","finance"]}`
	row := func(key, effect, when, fields string) string {
		if fields != "" {
			fields = `,"fields":[` + fields + `]`
		}
		return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","ne":"n-dave"},` + when + `]},"then":{"effect":"` + effect + `"` + fields + `}}`
	}
	all := func(tests ...string) string { return `{"all":[` + strings.Join(tests, ",") + `]}` }
	n := func(where string) string { return waCount("n", "clerk", where) }
	sum := `{"name":"n","value":{"sum":{"resource":"clerk","field":"rank","where":` + mine + `}}}`
	lists, own := row("lists", "allow", `{"field":"$request.action","eq":"list"}`, ""), row("own-reads", "allow", reads+","+mine, "")
	clerk := func(who, more string) string { return `{"who":"n-` + who + `"` + more + `}` }
	const boss, ofCarol = `{"field":"boss","eq":{"ref":"$actor.id"}}`, `,"boss":"n-carol"`
	ownBoss := row("own-reads", "allow", reads+","+boss, "")
	const accounting, sales, hidden = `,"team":"accounting"`, `,"team":"sales"`, `,"review":true`
	const lead = `{"field":"lead","eq":true}`
	stays, leads := []string{clerk("bob", "")}, []string{clerk("bob", `,"lead":true`)}
	for _, c := range []struct {
		name   string
		inputs string // of the table of the clerks
		clerks []string
		read   string // the input n, which counts one more in the second world
		who    string
		worlds [2][]string
		told   bool
		silent bool // it is not told, though who asks sees the two worlds differ
	}{
		{name: "a list open to everybody, and a get of one's own", clerks: []string{lists, row("own-gets", "allow", `{"field":"$request.action","eq":"get"},`+mine, "")}, read: n(lead), worlds: [2][]string{stays, leads}},
		{name: "a list open to everybody, and no get", clerks: []string{lists}, read: n(lead), worlds: [2][]string{stays, leads}},
		{name: "a list and a get open to everybody", clerks: []string{row("reads", "allow", reads, "")}, read: n(lead), worlds: [2][]string{stays, leads}, told: true},
		{name: "a list open to those who are in it, for one who is", inputs: waCount("in", "clerk", mine), clerks: []string{row("clerks", "allow", reads+`,{"field":"$input.in","gte":1}`, "")}, read: n(lead),
			worlds: [2][]string{append(slices.Clone(stays), clerk("carol", "")), append(slices.Clone(leads), clerk("carol", ""))}, told: true},
		{name: "a list open to those who are in it, for one who is not", inputs: waCount("in", "clerk", mine), clerks: []string{row("clerks", "allow", reads+`,{"field":"$input.in","gte":1}`, "")}, read: n(lead), worlds: [2][]string{stays, leads}},

		{name: "a department", clerks: []string{own}, read: n(all(mine, team)), worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}, told: true},
		{name: "a department, for the agent of a person", who: apAgentBob, clerks: []string{own}, read: n(all(mine, team)), worlds: [2][]string{{clerk("bob", sales)}, {clerk("bob", accounting)}}, told: true},
		{name: "a department, and nobody reads their own", clerks: []string{row("nobody", "allow", `{"field":"$actor.id","eq":"n-nobody"}`, "")}, read: n(all(mine, team)), worlds: [2][]string{{}, {clerk("carol", accounting)}}},
		{name: "a department of somebody else", clerks: []string{own}, read: n(all(`{"field":"who","eq":"n-bob"}`, team)), worlds: [2][]string{{}, {clerk("bob", accounting)}}},
		{name: "a list open by a fact about nobody they know of, for one who sees it empty", inputs: waCount("war", "rumour", `{"field":"name","eq":"war"}`), clerks: []string{row("open", "allow", reads+`,{"field":"$input.war","gte":1}`, "")},
			read: n(lead), worlds: [2][]string{{`{"name":"peace"}`}, {`{"name":"war"}`}}},
		{name: "a department, written as a group in a group", clerks: []string{own}, read: n(all(all(mine, team), `{"field":"lead","eq":false}`)), worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}, told: true},
		{name: "a department, and one's own are closed to whoever has left", inputs: waCount("left", "clerk", all(mine, `{"field":"rank","eq":9}`)), clerks: []string{own, row("left", "deny", reads+`,{"field":"$input.left","gte":1}`, "")}, read: n(all(mine, team)),
			worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}, silent: true},
		{name: "a department, and one's own are open to clerks alone", inputs: waCount("in", "clerk", mine), clerks: []string{row("own-reads", "allow", reads+","+mine+`,{"field":"$input.in","gte":1}`, "")}, read: n(all(mine, team)),
			worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}, silent: true},
		{name: "a department, by a field that may be empty, and a stranger's record with none", clerks: []string{ownBoss}, read: n(all(boss, team)), worlds: [2][]string{{clerk("eve", accounting+ofCarol)}, {clerk("eve", accounting+ofCarol), clerk("bob", accounting)}}},
		{name: "how many are one's own, by a field that may be empty, and a stranger's record with none", clerks: []string{ownBoss}, read: n(boss), worlds: [2][]string{{}, {clerk("bob", "")}}},
		{name: "the department, and the field is not empty", clerks: []string{ownBoss}, read: n(all(boss, `{"field":"boss","ne":null}`, team)), worlds: [2][]string{{clerk("eve", sales+ofCarol), clerk("bob", accounting)}, {clerk("eve", accounting+ofCarol), clerk("bob", accounting)}}, told: true},
		{name: "how many are one's own, and the field is not empty", clerks: []string{lists}, read: n(all(boss, `{"field":"boss","ne":null}`)), worlds: [2][]string{{clerk("bob", "")}, {clerk("bob", ""), clerk("eve", ofCarol)}}, told: true},
		{name: "a sum of a field of one's own", clerks: []string{own}, read: sum, worlds: [2][]string{{clerk("carol", "")}, {clerk("carol", `,"rank":1`)}}, told: true},
		{name: "a value written out settles the row that hides", clerks: []string{own, row("left", "deny", reads+`,{"field":"rank","eq":9}`, "")}, read: n(all(mine, team, `{"field":"rank","eq":1}`)),
			worlds: [2][]string{{clerk("carol", accounting)}, {clerk("carol", accounting+`,"rank":1`)}}, told: true},
		{name: "the same row, and no such value", clerks: []string{own, row("left", "deny", reads+`,{"field":"rank","eq":9}`, "")}, read: n(all(mine, team)), worlds: [2][]string{{}, {clerk("carol", accounting+`,"rank":9`)}}},
		{name: "a record of one's own under review, which the list hides", clerks: []string{own, row("under-review", "deny", reads+`,{"field":"review","eq":true}`, "")}, read: n(all(mine, team)), worlds: [2][]string{{}, {clerk("carol", accounting+hidden)}}},
		{name: "a list that hides whatever has a review", clerks: []string{own, row("reviewed", "deny", reads+`,{"field":"review","ne":null}`, "")}, read: n(all(mine, team)), worlds: [2][]string{{}, {clerk("carol", accounting+hidden)}}},
		{name: "a list that hides by other data", inputs: waCount("leads", "clerk", lead), clerks: []string{own, row("closed", "deny", reads+","+mine+`,{"field":"$input.leads","gte":1}`, "")}, read: n(all(mine, team)),
			worlds: [2][]string{append(slices.Clone(leads), clerk("carol", sales)), append(slices.Clone(leads), clerk("carol", accounting))}},
		{name: "the team is hidden", clerks: []string{row("own-reads", "allow", reads+","+mine, `"who","rank"`)}, read: n(all(mine, team)), worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}},
		{name: "whose the record is is hidden", clerks: []string{row("reads", "allow", reads, `"team"`)}, read: n(all(mine, team)), worlds: [2][]string{{clerk("bob", accounting)}, {clerk("carol", accounting)}}},
		{name: "the field that is added up is hidden", clerks: []string{row("own-reads", "allow", reads+","+mine, `"who","team"`)}, read: sum, worlds: [2][]string{{clerk("carol", "")}, {clerk("carol", `,"rank":1`)}}},
		{name: "a field that is not read is hidden", clerks: []string{row("own-reads", "allow", reads+","+mine, `"who","team"`)}, read: n(all(mine, team)), worlds: [2][]string{{clerk("carol", sales)}, {clerk("carol", accounting)}}, told: true},
		{name: "a get shows less than the list", clerks: []string{row("own-lists", "allow", `{"field":"$request.action","eq":"list"},`+mine, ""), row("own-gets", "allow", `{"field":"$request.action","eq":"get"},`+mine+`,{"field":"rank","ne":2}`, "")},
			read: n(all(mine, team)), worlds: [2][]string{{clerk("carol", sales+`,"rank":2`)}, {clerk("carol", accounting+`,"rank":2`)}}},
		{name: "a test for null, on a field that is shown while it is empty", clerks: []string{row("own-reads", "allow", reads+","+mine, `"who","lead","rank","team"`), row("own-empty", "allow", reads+","+mine+`,{"field":"review","eq":null}`, `"review"`)},
			read: n(all(mine, `{"field":"review","ne":null}`)), worlds: [2][]string{{clerk("carol", "")}, {clerk("carol", hidden)}}},
		{name: "one's own or in the team", clerks: []string{own}, read: n(`{"any":[` + mine + `,` + team + `]}`), worlds: [2][]string{{}, {clerk("bob", accounting)}}},
		{name: "a test of other data beside one's own", clerks: []string{own}, read: waCount("leads", "clerk", lead) + "," + n(all(mine, `{"field":"$input.leads","gte":1}`)),
			worlds: [2][]string{append(slices.Clone(stays), clerk("carol", "")), append(slices.Clone(leads), clerk("carol", ""))}},
	} {
		who := cmp.Or(c.who, apCarol)
		f.rules("clerk", c.inputs, append([]string{`{"key":"dave","when":{"field":"$actor.id","eq":"n-dave"},"then":{"effect":"allow"}}`}, c.clerks...)...)
		gate := `{"field":"$input.n","gte":1}`
		for _, w := range []struct {
			says string
			rows []string
			told [2]string // what the document or the 403 has in each world, of a read that is told
		}{
			{"_approvable", []string{waEveryone, waDeny("needs-a-vote", waLacks(1)), waDeny("gate", gate)}, [2]string{`"approvable":true`, `"row":"needs-a-vote"`}},
			{"_refused", []string{waEveryone, waDeny("gate", gate), waDeny("never", `{"field":"amount","gte":1}`)}, [2]string{`"row":"never"`, `"row":"gate"`}},
			{"near", []string{`{"key":"reads","when":` + reads + `,"then":{"effect":"allow"}}`, waAllow("with", gate+`,{"field":"amount","gte":100}`)}, [2]string{}},
		} {
			f.rules("waiver", waCounted("")+","+c.read, w.rows...)
			var said, seen [2]string
			for i, world := range c.worlds {
				var made []string
				for _, body := range world {
					of := "/clerks"
					if strings.HasPrefix(body, `{"name"`) {
						of = "/rumours"
					}
					made = append(made, of+"/"+f.make(apDave, of, body))
				}
				code, list := f.do(who, "GET", "/clerks", "")
				if code != 200 && code != 403 {
					t.Fatalf("%s: the list: %d %s", c.name, code, list)
				}
				for _, change := range []string{`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`, `\d{4}-\d\d-\d\dT[0-9:.]+Z`, `"[a-z_]+":null,?`} {
					list = regexp.MustCompile(change).ReplaceAllString(list, "")
				}
				seen[i] = list
				code, row, word, refusal := f.approve(who, id)
				if code != 403 {
					t.Fatalf("%s, %s: the approve is %d %s, want 403", c.name, w.says, code, refusal)
				}
				doc := must200(f, who, "/waivers/"+id)
				if w.says != "_refused" { // (a 403 names the row that refuses, to whoever asks)
					said[i] = refusal + "\n"
				}
				said[i] += doc
				if c.told && w.told[0] != "" && (!strings.Contains(refusal, w.told[i]) || w.says == "_approvable" && word != (i == 0) || w.says == "_refused" && !strings.Contains(doc, `"row":"`+row+`"`)) {
					t.Errorf("%s, %s, world %d: want %s and the word %t:\n%s", c.name, w.says, i, w.told[i], i == 0, refusal+"\n"+doc)
				}
				if !c.told && word {
					t.Errorf("%s, world %d: it is said to wait: %s", c.name, i, refusal)
				}
				for _, one := range made {
					if code, b := f.do(apDave, "DELETE", one, "", "If-Match", `"1.z0"`); code != 204 {
						t.Fatalf("the delete of a clerk: %d %s", code, b)
					}
				}
			}
			if c.told || c.silent {
				continue
			}
			if seen[0] != seen[1] {
				t.Fatalf("%s: the two worlds are no pair, who asks tells them apart by the list:\n%s\n%s", c.name, seen[0], seen[1])
			}
			if said[0] != said[1] {
				t.Errorf("%s: %s tells what the list does not:\n%s\n\n%s", c.name, w.says, said[0], said[1])
			}
		}
	}
}

// Membership says who is in which department, and Expense is approved by accounting: the resources of docs/policy-example.md.
type Membership struct{ Schema }

func (Membership) Fields() []Field {
	return []Field{String("person").MaxLen(40).Filter(), Enum("department").Values("accounting", "sales")}
}

type Expense struct{ Schema }

func (Expense) Fields() []Field {
	return []Field{Int("amount"), Enum("status").Values("new", "approved").Default("new").Strict()}
}
func (Expense) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("new")}
}

// The departments of docs/policy-example.md, as they are written there: who is in accounting is told of an expense that waits for a second yes, by the 403, by the
// document and over MCP; who is not is told nothing; nobody seats themselves; and with no row to read one's own memberships the rule is the same and nobody is told.
// Law: Controls.department_keeps_the_word
func TestTheDepartmentsOfThePolicyPage(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("docs/policy-example.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(page), "\n## Departments\n")
	seed := regexp.MustCompile("(?s)```json\n(.*?)```").FindStringSubmatch(section)
	if seed == nil {
		t.Fatal("docs/policy-example.md has no table of the departments")
	}
	schemas := []Interface{Membership{}, Expense{}}
	opts := append([]Option{WithAuth(authRes, apBoth, "https://idp.example.com"), FixtureTables([]byte(seed[1]))}, seedTables(table{approvalRequest{}, allowAll()}, table{approval{}, allowAll()})...)
	a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &apFix{t, a}
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	f.make(apAlice, "/memberships", `{"person":"n-carol","department":"accounting"}`)
	f.make(apAlice, "/memberships", `{"person":"n-dave","department":"sales"}`)
	if code, b := f.do(apDave, "POST", "/memberships", `{"person":"n-dave","department":"accounting"}`); code != 403 {
		t.Errorf("dave seats himself: %d %s, want 403", code, b)
	}
	if _, b := f.do(apCarol, "GET", "/memberships", ""); !strings.Contains(b, "n-carol") || strings.Contains(b, "n-dave") {
		t.Errorf("carol lists %s, want her own membership alone", b)
	}
	expense := func(amount int) string { return f.make(apBob, "/expenses", fmt.Sprintf(`{"amount":%d}`, amount)) }
	approve := func(tok, id string, hdr ...string) (int, string) {
		return f.do(tok, "POST", "/expenses/"+id+"/approve", "", append([]string{"If-Match", `"1.z0"`}, hdr...)...)
	}
	voted := func(id string) string {
		t.Helper()
		r := f.make(apCarol, "/approval_requests", `{"operation":"approve_expense","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		if code, b := f.vote(apDave, r); code != 201 {
			t.Fatalf("the vote: %d %s", code, b)
		}
		return r
	}
	if code, b := approve(apCarol, expense(500)); code != 200 {
		t.Errorf("carol approves a small expense: %d %s", code, b)
	}

	large := expense(5000)
	code, b := approve(apCarol, large)
	mustHave(t, "carol approves a large one alone", code, b, 403, `"row":"large-needs-a-second-yes"`, `"approvable":true`)
	code, b = f.do(apCarol, "GET", "/expenses/"+large, "", "Accept", "application/vnd.z0+json")
	mustHave(t, "the document that carol reads", code, b, 200, `"_approvable":[{"name":"approve","operation":"approve_expense"}]`)
	cs := mcpAs(t, ts.URL, "n-carol.agent.n-x") // (whoever signs in to /mcp acts as an agent of a person)
	if text, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/expenses") + "/" + large, "control": "approve", "version": 1}); !isErr || !strings.Contains(text, "waits for the approval of others") {
		t.Errorf("the agent of carol runs it: %v %s, want that it waits", isErr, text)
	}
	if code, b := approve(apDave, large); code != 404 || strings.Contains(b, "approvable") {
		t.Errorf("dave of the sales approves it: %d %s, want 404", code, b)
	}
	code, b = approve(apBob, large)
	mustHave(t, "bob, whose expense it is", code, b, 403, `"row":"not-your-own"`)
	if strings.Contains(b, "approvable") {
		t.Errorf("bob is told that a yes of others would let him approve his own: %s", b)
	}

	// the second yes cannot be gone round: what is approved stays, and nobody changes the amount and approves in one write
	small := expense(500)
	patch := func(tok, id, version, body string) (int, string) {
		return f.do(tok, "PATCH", "/expenses/"+id, body, "If-Match", `"`+version+`.z0"`, "Content-Type", "application/merge-patch+json")
	}
	for _, tok := range []string{apBob, apCarol} {
		if code, b := patch(tok, small, "1", `{"amount":900,"status":"approved"}`); code != 403 {
			t.Errorf("%s changes the amount and approves in one write: %d %s, want 403", tok, code, b)
		}
	}
	if code, b := f.do(apBob, "POST", "/expenses", `{"amount":5000,"status":"approved"}`); code == 201 {
		t.Errorf("bob makes an expense that is approved: %s", b)
	}
	if code, b := patch(apBob, small, "1", `{"amount":600}`); code != 200 {
		t.Errorf("bob changes his expense before it is approved: %d %s", code, b)
	}
	if code, b := f.do(apCarol, "POST", "/expenses/"+small+"/approve", "", "If-Match", `"2.z0"`); code != 200 {
		t.Errorf("carol approves it: %d %s", code, b)
	}
	code, b = patch(apBob, small, "3", `{"amount":90000}`)
	mustHave(t, "bob changes what is approved", code, b, 403, `"row":"approved-stays"`)
	code, b = f.do(apBob, "DELETE", "/expenses/"+small, "", "If-Match", `"3.z0"`)
	mustHave(t, "bob deletes what is approved", code, b, 403, `"row":"approved-stays"`)

	memberships := f.get(apAlice, "/decisions?resource=membership")["items"].([]any)[0].(map[string]any)
	ownersAlone, _ := json.Marshal(tableOf("[" + ownersRow + "]"))
	v := f.make(apAlice, "/decision_versions", `{"decision_id":"`+memberships["id"].(string)+`","table":`+string(ownersAlone)+`}`)
	if code, b := f.run(apAlice, memberships["id"].(string), v, ""); code != 200 {
		t.Fatalf("the memberships with no row to read one's own: %d %s", code, b)
	}
	code, b = approve(apCarol, large)
	mustHave(t, "the same with no row to read one's own", code, b, 403, `"row":"large-needs-a-second-yes"`)
	_, doc := f.do(apCarol, "GET", "/expenses/"+large, "", "Accept", "application/vnd.z0+json")
	if strings.Contains(b+doc, "approvable") {
		t.Errorf("carol is told what she may not read: %s %s", b, doc)
	}
	if code, b := approve(apCarol, large, "Approval-Request", voted(large)); code != 200 {
		t.Errorf("carol approves it with the yes of somebody else: %d %s", code, b)
	}
}

// Pledge keeps who wrote it, and its state changes by the step approve alone: what the samples of the pages say of "not by who wrote it" is tried on it.
type Pledge struct{ Schema }

func (Pledge) Fields() []Field {
	return []Field{Int("amount"), Enum("status").Values("new", "approved", "paid").Default("new").Strict()}
}
func (Pledge) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("new")}
}
func (Pledge) Writers() bool { return true }

// The rows of the pages by which nobody approves what they wrote, beside a row that lets everybody do everything: whoever approves the pledge of somebody else
// changes nothing of it in the same request, for the set of its writers has them only once that is written, and nobody does after it. An edit before it and the
// step alone are as they were, by its route and by a PATCH.
func TestTheSamplesOfThePagesPartTheEditFromTheStep(t *testing.T) {
	t.Parallel()
	for page, first := range map[string]string{"docs/policy.md": "approved-stays", "docs/policy-reference.md": "four-eyes"} {
		text, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		var rows []json.RawMessage
		for _, b := range jsonBlock.FindAllStringSubmatch(string(text), -1) {
			if !strings.HasPrefix(b[1], `{"key": "`+first+`"`) {
				continue
			}
			for d := json.NewDecoder(strings.NewReader(b[1])); d.More(); {
				var row json.RawMessage
				if err := d.Decode(&row); err != nil {
					t.Fatal(err)
				}
				rows = append(rows, row)
			}
		}
		if len(rows) < 3 {
			t.Errorf("%s has %d rows that begin with %q", page, len(rows), first)
		}
		table, err := json.Marshal([]any{map[string]any{"name": "pledge", "resource": "pledge", "table": map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}},
			"default": map[string]string{"effect": "deny"}, "rows": append(rows, json.RawMessage(allowRow))}}})
		if err != nil {
			t.Fatal(err)
		}
		schemas, opts := []Interface{Pledge{}}, []Option{WithAuth(authRes, apBoth, "https://idp.example.com"), FixtureTables(table)}
		a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		after(t, a.Close)
		f := &apFix{t, a}
		pledge := func() string { return "/pledges/" + f.make(apBob, "/pledges", `{"amount":100}`) }
		write := func(want int, row, who, method, path, body, version string) {
			t.Helper()
			code, b := f.do(who, method, path, body, "If-Match", `"`+version+`.z0"`)
			if code != want || row != "" && !strings.Contains(b, `"row":"`+row+`"`) {
				t.Errorf("%s: %s %s %s by %s: %d %s, want %d %s", page, method, path, body, who, code, b, want, row)
			}
		}
		his := pledge()
		write(403, "", apBob, "POST", his+"/approve", "", "1")
		write(403, "approved-by-the-step-alone", apCarol, "PATCH", his, `{"amount":900,"status":"approved"}`, "1")
		if got := f.get(apCarol, his); got["amount"] != 100.0 || got["status"] != "new" {
			t.Errorf("%s: after the refusal the pledge is %v", page, got)
		}
		write(200, "", apCarol, "PATCH", his, `{"status":"approved"}`, "1")
		for _, who := range []string{apBob, apCarol} { // what was approved stays, for who wrote it and for who approved it
			write(403, "approved-stays", who, "PATCH", his, `{"amount":900}`, "2")
			write(403, "approved-stays", who, "DELETE", his, "", "2")
		}
		write(200, "", apCarol, "POST", pledge()+"/approve", "", "1")
		edited := pledge()
		write(200, "", apCarol, "PATCH", edited, `{"amount":900}`, "1")
		write(403, "", apCarol, "POST", edited+"/approve", "", "2") // she is one of its writers now
	}
}

// blocksUnder are the JSON blocks of a page from the heading on, up to the text until ("" for the end of the page).
func blocksUnder(t *testing.T, page, heading, until string) (out []string) {
	t.Helper()
	text, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	_, part, found := strings.Cut(string(text), "\n"+heading+"\n")
	if found && until != "" {
		part, _, found = strings.Cut(part, until)
	}
	if !found {
		t.Fatalf("%s has no %q with %q after it", page, heading, until)
	}
	for _, b := range jsonBlock.FindAllStringSubmatch(part, -1) {
		out = append(out, b[1])
	}
	return out
}

// SupplierBill, PayRun, PayRunLine, Colleague and Controller are the resources of a sample of docs/policy-reference.md and of one of docs/policy-example.md.
type (
	SupplierBill struct {
		Schema
		indexed bool // its created_by
	}
	PayRun     struct{ Schema }
	PayRunLine struct{ Schema }
	Colleague  struct{ Schema }
	Controller struct{ Schema }
)

func (SupplierBill) Fields() []Field { return []Field{Int("amount")} }
func (b SupplierBill) Indexes() []Index {
	if b.indexed {
		return []Index{Fields("created_by")}
	}
	return nil
}
func (PayRun) Fields() []Field {
	return []Field{Enum("status").Values("new", "released").Default("new")}
}
func (PayRun) Actions() []Action {
	return []Action{Act("release").Sets("status", "released").From("new")}
}
func (PayRunLine) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }
func (PayRunLine) Edges() []Edge {
	return []Edge{To("pay_run", PayRun{}), To("supplier_bill", SupplierBill{})}
}
func (Colleague) Fields() []Field  { return []Field{String("name").MaxLen(20)} }
func (Colleague) Actor() bool      { return true }
func (Controller) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }
func (Controller) Edges() []Edge   { return []Edge{To("user", Colleague{})} }

// payRuns is an application of schemas with the owner n-alice, everything open but what entries say of a resource.
func payRuns(t *testing.T, schemas []Interface, entries ...string) *apFix {
	t.Helper()
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), seedOf(entries...)}
	a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &apFix{t, a}
}

// payRunTable is the entry of the table of pay_run with the inputs and a deny row, beside one that lets everybody do everything.
func payRunTable(inputs, deny string) string {
	return `{"name":"pay-runs","resource":"pay_run","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":` + inputs + `,"rows":[` + allowRow + `,` + deny + `]}}`
}

// The pair of the page of a read by a field that leads an index already: the first is refused in words that ask for no index on that field, and the second is
// saved, with the one warning the page speaks of, and keeps a pay run from whoever wrote a bill in it.
func TestTheSampleOfAListByWhoAsks(t *testing.T) {
	t.Parallel()
	pair := blocksUnder(t, "docs/policy-reference.md", "#### A list by who asks, then the count", "These are warnings only:")
	if len(pair) != 2 {
		t.Fatalf("%d blocks, want the read before and after", len(pair))
	}
	const deny = `{"key":"not-your-own-bills","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"release"},{"field":"$input.own_bills","gte":1}]}}`
	f := payRuns(t, []Interface{SupplierBill{}, PayRun{}, PayRunLine{}}, firstTable("supplier_bill", "all", ""), firstTable("pay_run_line", "all", ""), payRunTable(pair[1], deny))
	var rules struct{ Items []struct{ ID string } }
	if _, b := f.do(apAlice, "GET", "/decisions?resource=pay_run", ""); json.Unmarshal([]byte(b), &rules) != nil || len(rules.Items) != 1 {
		t.Fatalf("the rule of the pay run: %s", b)
	}
	save := func(inputs string) (int, string) {
		var entry struct{ Table json.RawMessage }
		if err := json.Unmarshal([]byte(payRunTable(inputs, deny)), &entry); err != nil {
			t.Fatal(err)
		}
		return f.do(apAlice, "POST", "/decision_versions", `{"decision_id":"`+rules.Items[0].ID+`","table":`+string(entry.Table)+`}`)
	}
	code, b := save(pair[0])
	mustHave(t, "the read before", code, b, 422, "unindexed_read", "/inputs/1", "id leads one, but `in` does not narrow", `z0.Fields(\"created_by\")`, "A list by who asks, then the count")
	if strings.Contains(b, "declare") {
		t.Errorf("the refusal advises an index that is there: %s", b)
	}
	code, b = save(pair[1])
	if mustHave(t, "the read after", code, b, 201, `"field":"/inputs/0"`); strings.Count(b, `"unindexed_read"`) != 1 {
		t.Errorf("the read after is warned of otherwise than once, for its list: %s", b)
	}
	// with the index that the page names the first way is in force from the first start, and nothing is warned of
	indexed := payRuns(t, []Interface{SupplierBill{indexed: true}, PayRun{}, PayRunLine{}}, firstTable("supplier_bill", "all", ""), firstTable("pay_run_line", "all", ""), payRunTable(pair[0], deny))
	if code, b = indexed.do(apAlice, "GET", "/decision_versions?limit=100", ""); code != 200 || !strings.Contains(b, `"run_bills"`) || strings.Contains(b, "unindexed_read") {
		t.Errorf("the read before, with the index: %d %s", code, b)
	}
	bill, run := f.make(apBob, "/supplier_bills", `{"amount":5}`), f.make(apCarol, "/pay_runs", `{}`)
	f.make(apCarol, "/pay_run_lines", `{"pay_run_id":"`+run+`","supplier_bill_id":"`+bill+`"}`)
	code, b = f.do(apBob, "POST", "/pay_runs/"+run+"/release", "", "If-Match", `"1.z0"`)
	mustHave(t, "a pay run with a bill of who asks", code, b, 403, "not-your-own-bills")
	code, b = f.do(apDave, "POST", "/pay_runs/"+run+"/release", "", "If-Match", `"1.z0"`)
	mustHave(t, "a pay run with none of who asks", code, b, 200)
}

// controlGroup is the control group of docs/policy-example.md as it is written there, with colleagues, two of whom are controllers when seated: the table of the pay run
// without some of its text, and the entries by which the group votes, or votes in their place.
func controlGroup(t *testing.T, seated bool, votes []string, without ...string) (f *apFix, people map[string]string) {
	t.Helper()
	blocks := blocksUnder(t, "docs/policy-example.md", "## A yes of the control group", "")
	if len(blocks) != 2 {
		t.Fatalf("%d blocks, want the table of the pay run and the entries of the votes", len(blocks))
	}
	var run struct{ Inputs, Rows json.RawMessage }
	var entries []json.RawMessage
	if err := errors.Join(json.Unmarshal([]byte(blocks[0]), &run), json.Unmarshal([]byte(blocks[1]), &entries)); err != nil || len(entries) != 2 {
		t.Fatalf("the blocks: %v", err)
	}
	for _, text := range without {
		if !strings.Contains(string(run.Inputs), text) {
			t.Fatalf("the inputs of the page have no %s", text)
		}
		run.Inputs = json.RawMessage(strings.Replace(string(run.Inputs), text, "", 1))
	}
	if votes == nil {
		votes = []string{coreWithRows(t, string(entries[0])), coreWithRows(t, string(entries[1]))}
	}
	row := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(run.Rows)), "["), "]")
	return colleagues(t, seated, append([]string{firstTable("controller", "all", ""), payRunTable(string(run.Inputs), row)}, votes...)...)
}

// colleagues is an application of pay runs and controllers with cora, carl and dan among the colleagues; cora and carl are controllers when seated.
func colleagues(t *testing.T, seated bool, entries ...string) (f *apFix, people map[string]string) {
	t.Helper()
	f = payRuns(t, []Interface{PayRun{}, Colleague{}, Controller{}}, append([]string{firstTable("colleague", "all", "")}, entries...)...)
	people = map[string]string{}
	for _, name := range []string{"cora", "carl", "dan"} {
		people[name] = f.make(apAlice, "/colleagues", `{"name":"`+name+`"}`)
	}
	for _, name := range []string{"cora", "carl"} {
		if seated {
			f.make(apAlice, "/controllers", `{"user_id":"`+people[name]+`"}`)
		}
	}
	return f, people
}

// aFlow is the id by which a flow writes, and aBot the one of an AI with an account of its own.
const (
	aFlow = "6b1a0f0e-0000-4000-8000-0000000000f1"
	aBot  = "6b1a0f0e-0000-4000-8000-0000000000b0"
)

// The control group of the page: the yes of one of it lets a pay run out, signed in capitals too, and that of nobody else does, whoever may vote. Nobody is told that a
// yes would.
// Law: Intersects.one_yes_of_the_group
// Law: Kinds.counted_own_vote_is_a_persons
// Law: Controls.votes_of_a_group_no_word
func TestTheControlGroupOfThePolicyPage(t *testing.T) {
	t.Parallel()
	if testdb.Protected() {
		// The example grants votes by a business list, which two logins refuse.
		blocks := blocksUnder(t, "docs/policy-example.md", "## A yes of the control group", "")
		var entries []json.RawMessage
		if err := json.Unmarshal([]byte(blocks[1]), &entries); err != nil {
			t.Fatal(err)
		}
		schemas := []Interface{PayRun{}, Colleague{}, Controller{}}
		opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), seedOf(firstTable("colleague", "all", ""), firstTable("controller", "all", ""), coreWithRows(t, string(entries[0])), coreWithRows(t, string(entries[1])))}
		a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
		if a != nil {
			a.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "cannot list controller") {
			t.Fatalf("expected the forbidden business list: %v", err)
		}
		return
	}
	asked := func(f *apFix) (path, request string) {
		path = "/pay_runs/" + f.make(apAlice, "/pay_runs", `{}`)
		return path, f.make(apAlice, "/approval_requests", `{"operation":"release_pay_run","record_id":"`+strings.TrimPrefix(path, "/pay_runs/")+`","input":{},"expires_at":"`+inAnHour()+`"}`)
	}
	release := func(f *apFix, path, request string) (int, string) {
		return f.do(apAlice, "POST", path+"/release", "{}", "If-Match", `"1.z0"`, "Approval-Request", request)
	}
	voted := func(f *apFix, who string, want int) {
		t.Helper()
		path, request := asked(f)
		if code, b := f.vote(who, request); code != 201 {
			t.Fatalf("the vote of %s: %d %s", who, code, b)
		}
		code, b := release(f, path, request)
		if want == 200 {
			mustHave(t, "a release with the vote of "+who, code, b, 200)
			return
		}
		mustHave(t, "a release with the vote of "+who, code, b, 403, `"row":"needs-the-control-group"`)
		if strings.Contains(b, "approvable") {
			t.Errorf("the refusal gives the word: %s", b)
		}
	}

	// as the page has it: the group votes, by the entries of it, and dan does not
	f, people := controlGroup(t, true, nil)
	path, request := asked(f)
	if code, b := f.vote(people["dan"]+".person", request); code/100 != 4 {
		t.Errorf("the vote of somebody who is no controller: %d %s", code, b)
	}
	code, b := f.do(apAlice, "GET", path, "", "Accept", "application/vnd.z0+json")
	if mustHave(t, "the document of the pay run", code, b, 200); strings.Contains(b, "_approvable") {
		t.Errorf("the document gives the word: %s", b)
	}
	code, b = release(f, path, request)
	mustHave(t, "a release with no vote", code, b, 403, `"row":"needs-the-control-group"`)
	voted(f, people["cora"]+".person", 200)

	// the group sees the votes on a pay run, and none on anything else
	var rules struct{ Items []struct{ ID string } }
	if _, b := f.do(apAlice, "GET", "/decisions?resource=pay_run", ""); json.Unmarshal([]byte(b), &rules) != nil || len(rules.Items) != 1 {
		t.Fatalf("the rule of the pay run: %s", b)
	}
	rule := rules.Items[0].ID
	version := f.make(apAlice, "/decision_versions", `{"decision_id":"`+rule+`","table":`+emptyTable+`}`)
	board := f.make(apAlice, "/approvals", `{"approval_request_id":"`+f.make(apAlice, "/approval_requests", activateRequest(rule, version, inAnHour()))+`","verdict":"approve","reason":"for the board alone"}`)
	code, b = f.do(people["carl"]+".person", "GET", "/approvals", "")
	if mustHave(t, "the votes that a controller lists", code, b, 200, `"created_by":"`+people["cora"]+`"`); strings.Contains(b, board) || strings.Contains(b, "for the board alone") {
		t.Errorf("a controller lists the vote on another operation: %s", b)
	}
	if code, b = f.do(people["carl"]+".person", "GET", "/approvals/"+board, ""); code != 404 {
		t.Errorf("a controller gets the vote on another operation: %d %s", code, b)
	}

	// whoever may vote
	open := []string{firstTable("approval", "all", ""), firstTable("approval_request", "all", "")}
	f, people = controlGroup(t, true, open)
	for _, who := range []string{people["dan"] + ".person", "auth0/cora.person", aFlow + ".service", aBot + ".agent", people["cora"] + ".agent." + aBot, people["cora"] + ".person.n-portal"} {
		voted(f, who, 403)
	}
	voted(f, people["carl"]+".person", 200)
	voted(f, strings.ToUpper(people["cora"])+".person", 200)

	f, people = controlGroup(t, false, open)
	voted(f, people["cora"]+".person", 403)

	// without the kind the yes of an AI that works for one of the group is theirs, and that of a flow is still nobody's
	f, people = controlGroup(t, true, open, `,
    {"field": "created_kind", "eq": "person"}, {"field": "created_via", "eq": null}`)
	voted(f, people["cora"]+".agent."+aBot, 200)
	voted(f, aFlow+".service", 403)
	voted(f, aBot+".agent", 403)
}

// An allow row "no controller wrote it" admits what a flow of theirs and their AI with an account of its own wrote, and with the kind beside it a person's alone.
// Law: Kinds.persons_outside_wrote
func TestNoMemberWroteItAsksForThePersonToo(t *testing.T) {
	t.Parallel()
	const group = `{"name":"group","value":{"values":{"resource":"controller","field":"user_id"}}}`
	for beside, admits := range map[string][]string{`,{"field":"created_kind","eq":"person"}`: {"dan"}, "": {"dan", "a flow", "a bot"}} {
		f, people := colleagues(t, true, firstTable("controller", "all", ""), `{"name":"pay-runs","resource":"pay_run","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[`+group+`],"rows":[`+
			`{"key":"all-but","then":{"effect":"allow"},"when":{"field":"$request.action","ne":"release"}},`+
			`{"key":"no-controller-wrote-it","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"release"},{"field":"created_by","not_in":{"ref":"$input.group"}}`+beside+`]}}]}}`)
		for name, who := range map[string]string{"dan": people["dan"] + ".person", "a flow": aFlow + ".service", "a bot": aBot + ".agent", "cora": people["cora"] + ".person",
			"cora in capitals": strings.ToUpper(people["cora"]) + ".person", "cora's AI": people["cora"] + ".agent." + aBot} {
			code, b := f.do(apAlice, "POST", "/pay_runs/"+f.make(who, "/pay_runs", `{}`)+"/release", "{}", "If-Match", `"1.z0"`)
			if (code == 200) != slices.Contains(admits, name) {
				t.Errorf("a pay run that %s wrote, beside %q: %d %s", name, beside, code, b)
			}
		}
	}
}

// Which step the rows refuse for who wrote the record, one of a group, is said to whoever may read the group, and to nobody else.
// Law: Controls.untold_people_tell
func TestAStepRefusedForWhoIsInAGroupIsToldWhereTheGroupIs(t *testing.T) {
	t.Parallel()
	const group = `{"name":"group","value":{"values":{"resource":"controller","field":"user_id"}}}`
	for controllers, told := range map[string]bool{firstTable("controller", "all", ""): true, firstTable("controller", "owners", `{"field":"$actor.id","eq":"n-alice"}`): false} {
		f, people := colleagues(t, true, controllers, payRunTable("["+group+"]", `{"key":"not-of-a-controller","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"release"},{"field":"created_by","in":{"ref":"$input.group"}}]}}`))
		path := "/pay_runs/" + f.make(people["cora"]+".person", "/pay_runs", `{}`)
		code, b := f.do(people["dan"]+".person", "GET", path, "", "Accept", "application/vnd.z0+json")
		if mustHave(t, "the document", code, b, 200); strings.Contains(b, `"row":"not-of-a-controller"`) != told {
			t.Errorf("whether the group is read by dan is %v, and the document says %s", told, b)
		}
		code, b = f.do(people["dan"]+".person", "POST", path+"/release", "{}", "If-Match", `"1.z0"`)
		mustHave(t, "the release", code, b, 403, `"row":"not-of-a-controller"`)
	}
}

// A rule counts by who made the record judged, signed in capitals too: what a flow or somebody of another issuer made is nobody's. What hangs on that count is said
// where who made it is shown: the step that is somebody else's and the word that a yes would do. Where it is hidden neither is, not to who made it either.
// Law: Intersects.eq_is_in_one
// Law: Controls.masked_field_tells
func TestACountByWhoMadeTheRecord(t *testing.T) {
	t.Parallel()
	const (
		seats  = `{"name":"seats","value":{"count":{"resource":"controller","where":{"field":"user_id","eq":{"ref":"$record.created_by"}}}}}`
		ofOne  = `{"key":"of-a-controller","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"release"},{"field":"$input.seats","gte":1}]}}`
		writes = `{"key":"writes","then":{"effect":"allow"},"when":{"field":"$request.action","not_in":["get","list"]}}`
	)
	needs := strings.Replace(waDeny("needs-a-vote", waLacks(1)), `"approve"`, `"release"`, 1)
	for fields, shown := range map[string]bool{"": true, `,"fields":["status"]`: false} {
		for _, votes := range []bool{false, true} {
			inputs, rows := seats, `{"key":"reads","then":{"effect":"allow"`+fields+`},"when":{"field":"$request.action","in":["get","list"]}},`+writes+","+ofOne
			if votes {
				inputs, rows = seats+","+waCounted(""), rows+","+needs
			}
			f, people := colleagues(t, true, firstTable("controller", "all", ""), `{"name":"pay-runs","resource":"pay_run","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"inputs":[`+inputs+`],"rows":[`+rows+`]}}`)
			cora, dan := people["cora"]+".person", people["dan"]+".person"
			for _, c := range []struct {
				maker, asks string
				of          bool // the maker is a controller
			}{{cora, dan, true}, {strings.ToUpper(people["cora"]) + ".person", dan, true}, {cora, cora, true}, {dan, cora, false}, {dan, dan, false}, {aFlow + ".service", dan, false}, {"auth0-x.person", dan, false}} {
				path := "/pay_runs/" + f.make(c.maker, "/pay_runs", `{}`)
				code, doc := f.do(c.asks, "GET", path, "", "Accept", "application/vnd.z0+json")
				mustHave(t, "the document", code, doc, 200)
				if told := strings.Contains(doc, `"row":"of-a-controller"`); told != (shown && c.of) {
					t.Errorf("made by %s, asked by %s, who made it shown %v: the document says whose step it is %v: %s", c.maker, c.asks, shown, told, doc)
				}
				waits := votes && shown && !c.of
				if told := strings.Contains(doc, `"_approvable"`); told != waits {
					t.Errorf("made by %s, asked by %s, who made it shown %v: the document says that it waits %v: %s", c.maker, c.asks, shown, told, doc)
				}
				code, b := f.do(c.asks, "POST", path+"/release", "{}", "If-Match", `"1.z0"`)
				switch {
				case c.of:
					mustHave(t, "the release", code, b, 403, `"row":"of-a-controller"`)
				case votes:
					mustHave(t, "the release", code, b, 403, `"row":"needs-a-vote"`)
				default:
					mustHave(t, "the release", code, b, 200)
				}
				if strings.Contains(b, `"approvable"`) != waits {
					t.Errorf("made by %s, asked by %s, who made it shown %v: the refusal says %s", c.maker, c.asks, shown, b)
				}
			}
		}
	}
}

// Who wrote a record beside its first and its last hand is in no answer, so a count that asks it is told to nobody.
// Law: Controls.masked_field_tells
func TestACountOfWhatSomebodyWroteIsNotTold(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	f.rules("waiver", "", waEveryone)
	id := f.make(apBob, "/waivers", `{"amount":5}`)
	for says, rows := range map[string][]string{
		"approvable": {waEveryone, waDeny("needs-a-vote", waLacks(1)), waDeny("gate", `{"field":"$input.n","gte":1}`)},
		"near":       {`{"key":"reads","when":{"field":"$request.action","ne":"approve"},"then":{"effect":"allow"}}`, waAllow("with", `{"field":"$input.n","gte":1},{"field":"amount","gte":100}`)},
	} {
		f.rules("waiver", waCounted("")+","+waCount("n", "waiver", `{"field":"writers","intersects":{"set":["n-carol"]}}`), rows...)
		var said []string
		for _, second := range []string{apBob, apCarol} {
			other := f.make(apBob, "/waivers", `{"amount":1}`)
			for i, who := range []string{second, apBob} {
				if code, b := f.do(who, "PATCH", "/waivers/"+other, fmt.Sprintf(`{"amount":%d}`, i+2), "If-Match", fmt.Sprintf(`"%d.z0"`, i+1)); code != 200 {
					t.Fatalf("the patch: %d %s", code, b)
				}
			}
			_, _, _, refusal := f.approve(apAlice, id)
			said = append(said, refusal+must200(f, apAlice, "/waivers/"+id))
			if code, b := f.do(apBob, "DELETE", "/waivers/"+other, "", "If-Match", `"3.z0"`); code != 204 {
				t.Fatalf("the delete: %d %s", code, b)
			}
		}
		if said[0] != said[1] {
			t.Errorf("%s says who wrote a record:\n%s\n%s", says, said[0], said[1])
		}
	}
}

// The document says of each write that waits its name, its operation and what it takes; a list never does; a read that cites the request, once it has its
// votes, shows the control with the header that runs it, and no other control has that header. A create and an edit that wait say so in their 403.
func TestTheDocumentSaysWhatWaitsAndHowItRuns(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	needs := `{"key":"needs-a-vote","when":{"all":[{"field":"$request.action","in":["approve","settle","delete","create","patch","reopen"]},{"field":"$actor.id","ne":"n-dave"},` + waLacks(1) + `]},"then":{"effect":"deny"}}`
	f.rules("waiver", waCounted(""), waEveryone, needs)
	id := f.make(apDave, "/waivers", `{"amount":5}`)
	code, b := f.do(apBob, "GET", "/waivers/"+id, "", "Accept", "application/vnd.z0+json")
	var doc struct {
		Waits []map[string]any `json:"_approvable"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		t.Fatalf("the waiver: %d %s", code, b)
	}
	got := map[any]map[string]any{}
	for _, w := range doc.Waits {
		got[w["name"]] = w
	}
	fields, _ := got["settle"]["fields"].([]any)
	if len(got) != 4 || got["approve"]["operation"] != "approve_waiver" || got["approve"]["fields"] != nil || got["delete"]["operation"] != "delete_waiver" || len(fields) != 1 || got["patch"] == nil {
		t.Errorf("the document says %v waits; want approve, delete, patch and settle, which takes an amount (reopen has no way from here)", doc.Waits)
	}
	if strings.Contains(b, "_refused") { // what waits is said once
		t.Errorf("the document says of a step that waits that it is somebody else's: %s", b)
	}
	if code, b := f.do(apBob, "GET", "/waivers", "", "Accept", "application/vnd.z0+json"); code != 200 || strings.Contains(b, "_approvable") {
		t.Errorf("a list: %d %s, want no word of what waits", code, b)
	}
	if code, b := f.do(apDave, "GET", "/waivers/"+id, "", "Accept", "application/vnd.z0+json"); code != 200 || strings.Contains(b, "_approvable") {
		t.Errorf("the document of somebody for whom nothing waits: %d %s", code, b)
	}
	code, b = f.do(apBob, "POST", "/waivers", `{"amount":7}`)
	mustHave(t, "a create that waits", code, b, 403, `"approvable":true`)
	code, b = f.do(apBob, "PATCH", "/waivers/"+id, `{"amount":7}`, "If-Match", `"1.z0"`)
	mustHave(t, "an edit that waits", code, b, 403, `"approvable":true`)

	r := f.make(apBob, "/approval_requests", `{"operation":"settle_waiver","record_id":"`+id+`","input":{"amount":9},"expires_at":"`+inAnHour()+`"}`)
	if _, controls := f.waits(apBob, id, "Approval-Request", r); controls["settle"] != nil {
		t.Error("the control is there before anybody voted")
	}
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("the vote: %d %s", code, b)
	}
	names, controls := f.waits(apBob, id, "Approval-Request", r)
	headers, _ := controls["settle"]["headers"].(map[string]any)
	if headers["Approval-Request"] != r || headers["If-Match"] != `"1.z0"` || slices.Contains(names, "settle") {
		t.Errorf("a read that cites the voted request: the control %v, what waits %v", controls["settle"], names)
	}
	for name, c := range controls {
		if h, _ := c["headers"].(map[string]any); name != "settle" && h["Approval-Request"] != nil {
			t.Errorf("the control %s, which the request is not for, cites it", name)
		}
	}
	if _, controls := f.waits(apBob, id); controls["settle"] != nil {
		t.Error("a read that cites nothing shows the control")
	}
	code, b = f.do(apBob, "POST", "/waivers/"+id+"/settle", `{"amount":9}`, "If-Match", `"1.z0"`, "Approval-Request", r)
	mustHave(t, "the run by the control", code, b, 200)
}

// The catalogue says which resources act: an id in created_by is of a record of one of them.
func TestTheCatalogueSaysWhichResourcesAct(t *testing.T) {
	t.Parallel()
	f := waApp(t)
	for _, path := range []string{"/catalogue.json", "/catalogue.json?view=compact"} {
		code, b := f.do(apAlice, "GET", path, "")
		var doc struct {
			Resources []struct {
				Name  string
				Actor bool
			}
		}
		if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
			t.Fatalf("%s: %d %v", path, code, err)
		}
		var acts []string
		for _, r := range doc.Resources {
			if r.Actor {
				acts = append(acts, r.Name)
			}
		}
		if !slices.Equal(acts, []string{"flow"}) || strings.Contains(b, `"actor":false`) {
			t.Errorf("%s: the resources that act are %v, want flow alone", path, acts)
		}
	}
}

// ---- confirms ----

// The tests of z0-laws Z0laws/ConfirmFact.lean: Handler.Confirms names the actions of Only whose write by the
// handler's own mark, with nobody behind it, needs no row. The rows of each test say "create" and nothing else (no row for the action) or deny
// the actions (deny-all beyond the create), so only the stage can admit them.

// An Attest has prove, a confirming action with an Enum edge and an Input; lock, an owned edge that is no fact; tag, an owned Input.
type Attest struct{ Schema }

func (Attest) Fields() []Field {
	return []Field{String("note").MaxLen(20).Default(""), String("ref").MaxLen(20).Default(""), Enum("state").Values("new", "proved", "locked").Default("new")}
}
func (Attest) Actions() []Action {
	return []Action{Act("prove").Sets("state", "proved").From("new").Input("note"), Act("lock").Sets("state", "locked").From("new", "proved"), Act("tag").Input("ref")}
}

// An AttestNote's Hook proves the attest target through its Writer: a Hook's inner write.
type AttestNote struct{ Schema }

func (AttestNote) Fields() []Field { return []Field{String("target").MaxLen(40).Default("")} }
func (AttestNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		return WriterFrom(ctx).Patch("attest", rec["target"].(string), map[string]any{"state": "proved"})
	}
}

func init() {
	rowsOf[reflect.TypeOf(Attest{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(AttestNote{})] = "[" + allowRow + "]"
}

const (
	// createOnlyRows say nothing of any action: only the create and the read are allowed (a refusal of a record the rows do not let be read is a 404).
	createOnlyRows = `[{"key":"create","when":{"field":"$request.action","in":["create","get"]},"then":{"effect":"allow"}}]`
	// denyActionRows deny every action and every patch, and allow the create: deny-all beyond create.
	denyActionRows = `[{"key":"deny","when":{"field":"$request.action","in":["prove","lock","tag","patch","update"]},"then":{"effect":"deny"}},` +
		`{"key":"create","when":{"field":"$request.action","in":["create","get"]},"then":{"effect":"allow"}}]`
	allowAllRows = "[" + allowRow + "]"
)

var attestOnly = []Need{{"attest", "prove"}, {"attest", "lock"}, {"attest", "tag"}}

// attestWorld is an App of attests with the handler keeper, which owns every action and confirms prove, and rival, a name only. fn is the
// keeper's Func (nil: none).
func attestWorld(t *testing.T, fn func(context.Context, http.Handler, Event) error) (w *flowWorld, keeper, rival Handler) {
	t.Helper()
	k := Handler{Name: "keeper", Func: fn, Only: attestOnly, Confirms: []Need{{"attest", "prove"}}}
	if fn != nil {
		k.Resources = []string{"attest"}
	}
	keeper, o1 := plugHandler(k)
	rival, o2 := plugHandler(Handler{Name: "rival"})
	return worldOf(t, postgresApp, []Interface{Attest{}, AttestNote{}}, o1, o2, owned, asAnnUnlessOwner), keeper, rival
}

func (w *flowWorld) setRows(rows string) { activate(w.t, w.app, "", Attest{}, rows) }

// attest makes a attest as the keeper, under the rows now in force.
func (w *flowWorld) attest(keeper Handler) string {
	w.t.Helper()
	var rec map[string]any
	if err := Do(w.app.Context(w.t.Context()), AsHandler(keeper), func(tx Tx) (err error) { rec, err = tx.Create("attest", map[string]any{}); return err }); err != nil {
		w.t.Fatalf("the attest: %v", err)
	}
	return rec["id"].(string)
}

func (w *flowWorld) do(a Authority, fn func(Tx) error) error {
	w.t.Helper()
	return Do(w.app.Context(w.t.Context()), a, fn)
}

func (w *flowWorld) act(a Authority, id, action string, body map[string]any) error {
	w.t.Helper()
	return w.do(a, func(tx Tx) error { _, err := tx.Action("attest", id, action, body); return err })
}

func (w *flowWorld) stateOf(id string) string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(w.t.Context(), `SELECT state FROM attests WHERE id = $1`, id).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// (1, fact_admits_holder, d2_witness) The keeper's own prove, by AsHandler, commits under rows that say nothing of it and under rows that deny it.
func TestAConfirmingWriteOfTheHandlerNeedsNoRow(t *testing.T) {
	t.Parallel()
	for name, rows := range map[string]string{"no row": createOnlyRows, "deny-all": denyActionRows} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, keeper, _ := attestWorld(t, nil)
			id := w.attest(keeper)
			w.setRows(rows)
			if err := w.act(AsHandler(keeper), id, "prove", map[string]any{"note": "ok"}); err != nil || w.stateOf(id) != "proved" {
				t.Errorf("the keeper's prove: %v, state %q, want nil and proved", err, w.stateOf(id))
			}
			// a PATCH that derives it, with no route, is the same write (Request.Move on a PATCH)
			id = w.attest(keeper)
			if err := w.do(AsHandler(keeper), func(tx Tx) error { _, err := tx.Patch("attest", id, map[string]any{"state": "proved"}); return err }); err != nil || w.stateOf(id) != "proved" {
				t.Errorf("the keeper's PATCH that derives prove: %v, state %q, want nil and proved", err, w.stateOf(id))
			}
		})
	}
}

// (1, write_back_default) The keeper's write-back, with no authority given, is the same request: its prove commits with no row.
func TestAConfirmingWriteBackNeedsNoRow(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	for name, rows := range map[string]string{"no row": createOnlyRows, "deny-all": denyActionRows} {
		t.Run(name, func(t *testing.T) {
			got := make(chan int, 4)
			w, keeper, _ := attestWorld(t, func(ctx context.Context, api http.Handler, e Event) error {
				if e.Op != OpCreate {
					return nil
				}
				code, _, _ := apiReq(ctx, api, "POST", "/attests/"+e.RecordID+"/prove", `{"note":"wb"}`, "If-Match", `"1"`)
				got <- code
				return nil
			})
			w.setRows(rows)
			id := w.attest(keeper)
			if code := <-got; code != 200 {
				t.Errorf("the write-back's prove: %d, want 200", code)
			}
			if w.stateOf(id) != "proved" {
				t.Errorf("state %q, want proved", w.stateOf(id))
			}
		})
	}
}

// (2, rows_judge_the_rest) The keeper acting for a person is judged by the rows: refused with no row, admitted with one.
func TestAConfirmingWriteForAPersonIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandlerFor(keeper, ann), id, "prove", map[string]any{}); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("prove for ann with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.act(AsHandlerFor(keeper, ann), id, "prove", map[string]any{}); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("prove for ann with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// The visitor behind the handler (AsHandlerFor with the empty Principal) fails closed: the rows judge it.
func TestAConfirmingWriteForTheVisitorIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandlerFor(keeper, Principal{}), id, "prove", map[string]any{}); err == nil || w.stateOf(id) != "new" {
		t.Errorf("prove for the visitor with no row: %v, state %q, want a refusal and new", err, w.stateOf(id))
	}
}

// (3) An Only action that is not in Confirms is judged by the rows, though its handler owns it: Only alone admits nothing.
func TestAnOnlyActionThatIsNoFactIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's lock with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); err != nil || w.stateOf(id) != "locked" {
		t.Errorf("the keeper's lock with a row: %v, state %q, want nil and locked", err, w.stateOf(id))
	}
}

// (4, 5) No mark, or another handler's mark, is refused by the Only key check, whatever the rows say: the stage stands after it.
func TestAConfirmingActionIsStillTheOwnersAlone(t *testing.T) {
	t.Parallel()
	w, keeper, rival := attestWorld(t, nil)
	id := w.attest(keeper)
	for _, rows := range []string{createOnlyRows, allowAllRows} {
		w.setRows(rows)
		if code, _, b := hdo(t, "POST", w.base+"/attests/"+id+"/prove", `{}`, "If-Match", `"1"`); code != 403 {
			t.Errorf("ann's route to prove (%s): %d %s, want 403", rows, code, b)
		}
		if err := w.act(As(ann), id, "prove", nil); !errors.Is(err, ErrForbidden) {
			t.Errorf("ann's Do of prove (%s): %v, want ErrForbidden", rows, err)
		}
		if err := w.act(AsHandler(rival), id, "prove", nil); !errors.Is(err, ErrForbidden) {
			t.Errorf("the rival's prove (%s): %v, want ErrForbidden", rows, err)
		}
	}
	if w.stateOf(id) != "new" {
		t.Errorf("state %q, want new", w.stateOf(id))
	}
}

// (6) A Hook's inner write that derives prove, inside the keeper's own Do, has a parent: the rows judge it.
func TestAHooksInnerWriteThatDerivesAConfirmingActionIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	note := create("attest_note", map[string]any{"target": id})
	if err := w.do(AsHandler(keeper), note); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the note whose Hook proves, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), note); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the note whose Hook proves, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (7) A missing record is not found, whatever the rows say: the stage runs after the read of the record.
func TestAConfirmingWriteOfAMissingRecordIsNotFound(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	w.setRows(denyActionRows)
	if err := w.act(AsHandler(keeper), "00000000-0000-4000-8000-000000000000", "prove", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("the keeper's prove of a missing attest: %v, want ErrNotFound", err)
	}
}

// A PUT that makes the edge of prove is judged by the rows: only the PATCH of the action is a fact.
func TestAPutThatDerivesAConfirmingActionIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	put := func(tx Tx) error {
		_, err := tx.Update("attest", id, map[string]any{"note": "", "ref": "", "state": "proved"})
		return err
	}
	if err := w.do(AsHandler(keeper), put); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's PUT that proves, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), put); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the keeper's PUT that proves, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// A confirming write that also holds another owned action's Input is judged by the rows (the effect check of the stage).
func TestAConfirmingWriteThatHoldsAnotherActionsInputIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	both := func(tx Tx) error {
		_, err := tx.Patch("attest", id, map[string]any{"state": "proved", "ref": "y"})
		return err
	}
	if err := w.do(AsHandler(keeper), both); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's prove that also sets ref, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), both); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the keeper's prove that also sets ref, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (fact_skips_no_guard, Derive) The stage asks the action the request names, which the state decides: prove of a record that is locked is no
// edge of prove (From new), so the rows judge it and, under deny-all, refuse it.
func TestAConfirmingActionFromAStateOutsideItsFromIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(allowAllRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); err != nil {
		t.Fatalf("the keeper's lock: %v", err)
	}
	w.setRows(denyActionRows)
	if err := w.act(AsHandler(keeper), id, "prove", nil); err == nil || w.stateOf(id) != "locked" {
		t.Errorf("the keeper's prove of a locked attest under deny-all: %v, state %q, want a refusal and locked", err, w.stateOf(id))
	}
}

// (fact_skips_no_guard, the version) The stage keeps the If-Match check: a write-back of prove with a stale version is 412 under deny-all.
func TestAConfirmingWriteBackWithAStaleVersionIsRefused(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	got := make(chan int, 4)
	w, keeper, _ := attestWorld(t, func(ctx context.Context, api http.Handler, e Event) error {
		if e.Op != OpCreate {
			return nil
		}
		code, _, _ := apiReq(ctx, api, "POST", "/attests/"+e.RecordID+"/prove", `{"note":"wb"}`, "If-Match", `"7"`)
		got <- code
		return nil
	})
	w.setRows(denyActionRows)
	id := w.attest(keeper)
	if code := <-got; code != 412 {
		t.Errorf("the write-back's prove with a stale version: %d, want 412", code)
	}
	if w.stateOf(id) != "new" {
		t.Errorf("state %q, want new", w.stateOf(id))
	}
}

// (8) New refuses a Confirms entry that is not an Only action of its own handler, and a write operation.
func TestWithHandlerRefusesABadConfirms(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		a, b []Need // Only and Confirms of handler one; Only of handler two
		two  []Need
		want string
	}{
		"not in Only":         {[]Need{{"attest", "lock"}}, []Need{{"attest", "prove"}}, nil, "is not in its Only"},
		"another's Only":      {nil, []Need{{"attest", "prove"}}, []Need{{"attest", "prove"}}, "is not in its Only"},
		"under the patch":     {[]Need{{"attest", OpPatch}, {"attest", OpCreate}}, []Need{{"attest", "prove"}}, nil, "is not in its Only"},
		"a write operation":   {[]Need{{"attest", OpCreate}}, []Need{{"attest", OpCreate}}, nil, "names the write operation"},
		"a patch":             {[]Need{{"attest", OpPatch}, {"attest", OpCreate}}, []Need{{"attest", OpPatch}}, nil, "names the write operation"},
		"no resource":         {[]Need{{"nope", "prove"}}, []Need{{"nope", "prove"}}, nil, "no resource of the app"},
		"no action":           {[]Need{{"attest", "nope"}}, []Need{{"attest", "nope"}}, nil, "neither a write operation nor an action"},
		"good":                {attestOnly, []Need{{"attest", "prove"}}, nil, ""},
		"good, every action":  {attestOnly, attestOnly, nil, ""},
		"good, no Only claim": {nil, nil, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, a := plugHandler(Handler{Name: "one", Only: c.a, Confirms: c.b})
			_, b := plugHandler(Handler{Name: "two", Only: c.two})
			_, err := pgNew(t, []Interface{Attest{}}, a, b)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("New: %v, want %q", err, c.want)
			}
		})
	}
}

// coreWithRows makes a whole test table from the inputs and rows added in the example.
func coreWithRows(t *testing.T, part string) string {
	t.Helper()
	raw, err := os.ReadFile("internal/decision/seeds/decisions.json")
	var tables []map[string]any
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &tables); err != nil {
		t.Fatal(err)
	}
	extra := defOfJSON(t, part)
	for _, e := range tables {
		if e["resource"] != extra["resource"] {
			continue
		}
		table := e["table"].(map[string]any)
		for k, v := range extra["table"].(map[string]any) {
			rows, _ := table[k].([]any)
			table[k] = append(rows, v.([]any)...)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Fatal("no such table", extra["resource"])
	return ""
}
