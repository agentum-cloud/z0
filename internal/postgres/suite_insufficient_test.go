// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

const scopeMeta = "https://api.example.com/.well-known/oauth-protected-resource"

// runInsufficientScopeAPI: a rule that returns the typed refusal of z0.InsufficientScope. It refuses like a denial everywhere; only a
// refusal of a record the actor can get (and a create, a get, a list) answers 403 insufficient_scope with the scope member and,
// where the request carries the metadata address (WithAuth), the WWW-Authenticate challenge. A record the actor cannot get answers
// the 404 of an absent id, byte for byte.
func runInsufficientScopeAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var replayGetScope atomic.Bool // ivy's get asks for a scope
	asks := func(s ...string) (model.Decision, error) { return model.Decision{}, &model.ScopeError{Scopes: s} }
	badScopes := map[string][]string{"none": nil, "space": {"a b"}, "quote": {`a"b`}, "slash": {`a\b`}, "ctl": {"a\nb"}, "empty": {""}, "utf8": {"é"}, "many": nil}
	for i := range model.MaxScopes + 1 {
		badScopes["many"] = append(badScopes["many"], fmt.Sprintf("s%d", i)) // one over the cap
	}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "kind", Type: model.String, MaxLength: 20, Filter: true, Optional: true},
		{Name: "cust_id", Type: model.Ref, Target: "cust", Optional: true},
	}, Hook: func(_ context.Context, _ model.Request, rec map[string]any) error {
		if rec["title"] == "refuse" {
			return errors.New("the hook refuses")
		}
		return nil
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		write := req.Op != model.OpGet && req.Op != model.OpList
		if scopes, bad := badScopes[req.Actor]; bad {
			if write {
				return asks(scopes...)
			}
			return model.Allow(), nil
		}
		switch req.Actor {
		case "ann": // sees open records, asks for scopes on every write
			if write {
				return asks("doc:write", "doc:admin")
			}
			return model.Allow(model.CondEq("kind", "open")), nil
		case "ann2": // asks for a scope only on a write to a closed record, which it cannot get
			if write && req.Old != nil && req.Old["kind"] == "closed" {
				return asks("doc:write")
			}
			if write {
				return model.Allow(), nil
			}
			return model.Allow(model.CondEq("kind", "open")), nil
		case "dup": // a scope named twice counts once, in the author's order
			if write {
				return asks("x", "y", "x")
			}
		case "bob": // lacks the read scope too
			if write {
				return asks("doc:write")
			}
			return asks("doc:read")
		case "cat": // a wrapped typed error
			if write {
				return model.Decision{}, fmt.Errorf("the rule: %w", &model.ScopeError{Scopes: []string{"doc:write"}})
			}
		case "fay": // an error that is not typed
			if write {
				return model.Decision{}, errors.New("secret cause")
			}
		case "hal": // asks for scopes on one title; the hook comes first
			if write && req.New["title"] == "needs-scope" {
				return asks("s1", "s2")
			}
		case "ivy":
			if req.Op == model.OpGet && replayGetScope.Load() {
				return asks("doc:read")
			}
		case "stepup", "admin":
		default:
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}}
	cust := model.Resource{Name: "cust", Plural: "custs", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 50, Optional: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Actor == "stepup" && req.Op == model.OpGet {
				return asks("cust:read")
			}
			return model.Allow(), nil
		}}
	plain := model.Resource{Name: "plain", Plural: "plains", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}}, Policy: model.Closed}
	rs := model.Link([]model.Resource{doc, cust, plain})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	authed := func(actor string) http.Handler { // the request of a service with WithAuth: the metadata address is in its context
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(rest.WithMetadata(model.WithActor(r.Context(), model.Actor{ID: actor}), scopeMeta)))
		})
	}
	admin := authed("admin")
	open := mustCreate(t, admin, "docs", `{"title":"o","kind":"open"}`).rec["id"].(string)
	closed := mustCreate(t, admin, "docs", `{"title":"c","kind":"closed"}`).rec["id"].(string)
	const absentID = "0b7b2c3a-0000-4000-8000-000000000001"

	// challenge says r is the 403 of a rule that asked for scope: the code, the member, the header, the no-store.
	challenge := func(t *testing.T, what string, r reply, scope string) {
		t.Helper()
		want := `Bearer error="insufficient_scope", scope="` + scope + `", resource_metadata="` + scopeMeta + `"`
		if r.code != 403 || r.rec["code"] != "insufficient_scope" || r.rec["scope"] != scope || r.hdr.Get("WWW-Authenticate") != want || r.hdr.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d code=%v scope=%v header=%q cache=%q: want 403 insufficient_scope %q\n%s", what, r.code, r.rec["code"], r.rec["scope"], r.hdr.Get("WWW-Authenticate"), r.hdr.Get("Cache-Control"), scope, r.body)
		}
	}
	// plainForbidden says r is a 403 forbidden of no reason: no scope member, no header.
	plainForbidden := func(t *testing.T, what string, r reply) {
		t.Helper()
		if r.code != 403 || r.rec["code"] != "forbidden" || r.rec["scope"] != nil || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("%s: %d %s header=%q: want a plain 403 forbidden", what, r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
	}

	t.Run("VisibleRefusal", func(t *testing.T) {
		ann := authed("ann")
		challenge(t, "create", call(ann, "POST", "/docs", `{"title":"n","kind":"open"}`), "doc:write doc:admin")
		challenge(t, "update", call(ann, "PUT", "/docs/"+open, `{"title":"u","kind":"open"}`, "If-Match", `"1"`), "doc:write doc:admin")
		challenge(t, "patch", call(ann, "PATCH", "/docs/"+open, `{"title":"p"}`, "If-Match", `"1"`), "doc:write doc:admin")
		challenge(t, "delete", call(ann, "DELETE", "/docs/"+open, "", "If-Match", `"1"`), "doc:write doc:admin")
		gone := mustCreate(t, admin, "docs", `{"title":"g","kind":"open"}`).rec["id"].(string)
		if r := call(admin, "DELETE", "/docs/"+gone, "", "If-Match", `"1"`); r.code != 204 {
			t.Fatalf("delete: %d %s", r.code, r.body)
		}
		challenge(t, "restore", call(ann, "POST", "/docs/"+gone+"/restore", "", "If-Match", `"2"`), "doc:write doc:admin")
		if r := call(admin, "GET", "/docs/"+open, ""); r.code != 200 || r.rec["title"] != "o" { // nothing was written
			t.Errorf("after the refusals: %d %s", r.code, r.body)
		}
		// without WithAuth there is no token to step up: the body only, no header
		bare := call(as(h, "ann"), "PATCH", "/docs/"+open, `{"title":"p"}`, "If-Match", `"1"`)
		if bare.code != 403 || bare.rec["code"] != "insufficient_scope" || bare.rec["scope"] != "doc:write doc:admin" || bare.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("without WithAuth: %d %s header=%q", bare.code, bare.body, bare.hdr.Get("WWW-Authenticate"))
		}
	})

	t.Run("HiddenIsAbsent", func(t *testing.T) {
		var logs bytes.Buffer // the log of a hidden refusal holds no scope: a rule may build it from the record
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer func() {
			slog.SetDefault(prev)
			if !strings.Contains(logs.String(), "asked for scopes for a record the actor cannot get") || strings.Contains(logs.String(), "doc:write") {
				t.Errorf("the log of a hidden refusal:\n%s", logs.String())
			}
		}()
		for _, actor := range []string{"ann", "ann2"} { // the rule asks for scopes on every write, or on the hidden record only
			a := authed(actor)
			for _, c := range []struct{ name, method, path, body string }{
				{"update", "PUT", "/docs/%s", `{"title":"u","kind":"closed"}`}, {"patch", "PATCH", "/docs/%s", `{"title":"p"}`},
				{"delete", "DELETE", "/docs/%s", ""}, {"restore", "POST", "/docs/%s/restore", ""},
			} {
				hidden := call(a, c.method, fmt.Sprintf(c.path, closed), c.body, "If-Match", `"1"`)
				absent := call(a, c.method, fmt.Sprintf(c.path, absentID), c.body, "If-Match", `"1"`)
				if hidden.code != 404 || hidden.body != absent.body || hidden.hdr.Get("WWW-Authenticate") != "" || hidden.rec["scope"] != nil {
					t.Errorf("%s %s: a hidden record answers %d %s (header %q), an absent id %d %s", actor, c.name, hidden.code, hidden.body, hidden.hdr.Get("WWW-Authenticate"), absent.code, absent.body)
				}
			}
			if r := call(a, "GET", "/docs/"+closed, ""); r.code != 404 {
				t.Errorf("%s: a GET of the hidden record: %d", actor, r.code)
			}
		}
		// ann2 asks for no scope on an open record: the write goes through
		if r := call(authed("ann2"), "PATCH", "/docs/"+open, `{"title":"o"}`, "If-Match", `"1"`); r.code != 200 {
			t.Errorf("ann2 patch of an open record: %d %s", r.code, r.body)
		}
	})

	t.Run("GetAndListAskFirst", func(t *testing.T) { // a token that lacks the read scope: the same 403 for every id, never a 404
		bob := authed("bob")
		for name, id := range map[string]string{"present": open, "hidden": closed, "absent": absentID} {
			challenge(t, "get "+name, call(bob, "GET", "/docs/"+id, ""), "doc:read")
		}
		challenge(t, "list", call(bob, "GET", "/docs", ""), "doc:read")
		// a write to an existing record: the read scope hides it, so 404 without a reason; only a create shows the challenge
		absent := call(bob, "PATCH", "/docs/"+absentID, `{"title":"p"}`, "If-Match", `"1"`)
		if r := call(bob, "PATCH", "/docs/"+open, `{"title":"p"}`, "If-Match", `"1"`); r.code != 404 || r.body != absent.body || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("patch with no read scope: %d %s header=%q", r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
		if r := call(bob, "DELETE", "/docs/"+open, "", "If-Match", `"1"`); r.code != 404 || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("delete with no read scope: %d %s", r.code, r.body)
		}
		challenge(t, "create", call(bob, "POST", "/docs", `{"title":"n"}`), "doc:write")
	})

	t.Run("NotAScopeRefusal", func(t *testing.T) {
		for actor := range badScopes {
			plainForbidden(t, actor+" create", call(authed(actor), "POST", "/docs", `{"title":"n"}`))
			plainForbidden(t, actor+" patch", call(authed(actor), "PATCH", "/docs/"+open, `{"title":"p"}`, "If-Match", `"1"`))
		}
		plainForbidden(t, "an untyped error", call(authed("fay"), "POST", "/docs", `{"title":"n"}`))
		plainForbidden(t, "a closed resource", call(admin, "POST", "/plains", `{"title":"n"}`))
		plainForbidden(t, "an actor the rule denies", call(authed("zed"), "POST", "/docs", `{"title":"n"}`))
		challenge(t, "a repeated scope", call(authed("dup"), "POST", "/docs", `{"title":"n"}`), "x y")
		challenge(t, "a wrapped typed error", call(authed("cat"), "POST", "/docs", `{"title":"n"}`), "doc:write")
	})

	t.Run("NoHeaderOnOtherAnswers", func(t *testing.T) {
		hal := authed("hal")
		if r := call(hal, "POST", "/docs", `{"title":"refuse"}`); r.code != 422 || r.rec["code"] != "hook_refused" || r.hdr.Get("WWW-Authenticate") != "" || r.rec["scope"] != nil {
			t.Errorf("a hook refusal: %d %s header=%q", r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
		if r := call(hal, "POST", "/docs", `{"title":"x","cust_id":"`+absentID+`"}`); r.code != 400 || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("an unknown reference: %d %s", r.code, r.body)
		}
		if r := call(hal, "POST", "/docs", `{"title":5}`); r.code != 400 || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("an invalid record: %d %s", r.code, r.body)
		}
		challenge(t, "the title that asks", call(hal, "POST", "/docs", `{"title":"needs-scope"}`), "s1 s2")
	})

	t.Run("Batch", func(t *testing.T) {
		hal := authed("hal")
		before := call(admin, "GET", "/docs?limit=200", "").body
		r := call(hal, "POST", "/batch", `{"operations":[{"resource":"docs","op":"create","body":{"title":"fine"}},{"resource":"docs","op":"create","body":{"title":"needs-scope"}}]}`)
		challenge(t, "a batch", r, "s1 s2")
		items, _ := r.rec["errors"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["code"] != "insufficient_scope" || items[0].(map[string]any)["index"] != float64(1) {
			t.Errorf("the item of the batch: %v", r.rec["errors"])
		}
		if after := call(admin, "GET", "/docs?limit=200", "").body; after != before {
			t.Errorf("the batch changed the records:\n%s\n%s", before, after)
		}
	})

	t.Run("Replay", func(t *testing.T) {
		ivy := authed("ivy")
		first := call(ivy, "POST", "/docs", `{"title":"r"}`, "Idempotency-Key", "scope-k1")
		if first.code != 201 {
			t.Fatalf("create: %d %s", first.code, first.body)
		}
		replayGetScope.Store(true)
		defer replayGetScope.Store(false)
		// a get rule that asks a scope is a record the token may not read: the kept status, an empty body, no challenge (Calvin, 2026-12-09)
		if r := call(ivy, "POST", "/docs", `{"title":"r"}`, "Idempotency-Key", "scope-k1"); r.code != 201 || r.body != "" || r.hdr.Get("Idempotent-Replayed") != "true" || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("a replay: %d %q header=%q, want 201 replayed with an empty body and no challenge", r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
		replayGetScope.Store(false)
		if r := call(ivy, "POST", "/docs", `{"title":"r"}`, "Idempotency-Key", "scope-k1"); r.code != 201 || r.body != first.body {
			t.Errorf("the key stays: %d %s", r.code, r.body)
		}
	})

	t.Run("Expand", func(t *testing.T) { // a target whose rule asks for scopes is left out; the parent answers as ever
		c := mustCreate(t, admin, "custs", `{"name":"c"}`).rec["id"].(string)
		d := mustCreate(t, admin, "docs", `{"title":"e","cust_id":"`+c+`"}`).rec["id"].(string)
		su := authed("stepup")
		r := call(su, "GET", "/docs/"+d+"?expand=cust", "", "Accept", hyperType)
		if emb, _ := r.rec["_embedded"].(map[string]any); r.code != 200 || emb["cust"] != nil || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("expand: %d %s header=%q", r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
		if r := call(admin, "GET", "/docs/"+d+"?expand=cust", "", "Accept", hyperType); r.rec["_embedded"] == nil {
			t.Errorf("the control: admin gets the target embedded: %s", r.body)
		}
		// check A: a reference to a record the actor cannot get is the 400 of an absent one, with no challenge
		if r := call(su, "POST", "/docs", `{"title":"x","cust_id":"`+c+`"}`); r.code != 400 || r.rec["code"] != "unknown_reference" || r.hdr.Get("WWW-Authenticate") != "" {
			t.Errorf("a reference refused for scopes: %d %s header=%q", r.code, r.body, r.hdr.Get("WWW-Authenticate"))
		}
	})
}
