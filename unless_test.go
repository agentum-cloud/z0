// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A Slipnote is read by anyone but its creator, and, while it has an approver, only when the approver is not the reader.
type Slipnote struct{ Schema }

func (Slipnote) Fields() []Field {
	return []Field{String("title").MaxLen(30), String("approver").MaxLen(20).Optional().Filter()}
}

// slipnoteRows: a reader is denied the record they created or approve (an OR of two atoms, NULL where the approver is empty), a signed-in
// actor does the rest.
const slipnoteRows = `[{"key":"not-mine","when":{"all":[{"field":"$request.action","in":["get","list"]},` +
	`{"any":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"approver","eq":{"ref":"$actor.id"}}]}]},"then":{"effect":"deny"}},` +
	`{"key":"signed-in","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}}]`

// A get and a list give the same answer for every record: a deny that is an OR of two atoms keeps what is definitely not denied, and a
// record whose deny field is empty is denied.
func TestUnlessGetAndListAgreeOnEveryRecord(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Slipnote{}}, append(allowAllSeed([]Interface{Slipnote{}}), InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	make1 := func(user, body string) string {
		c, b := do(user, "POST", "/slipnotes", body)
		if c != 201 {
			t.Fatalf("create %s: %d %s", body, c, b)
		}
		return idOf(t, b)
	}
	// by whom, with which approver: the deny of alice is created_by = alice OR approver = alice
	mine := make1("alice", `{"title":"mine","approver":"bob"}`)         // creator is alice: true OR false, denied
	approved := make1("bob", `{"title":"approved","approver":"alice"}`) // false OR true, denied
	open := make1("bob", `{"title":"open"}`)                            // false OR NULL, unknown, denied
	cleared := make1("bob", `{"title":"cleared","approver":"carol"}`)   // false OR false, kept
	got, list := do("alice", "GET", "/slipnotes", "")
	if got != 200 {
		t.Fatalf("list: %d %s", got, list)
	}
	for id, want := range map[string]bool{mine: false, approved: false, open: false, cleared: true} {
		code, _ := do("alice", "GET", "/slipnotes/"+id, "")
		if inList := strings.Contains(list, id); inList != want || (code == 200) != want {
			t.Errorf("record %s: listed %v, got %d, want kept %v", id, inList, code, want)
		}
	}
}
