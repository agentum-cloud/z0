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
