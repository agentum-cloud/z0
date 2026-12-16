// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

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

// Go-must 11 and D3 of the review: the secrets of a request are sealed at rest, as every Secret is: the column holds neither the digest
// nor JSON, and opens with the key at the request's own address to the digests. D2: a request that hides a member but holds no secrets entry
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
