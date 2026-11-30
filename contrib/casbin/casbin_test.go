// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0casbin_test

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	z0casbin "github.com/agentum-cloud/z0/contrib/casbin"
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
)

const modelText = `
[request_definition]
r = sub, obj, act
[policy_definition]
p = sub, obj, act
[policy_effect]
e = some(where (p.eft == allow))
[matchers]
m = r.sub == p.sub && r.obj == p.obj && r.act == p.act
`

var enforcer casbin.IEnforcer

type Doc struct{ z0.Schema }

func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(100)} }
func (Doc) Policy() z0.Rule    { return z0casbin.Rule(enforcer) }

func newEnforcer(t *testing.T) *casbin.Enforcer {
	t.Helper()
	m, err := model.NewModelFromString(modelText)
	if err != nil {
		t.Fatal(err)
	}
	e, err := casbin.NewEnforcer(m)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func do(app *z0.App, actor, method, path, body, etag string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
	return w
}

// alice may read and create docs, bob may only read them, carol is not in the policy.
func TestRule(t *testing.T) {
	e := newEnforcer(t)
	for _, p := range [][]string{{"alice", "doc", "get"}, {"alice", "doc", "list"}, {"alice", "doc", "create"}, {"bob", "doc", "list"}} {
		if _, err := e.AddPolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	enforcer = e
	app, err := z0.New([]z0.Interface{Doc{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, c := range []struct {
		actor, method, path, body string
		want                      int
	}{
		{"alice", "POST", "/docs", `{"title":"a"}`, 201},
		{"bob", "POST", "/docs", `{"title":"b"}`, 403},
		{"alice", "GET", "/docs", "", 200},
		{"bob", "GET", "/docs", "", 200},
		{"carol", "GET", "/docs", "", 403},
		{"", "GET", "/docs", "", 403},
	} {
		if got := do(app, c.actor, c.method, c.path, c.body, "").Code; got != c.want {
			t.Errorf("%s %s %s: %d, want %d", c.actor, c.method, c.path, got, c.want)
		}
	}
	// delete is not granted to alice, whatever she created
	created := do(app, "alice", "POST", "/docs", `{"title":"c"}`, "")
	var rec struct{ ID string }
	if err := json.Unmarshal(created.Body.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if got := do(app, "alice", "DELETE", "/docs/"+rec.ID, "", created.Header().Get("ETag")).Code; got != 403 {
		t.Errorf("alice DELETE: %d, want 403", got)
	}
}

type broken struct{ casbin.IEnforcer }

func (broken) Enforce(...any) (bool, error) { return true, errors.New("boom") }

// An error of the enforcer refuses, even when it also says yes.
func TestEnforcerErrorRefuses(t *testing.T) {
	enforcer = broken{}
	app, err := z0.New([]z0.Interface{Doc{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if got := do(app, "alice", "GET", "/docs", "", "").Code; got != 403 {
		t.Errorf("got %d, want 403", got)
	}
}

// TestTheActionsAreTheActsOfAPolicyFile: the act of a Casbin line is the action string of the operation, spelled as
// docs/stability.md promises: with one act granted and no other, the operation of that act is allowed, so a change of the
// spelling of any of the seven Actions fails here. root may do every operation (it prepares the record).
func TestTheActionsAreTheActsOfAPolicyFile(t *testing.T) {
	for _, c := range []struct{ act, method, path, body string }{
		{"get", "GET", "/docs/{id}", ""},
		{"list", "GET", "/docs", ""},
		{"create", "POST", "/docs", `{"title":"n"}`},
		{"update", "PUT", "/docs/{id}", `{"title":"u"}`},
		{"patch", "PATCH", "/docs/{id}", `{"title":"p"}`},
		{"delete", "DELETE", "/docs/{id}", ""},
		{"restore", "POST", "/docs/{id}/restore", ""},
	} {
		e := newEnforcer(t)
		for _, act := range []string{"get", "list", "create", "update", "patch", "delete", "restore"} {
			if _, err := e.AddPolicy("root", "doc", act); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.AddPolicy("alice", "doc", c.act); err != nil {
			t.Fatal(err)
		}
		enforcer = e
		app, err := z0.New([]z0.Interface{Doc{}}, z0.InMemory())
		if err != nil {
			t.Fatal(err)
		}
		made := do(app, "root", "POST", "/docs", `{"title":"x"}`, "")
		var rec struct{ ID string }
		if err := json.Unmarshal(made.Body.Bytes(), &rec); err != nil || made.Code != 201 {
			t.Fatalf("root creates: %d %s", made.Code, made.Body)
		}
		etag := made.Header().Get("ETag")
		if c.act == "restore" {
			do(app, "root", "DELETE", "/docs/"+rec.ID, "", etag)
			etag = `"2"` // the version a delete leaves
		}
		path := strings.ReplaceAll(c.path, "{id}", rec.ID)
		if got := do(app, "alice", c.method, path, c.body, etag).Code; got/100 != 2 {
			t.Errorf("alice with only %q: %s %s answers %d, want 2xx", c.act, c.method, path, got)
		}
		app.Close()
	}
}

type Memo struct{ z0.Schema }

func (Memo) Fields() []z0.Field {
	return []z0.Field{z0.Enum("state").Values("new", "approved").Default("new"), z0.String("title").MaxLen(100).Default("t")}
}
func (Memo) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("approve", "state", "approved").From("new")}
}
func (Memo) Policy() z0.Rule { return z0casbin.Rule(enforcer) }

// TestAMoveIsItsOwnActInThePolicyFile: a grant of approve is not a grant of patch, a PATCH that makes the edge is the act approve,
// and a PATCH that also edits another field needs both grants.
func TestAMoveIsItsOwnActInThePolicyFile(t *testing.T) {
	e := newEnforcer(t)
	for _, p := range [][]string{
		{"clerk", "memo", "create"}, {"clerk", "memo", "get"},
		{"boss", "memo", "get"}, {"boss", "memo", "approve"},
		{"chief", "memo", "get"}, {"chief", "memo", "approve"}, {"chief", "memo", "patch"},
	} {
		if _, err := e.AddPolicy(p[0], p[1], p[2]); err != nil {
			t.Fatal(err)
		}
	}
	enforcer = e
	app, err := z0.New([]z0.Interface{Memo{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	make1 := func() string {
		var m struct{ ID string }
		_ = json.Unmarshal(do(app, "clerk", "POST", "/memos", `{}`, "").Body.Bytes(), &m)
		return "/memos/" + m.ID
	}
	merge := func(actor, path, body string) int {
		req := httptest.NewRequest("PATCH", path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/merge-patch+json")
		req.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
		return w.Code
	}
	if c := do(app, "boss", "POST", make1()+"/approve", "", `"1"`).Code; c != 200 {
		t.Errorf("approve with the grant of approve: %d", c)
	}
	one := make1()
	if c := merge("boss", one, `{"title":"x"}`); c != 403 {
		t.Errorf("a plain patch with only the grant of approve: %d", c)
	}
	if c := merge("boss", one, `{"state":"approved","title":"x"}`); c != 403 {
		t.Errorf("the move and an edit with only the grant of approve: %d", c)
	}
	if c := merge("boss", one, `{"state":"approved"}`); c != 200 {
		t.Errorf("a raw patch that is the move, with the grant of approve: %d", c)
	}
	two := make1()
	if c := merge("chief", two, `{"state":"approved","title":"x"}`); c != 200 {
		t.Errorf("the move and an edit with both grants: %d", c)
	}
}
