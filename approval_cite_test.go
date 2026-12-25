// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"
)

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
