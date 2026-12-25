// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// RT98: a version of a decision or a flow is immutable; the parent names the version in force by an Immutable edge that only its activate action
// writes, with If-Match, judged by the parent's table in force.

// verKind is one of the two users of the version frame.
type verKind struct {
	name, parent, version, resource, key, content string // paths, the resource of a version, the field naming the parent, the content field
	a, b                                          string // two contents that differ
}

var verKinds = []verKind{
	{"decision", "/decisions", "/decision_versions", "decision_version", "decision_id", "table",
		`{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`, `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":8},"rows":[]}`},
	{"flow", "/flows", "/flow_versions", "flow_version", "flow_id", "definition",
		`{"steps":[{"stepId":"d","delay":"1h"}]}`, `{"steps":[{"stepId":"b","delay":"2h"}]}`},
}

// VerPoke is a resource whose create Hook writes a version through its Writer, as a Hook of an app could.
type VerPoke struct{ Schema }

func (VerPoke) Fields() []Field {
	return []Field{String("resource").MaxLen(40), String("target").MaxLen(36), JSON("patch")}
}

func (VerPoke) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		patch, _ := rec["patch"].(map[string]any)
		return WriterFrom(ctx).Patch(rec["resource"].(string), rec["target"].(string), patch)
	}
}

// withOpenVerPoke opens ver_poke to every request.
func withOpenVerPoke() Option {
	b, _ := json.Marshal([]map[string]any{{"name": "allow-ver_poke", "resource": "ver_poke", "table": tableOf("[" + allowRow + "]")}})
	return WithSeed(b)
}

// verEnv is one app of a test, served for one kind, with the person ann.
type verEnv struct {
	t   *testing.T
	app *App
	url string
	k   verKind
	seq int
}

// newVerEnv is an app with the rules given, or with every rule open.
func newVerEnv(t *testing.T, mk appMaker, k verKind, rules ...Option) *verEnv {
	t.Helper()
	if rules == nil {
		rules = []Option{withOpenRules(), withOpenFlowRules()}
	}
	app, ts := mk(t, []Interface{VerPoke{}}, append(rules, withOpenVerPoke(), asAnn)...)
	return &verEnv{t: t, app: app, url: ts.URL, k: k}
}

// noActivate is the rules of an app that lets every request of ann through but the activate of a decision and of a flow.
func noActivate() []Option {
	deny := `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
	var ts []map[string]any
	for _, r := range append([]string{"decision", "decision_version"}, flowResources...) {
		rows := "[" + allowRow + "]"
		if r == "decision" || r == "flow" {
			rows = deny
		}
		ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf(rows)})
	}
	b, _ := json.Marshal(ts)
	return []Option{WithSeed(b)}
}

func (e *verEnv) do(method, path, body string, h ...string) (int, string) {
	e.t.Helper()
	code, _, b := hdo(e.t, method, e.url+path, body, h...)
	return code, b
}

// match is the If-Match header of the record at path as it is now.
func (e *verEnv) match(path string) []string {
	e.t.Helper()
	_, h, _ := hdo(e.t, "GET", e.url+path, "")
	return []string{"If-Match", h.Get("ETag")}
}

func (e *verEnv) raw(path string) string {
	e.t.Helper()
	code, b := e.do("GET", path, "")
	if code != 200 {
		e.t.Fatalf("GET %s: %d %s", path, code, b)
	}
	return b
}

func (e *verEnv) get(path string) map[string]any {
	e.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(e.raw(path)), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *verEnv) post(path, body string) string {
	e.t.Helper()
	code, b := e.do("POST", path, body)
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
		e.t.Fatalf("POST %s %s: %d %s", path, body, code, b)
	}
	return r.ID
}

// parent makes a parent with a name of its own.
func (e *verEnv) parent() string {
	e.seq++
	return e.post(e.k.parent, `{"name":"p`+strconv.Itoa(e.seq)+`"}`)
}

func (e *verEnv) version(p, content string) string {
	return e.post(e.k.version, `{"`+e.k.key+`":"`+p+`","`+e.k.content+`":`+content+`}`)
}

func (e *verEnv) pointer(p string) any { return e.get(e.k.parent + "/" + p)["active_version_id"] }

// activate posts the activate action of p with the body and the ETag p has now.
func (e *verEnv) activate(p, body string) (int, string) {
	e.t.Helper()
	return e.do("POST", e.k.parent+"/"+p+"/activate", body, e.match(e.k.parent+"/"+p)...)
}

func (e *verEnv) activateOK(p, v string) {
	e.t.Helper()
	if code, b := e.activate(p, `{"active_version_id":"`+v+`"}`); code != 200 {
		e.t.Fatalf("activate %s: %d %s", v, code, b)
	}
}

func eachKind(t *testing.T, test func(*testing.T, *verEnv)) { eachKindWith(t, nil, test) }

// eachKindWith is eachKind on an app with the rules given.
func eachKindWith(t *testing.T, rules []Option, test func(*testing.T, *verEnv)) {
	for _, k := range verKinds {
		t.Run(k.name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) { test(t, newVerEnv(t, mk, k, rules...)) })
		})
	}
}

func obj(s string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

// TestAVersionIsNeverWritten: a version, in force or not, refuses every write but create and delete, by every road; its row is unchanged.
func TestAVersionIsNeverWritten(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v, w := e.version(p, k.a), e.version(p, k.b)
		e.activateOK(p, v)
		for _, id := range []string{v, w} { // the version in force, and one that is not
			path := k.version + "/" + id
			before := e.raw(path)
			refused := func(road string, code int, body string) {
				t.Helper()
				if code < 400 || code >= 500 && !strings.Contains(road, "mcp") || strings.Contains(body, `"status":200`) {
					t.Errorf("%s of %s: %d %.200s, want a refusal", road, id, code, body)
				}
			}
			c, b := e.do("PATCH", path, `{"`+k.content+`":`+k.b+`}`, append(e.match(path), "Content-Type", "application/merge-patch+json")...)
			refused("PATCH", c, b)
			c, b = e.do("PUT", path, `{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}`, e.match(path)...)
			refused("PUT", c, b)
			c, b = e.do("POST", path+"/restore", "", e.match(path)...)
			refused("restore", c, b)
			for _, op := range []string{"patch", "update"} {
				c, b = e.do("POST", "/batch", `{"operations":[{"resource":"`+k.version[1:]+`","op":"`+op+`","id":"`+id+`","if_match":1,"body":{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}}]}`)
				refused("batch "+op, c, b)
			}
			// MCP: the control is not offered, or refused
			cs := mcpSession(t, e.url+"/mcp")
			for _, control := range []string{"update", "patch"} {
				text, isErr := tool(t, cs, "run", map[string]any{"href": path, "control": control, "input": obj(`{"` + k.content + `":` + k.b + `}`)})
				if !isErr && strings.Contains(text, `"status":200`) {
					t.Errorf("MCP %s of %s: %.200s", control, id, text)
				}
			}
			// a Do: Tx.Patch, Tx.Update, Tx.Restore
			ctx := e.app.Context(t.Context())
			for name, f := range map[string]func(Tx) error{
				"Tx.Patch": func(tx Tx) error { _, err := tx.Patch(k.resource, id, obj(`{"`+k.content+`":`+k.b+`}`)); return err },
				"Tx.Update": func(tx Tx) error {
					_, err := tx.Update(k.resource, id, obj(`{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}`))
					return err
				},
				"Tx.Restore": func(tx Tx) error { _, err := tx.Restore(k.resource, id); return err },
			} {
				if err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), f); err == nil {
					t.Errorf("%s of %s: no error", name, id)
				}
			}
			// a Hook's Writer
			c, b = e.do("POST", "/ver_pokes", `{"resource":"`+k.resource+`","target":"`+id+`","patch":{"`+k.content+`":`+k.b+`}}`)
			refused("Writer", c, b)
			if after := e.raw(path); after != before {
				t.Errorf("the version %s changed:\n%s\n%s", id, before, after)
			}
		}
	})
}

// TestThePointerMovesByActivateAlone: the pointer is written by the action of the parent: no PATCH, PUT or create names it; the action
// refuses null, the version in force, another parent's version and a version that is not there.
func TestThePointerMovesByActivateAlone(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p, q := e.parent(), e.parent()
		v, w, other := e.version(p, k.a), e.version(p, k.b), e.version(q, k.a)
		e.activateOK(p, v)
		path := k.parent + "/" + p
		name, _ := e.get(path)["name"].(string)
		if c, b := e.do("PATCH", path, `{"active_version_id":"`+w+`"}`, append(e.match(path), "Content-Type", "application/merge-patch+json")...); c != 400 || !strings.Contains(b, "immutable") {
			t.Errorf("PATCH of the pointer: %d %.200s, want 400 immutable", c, b)
		}
		if c, b := e.do("PUT", path, `{"name":"`+name+`","active_version_id":"`+w+`"}`, e.match(path)...); c != 400 || !strings.Contains(b, "immutable") {
			t.Errorf("PUT of the pointer: %d %.200s, want 400 immutable", c, b)
		}
		if c, b := e.do("PUT", path, `{"name":"`+name+`"}`, e.match(path)...); c != 400 || !strings.Contains(b, "immutable") { // omitting it is changing it
			t.Errorf("PUT that omits the pointer: %d %.200s, want 400 immutable", c, b)
		}
		for i, id := range []string{v, w, other} { // a create naming any version: of this parent or another's
			if c, b := e.do("POST", k.parent, `{"name":"c`+strconv.Itoa(i)+`","active_version_id":"`+id+`"}`); c < 400 || c >= 500 {
				t.Errorf("create naming %s: %d %.200s, want a 4xx", id, c, b)
			}
		}
		for what, body := range map[string]string{
			"another parent's version": `{"active_version_id":"` + other + `"}`,
			"null":                     `{"active_version_id":null}`,
			"the version in force":     `{"active_version_id":"` + v + `"}`,
			"no version":               `{}`,
			"a version not there":      `{"active_version_id":"5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"}`,
		} {
			if c, b := e.activate(p, body); c < 400 || c >= 500 {
				t.Errorf("activate with %s: %d %.200s, want a 4xx", what, c, b)
			}
		}
		if got := e.pointer(p); got != v {
			t.Errorf("the pointer is %v, want %s: nothing above moved it", got, v)
		}
		e.activateOK(p, w)
		if got := e.pointer(p); got != w {
			t.Errorf("the pointer is %v after the activate of %s", got, w)
		}
	})
}

// TestARefusedActivateLearnsNothingOfTheVersion: a caller who may get the parent but whose table refuses activate is answered 403 whatever
// version it names: one of this parent, another parent's, one that is not there (no 422 that tells them apart).
func TestARefusedActivateLearnsNothingOfTheVersion(t *testing.T) {
	t.Parallel()
	eachKindWith(t, noActivate(), func(t *testing.T, e *verEnv) {
		k := e.k
		p, q := e.parent(), e.parent()
		v, other := e.version(p, k.a), e.version(q, k.a)
		for what, id := range map[string]string{"its own version": v, "another parent's": other, "none there": "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11", "null": ""} {
			body := `{"active_version_id":"` + id + `"}`
			if id == "" {
				body = `{"active_version_id":null}`
			}
			if c, b := e.activate(p, body); c != 403 {
				t.Errorf("activate naming %s: %d %.200s, want 403", what, c, b)
			}
		}
		if got := e.pointer(p); got != nil {
			t.Errorf("the pointer is %v after refused activates", got)
		}
	})
}

// TestTwoActivatesOneRevision: two activates with one If-Match end with one 200 and one 412; without If-Match the answer is 428.
func TestTwoActivatesOneRevision(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		for range 6 {
			p := e.parent()
			a, b := e.version(p, k.a), e.version(p, k.b)
			path := k.parent + "/" + p
			tag := e.match(path)
			codes := make([]int, 2)
			var wg sync.WaitGroup
			for i, v := range []string{a, b} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					codes[i], _ = e.do("POST", path+"/activate", `{"active_version_id":"`+v+`"}`, tag...)
				}()
			}
			wg.Wait()
			slices.Sort(codes)
			if codes[0] != 200 || codes[1] != http.StatusPreconditionFailed {
				t.Fatalf("two activates of one revision answered %v, want [200 412]", codes)
			}
			if got := e.pointer(p); got != a && got != b {
				t.Errorf("the pointer is %v", got)
			}
		}
		p := e.parent()
		v := e.version(p, k.a)
		if c, b := e.do("POST", k.parent+"/"+p+"/activate", `{"active_version_id":"`+v+`"}`); c != http.StatusPreconditionRequired {
			t.Errorf("activate without If-Match: %d %.200s, want 428", c, b)
		}
	})
}

// TestActivateCrossingDeleteOfV: an activate of V and a delete of V that cross never leave a pointer to a deleted V.
func TestActivateCrossingDeleteOfV(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		for range 12 {
			p := e.parent()
			v1, v2 := e.version(p, k.a), e.version(p, k.b)
			e.activateOK(p, v1)
			path, vpath := k.parent+"/"+p, k.version+"/"+v2
			ptag, vtag := e.match(path), e.match(vpath)
			var act, del int
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				act, _ = e.do("POST", path+"/activate", `{"active_version_id":"`+v2+`"}`, ptag...)
			}()
			go func() { defer wg.Done(); del, _ = e.do("DELETE", vpath, "", vtag...) }()
			wg.Wait()
			if act == 200 && del < 300 {
				t.Errorf("the activate (%d) and the delete (%d) of %s both went through", act, del, v2)
			}
			if code, _ := e.do("GET", vpath, ""); e.pointer(p) == v2 && code != 200 {
				t.Fatalf("the pointer names %s, which answers %d: a pointer to a deleted version", v2, code)
			}
		}
	})
}

// TestDeleteOfTheVersionInForce: the version in force is 409 referenced; any other is deleted.
func TestDeleteOfTheVersionInForce(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v, w := e.version(p, k.a), e.version(p, k.b)
		e.activateOK(p, v)
		if c, b := e.do("DELETE", k.version+"/"+v, "", e.match(k.version+"/"+v)...); c != 409 || !strings.Contains(b, "referenced") {
			t.Errorf("delete of the version in force: %d %.200s, want 409 referenced", c, b)
		}
		if c, b := e.do("DELETE", k.version+"/"+w, "", e.match(k.version+"/"+w)...); c != 204 {
			t.Errorf("delete of another version: %d %.200s, want 204", c, b)
		}
	})
}

// TestRollbackIsActivateOfAnOldVersion: an old version is put in force again by the same action, then the version after it is not in force.
func TestRollbackIsActivateOfAnOldVersion(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v1, v2 := e.version(p, k.a), e.version(p, k.b)
		for _, v := range []string{v1, v2, v1} {
			e.activateOK(p, v)
			if got := e.pointer(p); got != v {
				t.Fatalf("the pointer is %v, want %s", got, v)
			}
		}
		if c, _ := e.do("DELETE", k.version+"/"+v2, "", e.match(k.version+"/"+v2)...); c != 204 {
			t.Errorf("the version rolled back from is not in force: delete answered %d, want 204", c)
		}
	})
}

// TestActivateIsJudgedByTheParentsTable: the table in force of decision judges the activate (a person it does not allow is refused), and the
// Needs of a handler are asked of the table the activation would put in force.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestActivateIsJudgedByTheParentsTable(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_rowed", OpCreate}}})
	a, _ := modApp(t, owned, opt)
	ctx := a.Context(t.Context())
	owner, bob := Principal{Actor: tableOwner, Kind: KindPerson}, Principal{Actor: "bob", Kind: KindPerson}
	table := map[string]any{"hit": "FIRST", "outputs": []any{map[string]any{"name": "n", "type": "int"}}, "default": map[string]any{"n": 7}, "rows": []any{}}
	var d, v, nd, nv string
	if err := Do(ctx, As(owner), func(tx Tx) error {
		rec, err := tx.Create("decision", map[string]any{"name": "judged"})
		if err != nil {
			return err
		}
		d, _ = rec["id"].(string)
		ds, err := tx.List("decision", 1, Eq("resource", "mod_rowed"))
		if err != nil || len(ds) != 1 {
			return errors.Join(err, errors.New("no decision of mod_rowed"))
		}
		nd = ds[0]["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(ctx, As(owner), func(tx Tx) error { // a record is written once in a Do: the versions are made in another
		rec, err := tx.Create("decision_version", map[string]any{"decision_id": d, "table": table})
		if err != nil {
			return err
		}
		v, _ = rec["id"].(string)
		bad, err := tx.Create("decision_version", map[string]any{"decision_id": nd, "table": tableOf("[]")}) // no row: the handler's Need is unmet
		nv, _ = bad["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	activate := func(who Principal, parent, version string) error {
		return Do(ctx, As(who), func(tx Tx) error {
			_, err := tx.Action("decision", parent, "activate", map[string]any{"active_version_id": version})
			return err
		})
	}
	if err := activate(bob, d, v); !errors.Is(err, ErrForbidden) && !errors.Is(err, ErrNotFound) { // bob may not even get the decision
		t.Errorf("a person the table of decision does not allow activated: %v, want ErrForbidden or ErrNotFound", err)
	}
	if err := activate(owner, nd, nv); err == nil {
		t.Errorf("a table that leaves a Need of a handler unmet was activated")
	}
	if err := activate(owner, d, v); err != nil {
		t.Errorf("the owner's activate: %v", err)
	}
}
