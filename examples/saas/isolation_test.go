// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, phase 3: the isolation matrix (docs/trial-flow/saas-orgs-plan.md section 7), over HTTP. Two orgs, A and B, each with an admin, a head,
// a member and a pending invite; a person P active in both; an agent key of a B member. Every row is a pair of assertions: the control (B sees its own,
// so the row is no vacuous denial) and the isolation (B cannot tell A's record from a ghost id, and B's view does not move when A churns).
// TestEveryIsolationRowMatters removes, widens or adds one group of seed rows at a time and wants the rows that rest on it to fail.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

type res struct {
	code int
	body string
}

const ghost = "9d1a5b2e-3c4f-4a6b-8c7d-0e1f2a3b4c5d"

var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func (w *world) req(who, method, path, body string) res {
	c, b := w.do(who, method, path, body)
	return res{c, b}
}

// hm reads the hypermedia document of a path.
func (w *world) hm(who, path string) res {
	w.hdr = map[string]string{"Accept": "application/vnd.z0+json"}
	defer func() { w.hdr = nil }()
	return w.req(who, "GET", path, "")
}

func norm(s string) string { return uuidRe.ReplaceAllString(s, "<id>") }

// same wants one answer: status, code and body equal once the ids are normalised.
func (w *world) same(row, what string, a, b res) {
	w.ok(row, a.code == b.code && norm(a.body) == norm(b.body), "%s: %d %.150s | %d %.150s", what, a.code, a.body, b.code, b.body)
}

// is wants a status.
func (w *world) is(row, what string, r res, code int) {
	w.ok(row, r.code == code, "%s: %d %.150s, want %d", what, r.code, r.body, code)
}

func firstDiff(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return fmt.Sprintf("at %d: %q | %q", i, a[max(i-80, 0):min(i+120, len(a))], b[max(i-80, 0):min(i+120, len(b))])
}

// fx is the fixture: the world, the ids of both orgs and the churn of A.
type fx struct {
	*world
	id          map[string]string // "A.org", "B.child", "A.mseat" ...
	n           int               // churns so far
	churnFailed []string
}

var kinds = []struct{ path, key, patch string }{
	{"orgs", "org", `{"name":"renamed"}`},
	{"members", "mseat", `{"leads":false}`},
	{"departments", "child", `{"name":"renamed"}`},
	{"positions", "pos", `{"title":"renamed"}`},
	{"docs", "doc", `{"title":"bx-renamed"}`},
	{"users", "user", `{"name":"x"}`},
}

func newFx(t *testing.T, seed []byte, variants ...func(*world) z0.Option) *fx {
	t.Helper()
	w := newWorld(t, seed, variants...)
	f := &fx{world: w, id: map[string]string{}}
	for _, p := range []string{"aA", "aB", "hA", "hB", "mA", "mB", "p"} {
		w.signup(p)
	}
	for _, o := range []string{"A", "B"} {
		ad, low := "a"+o, strings.ToLower(o)
		org := w.create("setup", ad, "/orgs", fmt.Sprintf(`{"name":"Org %s"}`, o))
		root := w.create("setup", ad, "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Root %s"}`, org, o))
		child := w.create("setup", ad, "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Child %s","parent_id":%q}`, org, o, root))
		f.id[o+".org"], f.id[o+".root"], f.id[o+".child"] = org, root, child
		f.id[o+".pos"] = w.create("setup", ad, "/positions", fmt.Sprintf(`{"org_id":%q,"title":"Dev","department_id":%q}`, org, child))
		hs := w.join("setup", "", ad, "h"+o, org, "member")
		ms := w.join("setup", "", ad, "m"+o, org, "member")
		ps := w.join("setup", "", ad, "p", org, "member")
		f.id[o+".hseat"], f.id[o+".mseat"], f.id[o+".pseat"] = hs, ms, ps
		w.patch("setup", ad, "/members/"+hs, fmt.Sprintf(`{"department_id":%q,"leads":true}`, root))
		w.patch("setup", ad, "/members/"+ms, fmt.Sprintf(`{"department_id":%q,"manager_id":%q}`, child, hs))
		w.patch("setup", ad, "/members/"+ps, fmt.Sprintf(`{"department_id":%q}`, child))
		for i, d := range []string{root, child, child} {
			id := w.create("setup", ad, "/docs", fmt.Sprintf(`{"org_id":%q,"title":"%sx-plan-%d","department_id":%q}`, org, low, i+1, d))
			if i == 1 {
				f.id[o+".doc"] = id
			}
		}
		w.create("setup", "m"+o, "/docs", fmt.Sprintf(`{"org_id":%q,"title":"%sx-mine","department_id":%q}`, org, low, child))
		f.id[o+".inv"] = w.create("setup", ad, "/members", fmt.Sprintf(`{"org_id":%q,"email":"inv%s@example.com"}`, org, o))
		_, out := w.do(ad, "GET", "/members?org_id="+org, "")
		for _, m := range items(out) {
			if m["user_id"] == w.uid[ad] {
				f.id[o+".aseat"], _ = m["id"].(string)
			}
		}
	}
	f.id["A.user"], f.id["B.user"] = w.uid["aA"], w.uid["p"]
	for _, k := range []string{"org", "root", "child", "pos", "mseat", "doc", "user"} {
		f.id["G."+k] = ghost
	}
	_, out := w.do("mB", "POST", "/api_keys", fmt.Sprintf(`{"name":"agent","kind":"agent","scopes":"docs:read docs:list","audience":%q}`, resource))
	w.tok["keyB"] = field(out, "digest") // core answers the key once, in the member digest
	return f
}

// churn is what org A does, as its admin: creates, patches, deletes and restores each resource, a doc with B's title, a department with B's name,
// members with B's addresses, an admin more and one less, a salary. Nothing of it may show in a view of B.
func (f *fx) churn() {
	f.n++
	do := func(m, p, b string) string {
		c, o := f.do("aA", m, p, b)
		if c >= 300 {
			f.churnFailed = append(f.churnFailed, fmt.Sprintf("%s %s: %d %.100s", m, p, c, o))
		}
		return o
	}
	A := f.id["A.org"]
	d := field(do("POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-plan-1","department_id":%q}`, A, f.id["A.child"])), "id")
	do("PATCH", "/docs/"+d, `{"title":"bx-plan-2"}`)
	do("DELETE", "/docs/"+d, "")
	do("POST", "/docs/"+d+"/restore", "")
	do("POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"late%d@example.com"}`, A, f.n)) // an invite for the handler of row 16 to mail
	dn := fmt.Sprintf("Churn %d", f.n)
	if f.n == 1 {
		dn = "Root B"
		do("POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"mB@example.com"}`, A)) // B's addresses
		do("POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"invB@example.com"}`, A))
	}
	x := field(do("POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":%q,"parent_id":%q}`, A, dn, f.id["A.root"])), "id")
	do("PATCH", "/departments/"+x, `{"name":"Churned `+dn+`"}`)
	do("DELETE", "/departments/"+x, "")
	do("POST", "/departments/"+x+"/restore", "")
	q := field(do("POST", "/positions", fmt.Sprintf(`{"org_id":%q,"title":"Dev","department_id":%q}`, A, f.id["A.child"])), "id")
	do("DELETE", "/positions/"+q, "")
	do("POST", "/positions/"+q+"/restore", "")
	if f.n%2 == 1 { // a second admin, then back to one
		do("PATCH", "/members/"+f.id["A.mseat"], `{"seat":"admin","salary":"7777.77"}`)
	} else {
		do("PATCH", "/members/"+f.id["A.mseat"], `{"seat":"member"}`)
	}
	do("PATCH", "/members/"+f.id["A.hseat"], fmt.Sprintf(`{"leads":%t}`, f.n%2 == 0))
	do("PATCH", "/orgs/"+A, fmt.Sprintf(`{"name":"Org B %d"}`, f.n))
}

// blind takes B's view, churns A, takes the view again and wants the same bytes.
func (f *fx) blind(row string, view func() string) {
	before := view()
	f.churn()
	after := view()
	f.ok(row, before == after, "B's view moved when A churned %s", firstDiff(before, after))
	f.ok(row, len(before) > 200, "the view of B is empty: %.100s", before)
}

// vw is the view of a person: the answers of the paths, in order.
func (f *fx) vw(who string, paths ...string) string {
	var sb strings.Builder
	for _, p := range paths {
		r := f.req(who, "GET", p, "")
		fmt.Fprintf(&sb, "%s: %d %s\n", p, r.code, r.body)
	}
	return sb.String()
}

func (f *fx) vh(who string, paths ...string) string {
	var sb strings.Builder
	for _, p := range paths {
		r := f.hm(who, p)
		fmt.Fprintf(&sb, "%s: %d %s\n", p, r.code, r.body)
	}
	return sb.String()
}

// who writes for the control of a kind: the admin of B, and the person herself for a user.
func ctl(k string) string {
	if k == "users" {
		return "p"
	}
	return "aB"
}

// r1: a GET of an id of A answers as a ghost id.
func (f *fx) r1() {
	for _, who := range []string{"mB", "aB"} {
		for _, k := range kinds {
			f.is("r1", k.path+" own as "+who, f.req(who, "GET", "/"+k.path+"/"+f.id["B."+k.key], ""), 200)
			a := f.req(who, "GET", "/"+k.path+"/"+f.id["A."+k.key], "")
			f.same("r1", k.path+" as "+who, a, f.req(who, "GET", "/"+k.path+"/"+ghost, ""))
			f.is("r1", k.path+" of A as "+who, a, 404)
		}
	}
}

// r2: a write of an id of A answers as a ghost id.
func (f *fx) r2() {
	for _, k := range kinds {
		f.is("r2", k.path+" control", f.req(ctl(k.path), "PATCH", "/"+k.path+"/"+f.id["B."+k.key], k.patch), 200)
		calls := [][3]string{{"PUT", "", k.patch}, {"PATCH", "", k.patch}, {"DELETE", "", ""}, {"POST", "/restore", ""}}
		if k.path == "members" {
			calls = append(calls, [3]string{"POST", "/accept", "{}"}, [3]string{"POST", "/remove", "{}"})
		}
		for _, who := range []string{"aB", "mB"} {
			for _, c := range calls {
				a := f.req(who, c[0], "/"+k.path+"/"+f.id["A."+k.key]+c[1], c[2])
				f.same("r2", c[0]+c[1]+" "+k.path+" as "+who, a, f.req(who, c[0], "/"+k.path+"/"+ghost+c[1], c[2]))
				if c[0] != "PUT" { // a PUT with a partial body is 400 before any lookup, for A's id and a ghost alike
					f.is("r2", c[0]+c[1]+" "+k.path+" of A as "+who, a, 404)
				}
			}
		}
	}
}

// r3: a create that names a record of A answers as one that names a ghost.
func (f *fx) r3() {
	B := f.id["B.org"]
	dep := f.id["B.child"]
	for i, c := range []struct {
		key  string
		path string
		mk   func(id string) string
	}{
		{"org", "/members", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"email":"c0@example.com"}`, id) }},
		{"child", "/members", func(id string) string {
			return fmt.Sprintf(`{"org_id":%q,"email":"c1@example.com","department_id":%q}`, B, id)
		}},
		{"mseat", "/members", func(id string) string {
			return fmt.Sprintf(`{"org_id":%q,"email":"c2@example.com","manager_id":%q}`, B, id)
		}},
		{"pos", "/members", func(id string) string {
			return fmt.Sprintf(`{"org_id":%q,"email":"c3@example.com","position_id":%q}`, B, id)
		}},
		{"org", "/departments", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"name":"c4"}`, id) }},
		{"root", "/departments", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"name":"c5","parent_id":%q}`, B, id) }},
		{"org", "/positions", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"title":"c6","department_id":%q}`, id, dep) }},
		{"child", "/positions", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"title":"c7","department_id":%q}`, B, id) }},
		{"org", "/docs", func(id string) string {
			return fmt.Sprintf(`{"org_id":%q,"title":"bx-c8","department_id":%q}`, id, dep)
		}},
		{"child", "/docs", func(id string) string { return fmt.Sprintf(`{"org_id":%q,"title":"bx-c9","department_id":%q}`, B, id) }},
	} {
		a := f.req("aB", "POST", c.path, c.mk(f.id["A."+c.key]))
		f.same("r3", fmt.Sprintf("case %d %s", i, c.path), a, f.req("aB", "POST", c.path, c.mk(ghost)))
		f.ok("r3", a.code >= 400, "case %d created: %d %.100s", i, a.code, a.body)
	}
	f.is("r3", "control member", f.req("aB", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"ok@example.com","seat":"member"}`, B)), 201)
	f.is("r3", "control department", f.req("aB", "POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"ctl","parent_id":%q}`, B, f.id["B.root"])), 201)
	f.is("r3", "control position", f.req("aB", "POST", "/positions", fmt.Sprintf(`{"org_id":%q,"title":"ctl","department_id":%q}`, B, f.id["B.child"])), 201)
	f.is("r3", "control doc", f.req("aB", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-ctl","department_id":%q}`, B, f.id["B.child"])), 201)
}

// r4: a list filtered by a value of A answers as one filtered by a ghost; B's lists do not move when A churns.
func (f *fx) r4() {
	filters := func(o string) []string {
		return []string{"/members?org_id=" + f.id[o+".org"], "/departments?org_id=" + f.id[o+".org"], "/positions?org_id=" + f.id[o+".org"], "/docs?org_id=" + f.id[o+".org"],
			"/members?department_id=" + f.id[o+".child"], "/positions?department_id=" + f.id[o+".child"], "/docs?department_id=" + f.id[o+".child"],
			"/departments?parent_id=" + f.id[o+".root"], "/members?id_in=" + f.id[o+".mseat"], "/docs?id_in=" + f.id[o+".doc"], "/orgs?id_in=" + f.id[o+".org"],
			"/departments?id_in=" + f.id[o+".child"], "/positions?id_in=" + f.id[o+".pos"], "/users?id_in=" + f.id[o+".user"]}
	}
	a := filters("A")
	g := filters("G")
	for i := range a {
		f.same("r4", a[i], f.req("aB", "GET", a[i], ""), f.req("aB", "GET", g[i], ""))
	}
	f.ok("r4", strings.Contains(f.req("aB", "GET", "/docs?org_id="+f.id["B.org"], "").body, f.id["B.doc"]), "B lists its own docs by org_id")
	f.blind("r4", func() string {
		return f.vw("aB", slices.Concat(a, filters("B"), []string{"/docs", "/members", "/departments", "/positions", "/orgs", "/users"})...)
	})
}

// r5: a search by the first letters of a title.
func (f *fx) r5() {
	titles := func(who, q string) []string { return f.titles(who, "/docs?title_prefix="+q) }
	f.ok("r5", len(titles("mB", "bx")) >= 2 && len(titles("aB", "bx")) >= 4, "B searches its own: %v %v", titles("mB", "bx"), titles("aB", "bx"))
	f.ok("r5", len(titles("aB", "ax")) == 0 && len(titles("mB", "ax")) == 0, "B searches A's titles: %v", titles("aB", "ax"))
	f.blind("r5", func() string {
		return f.vw("aB", "/docs?title_prefix=ax", "/docs?title_prefix=bx", "/docs?title_prefix=bx-plan") + f.vw("mB", "/docs?title_prefix=ax", "/docs?title_prefix=bx")
	})
}

// r6: the aggregates and paths the rows read, first-seat, keep-one-admin, and the 403 body.
func (f *fx) r6() {
	B := f.id["B.org"]
	f.is("r6", "first-seat: a person makes an org", f.req("aB", "POST", "/orgs", `{"name":"Org B2"}`), 201)
	f.ok("r6", len(f.titles("hB", "/docs")) >= 4 && slices.Contains(f.titles("hB", "/docs"), "bx-plan-3"), "the head sees below: %v", f.titles("hB", "/docs"))
	seat := fmt.Sprintf(`{"org_id":%q,"user_id":%q,"seat":"admin","status":"active"}`, B, f.uid["aB"])
	r := f.req("aB", "POST", "/members/"+f.id["B.aseat"]+"/remove", "{}")
	f.ok("r6", r.code == 403 && strings.Contains(r.body, "keep-one-admin"), "the only admin leaves: %d %.150s", r.code, r.body)
	f.blind("r6", func() string {
		return f.vw("hB", "/docs", "/members", "/orgs") + f.vw("mB", "/docs", "/orgs") + f.vw("aB", "/orgs", "/members", "/docs", "/users") +
			fmt.Sprint(f.req("aB", "POST", "/members", seat)) + fmt.Sprint(f.req("aB", "POST", "/members/"+f.id["B.aseat"]+"/remove", "{}")) +
			fmt.Sprint(f.req("aB", "PATCH", "/members/"+f.id["B.aseat"], `{"seat":"member"}`))
	})
}

// r7: ?expand= of each edge and the back links.
func (f *fx) r7() {
	exp := map[string]string{"docs": "org,department", "members": "org,user,department,position", "departments": "org,parent", "positions": "org,department"}
	for _, k := range kinds {
		e, ok := exp[k.path]
		if !ok {
			continue
		}
		own := f.hm("mB", "/"+k.path+"/"+f.id["B."+k.key]+"?expand="+e)
		f.ok("r7", own.code == 200 && (k.path != "docs" || strings.Contains(own.body, `"name":"renamed"`)), "expand of B's %s: %d %.200s", k.path, own.code, own.body)
		f.same("r7", k.path, f.hm("mB", "/"+k.path+"/"+f.id["A."+k.key]+"?expand="+e), f.hm("mB", "/"+k.path+"/"+ghost+"?expand="+e))
	}
	f.blind("r7", func() string {
		return f.vh("aB", "/docs/"+f.id["B.doc"]+"?expand=org,department", "/members?expand=org,user,department,position", "/departments?expand=org,parent", "/positions?expand=org,department", "/docs?expand=department",
			"/departments", "/departments/"+f.id["B.root"], "/members/"+f.id["B.hseat"])
	})
}

// r8: a 403 only on B's own records, and 404 on A's.
func (f *fx) r8() {
	for _, c := range []struct{ path, key, method, body string }{
		{"orgs", "org", "PATCH", `{"name":"x"}`}, {"departments", "child", "DELETE", ""}, {"positions", "pos", "DELETE", ""},
		{"members", "mseat", "PATCH", `{"leads":true}`}, {"docs", "doc", "DELETE", ""},
	} {
		own, theirs := f.id["B."+c.key], f.id["A."+c.key]
		f.is("r8", c.path+" own", f.req("mB", c.method, "/"+c.path+"/"+own, c.body), 403)
		a := f.req("mB", c.method, "/"+c.path+"/"+theirs, c.body)
		f.same("r8", c.path, a, f.req("mB", c.method, "/"+c.path+"/"+ghost, c.body))
		f.is("r8", c.path+" of A", a, 404)
	}
}

// r9: the field mask salary.
func (f *fx) r9() {
	f.is("r9", "B sets a salary", f.req("aB", "PATCH", "/members/"+f.id["B.mseat"], `{"salary":"1234.50"}`), 200)
	bSeesA := func() string {
		return f.req("aB", "GET", "/members", "").body + f.req("aB", "GET", "/members/"+f.id["A.mseat"], "").body
	}
	// each value is checked while it is the live one: 7777.77 is what churn sets, and it is overwritten by 8888.88 below
	f.is("r9", "A sets a salary", f.req("aA", "PATCH", "/members/"+f.id["A.mseat"], `{"salary":"7777.77"}`), 200)
	f.ok("r9", !strings.Contains(bSeesA(), "7777.77"), "B's admin sees A's salary 7777.77")
	f.is("r9", "A sets another salary", f.req("aA", "PATCH", "/members/"+f.id["A.mseat"], `{"salary":"8888.88"}`), 200)
	f.ok("r9", !strings.Contains(bSeesA(), "8888.88"), "B's admin sees A's salary 8888.88")
	adm := f.req("aB", "GET", "/members/"+f.id["B.mseat"], "")
	f.ok("r9", strings.Contains(adm.body, "1234.5"), "B's admin sees B's salary: %.150s", adm.body)
	for _, who := range []string{"mB", "hB"} {
		f.ok("r9", f.req(who, "GET", "/members/"+f.id["B.mseat"], "").code == 200 && !strings.Contains(f.req(who, "GET", "/members/"+f.id["B.mseat"], "").body, "salary"), "a member of B sees a salary")
		// the whole decimal, never "1234" or "8888": the ids of the list are random hex, and four digits of it are a salary once in 50 runs
		list := f.req(who, "GET", "/members", "").body
		f.ok("r9", !strings.Contains(list, "salary") && !strings.Contains(list, "1234.5") && !strings.Contains(list, "8888.88"), "a list of B shows a salary")
	}
}

// r10: the unique key of an address is per org.
func (f *fx) r10() {
	B := f.id["B.org"]
	f.is("r10", "B invites the address of A's member", f.req("aB", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"mA@example.com"}`, B)), 201)
	f.is("r10", "B invites the address of A's pending invite", f.req("aB", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"invA@example.com"}`, B)), 201)
	f.is("r10", "the same address in B again", f.req("aB", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"mA@example.com"}`, B)), 409)
}

// r11: nothing links the orgs, so no 409 referenced counts across them.
func (f *fx) r11() {
	f.blind("r11", func() string {
		return fmt.Sprint(f.req("aB", "DELETE", "/departments/"+f.id["B.child"], "")) + f.vw("aB", "/departments", "/members")
	})
	r := f.req("aB", "DELETE", "/departments/"+f.id["B.child"], "")
	f.ok("r11", r.code == 409 && strings.Contains(r.body, "referenced"), "B deletes a department of its own in use: %d %.150s", r.code, r.body)
	var n int
	err := f.pool.QueryRow(context.Background(), `SELECT
	  (SELECT count(*) FROM docs d JOIN departments x ON x.id = d.department_id WHERE d.org_id <> x.org_id)
	+ (SELECT count(*) FROM members m JOIN departments x ON x.id = m.department_id WHERE m.org_id <> x.org_id)
	+ (SELECT count(*) FROM positions q JOIN departments x ON x.id = q.department_id WHERE q.org_id <> x.org_id)
	+ (SELECT count(*) FROM members m JOIN members b ON b.id = m.manager_id WHERE m.org_id <> b.org_id)
	+ (SELECT count(*) FROM departments c JOIN departments x ON x.id = c.parent_id WHERE c.org_id <> x.org_id)`).Scan(&n)
	f.ok("r11", err == nil && n == 0, "edges that cross orgs: %d %v", n, err)
}

// r12: the controls and writable fields of the hypermedia documents.
func (f *fx) r12() {
	v := func() string {
		return f.vh("mB", "/docs", "/docs/"+f.id["B.doc"], "/members", "/departments", "/orgs") + f.vh("aB", "/docs", "/members", "/departments", "/positions", "/orgs/"+f.id["B.org"])
	}
	f.ok("r12", strings.Contains(v(), f.id["B.doc"]) && strings.Contains(v(), "_controls"), "the document of B has no doc or no controls")
	f.is("r12", "a member reads the document of a doc", f.hm("mB", "/docs/"+f.id["B.doc"]), 200)
	f.blind("r12", v)
}

// r13: /batch and dry_run.
func (f *fx) r13() {
	B := f.id["B.org"]
	good := fmt.Sprintf(`{"resource":"docs","op":"create","body":{"org_id":%q,"title":"bx-batch","department_id":%q}}`, B, f.id["B.child"])
	ops := map[string]func(id string) string{
		"patch": func(id string) string {
			return fmt.Sprintf(`{"resource":"docs","op":"patch","id":%q,"if_match":"1","body":{"title":"bx-b2"}}`, id)
		},
		"delete": func(id string) string {
			return fmt.Sprintf(`{"resource":"docs","op":"delete","id":%q,"if_match":"1"}`, id)
		},
		"restore": func(id string) string {
			return fmt.Sprintf(`{"resource":"docs","op":"restore","id":%q,"if_match":"1"}`, id)
		},
		"createin": func(id string) string {
			return fmt.Sprintf(`{"resource":"docs","op":"create","body":{"org_id":%q,"title":"bx-b3","department_id":%q}}`, B, id)
		},
	}
	for name, op := range ops {
		for _, dry := range []string{"false", "true"} {
			mk := func(id string) string { return fmt.Sprintf(`{"dry_run":%s,"operations":[%s,%s]}`, dry, good, op(id)) }
			a := f.req("aB", "POST", "/batch", mk(f.id["A.doc"]))
			if name == "createin" {
				a = f.req("aB", "POST", "/batch", mk(f.id["A.child"]))
			}
			f.same("r13", name+" dry_run="+dry, a, f.req("aB", "POST", "/batch", mk(ghost)))
			f.ok("r13", a.code >= 400, "batch %s dry_run=%s answered %d %.150s", name, dry, a.code, a.body)
		}
	}
	f.ok("r13", len(f.titles("aB", "/docs?title_prefix=bx-b")) == 0, "a batch with an item refused left %v", f.titles("aB", "/docs?title_prefix=bx-b"))
	f.is("r13", "control: a batch of B's own", f.req("aB", "POST", "/batch", fmt.Sprintf(`{"operations":[%s]}`, good)), 200)
	f.ok("r13", len(f.titles("aB", "/docs?title_prefix=bx-batch")) == 1, "the control batch made %v", f.titles("aB", "/docs?title_prefix=bx-batch"))
}

// r15: B sends the Idempotency-Key of A.
func (f *fx) r15() {
	f.hdr = map[string]string{"Idempotency-Key": "k-shared-0001"}
	defer func() { f.hdr = nil }()
	a := f.req("aA", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"ax-keyed","department_id":%q}`, f.id["A.org"], f.id["A.child"]))
	b := f.req("aB", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-keyed","department_id":%q}`, f.id["B.org"], f.id["B.child"]))
	f.ok("r15", a.code == 201 && b.code == 201 && field(b.body, "title") == "bx-keyed" && field(a.body, "id") != field(b.body, "id"), "A %d %.100s; B %d %.100s", a.code, a.body, b.code, b.body)
}

// r18: the actions of user, by B's admin.
func (f *fx) r18() {
	for _, act := range []string{"disable", "enable", "reset_factors", "end_sessions"} {
		a := f.req("aB", "POST", "/users/"+f.uid["aA"]+"/"+act, "{}")
		f.same("r18", act+" of a user of A", a, f.req("aB", "POST", "/users/"+ghost+"/"+act, "{}"))
		for name, id := range map[string]string{"A": f.uid["aA"], "co-member": f.uid["p"], "self": f.uid["aB"], "ghost": ghost} {
			r := f.req("aB", "POST", "/users/"+id+"/"+act, "{}")
			f.ok("r18", r.code >= 400 && r.code != 500, "%s of %s answered %d %.100s", act, name, r.code, r.body)
		}
	}
	f.is("r18", "p still signed in", f.req("p", "GET", "/orgs", ""), 200)
}

// r19: evaluate, decisions, flow_runs, audits.
func (f *fx) r19() {
	for _, c := range []struct{ method, path string }{{"GET", "/audits?record_id=%s"}, {"GET", "/flow_runs?record_id=%s"}, {"GET", "/flow_runs/%s"}, {"POST", "/decisions/%s/evaluate"}, {"GET", "/decisions/%s"}} {
		a := f.req("aB", c.method, fmt.Sprintf(c.path, f.id["A.org"]), "{}")
		f.same("r19", c.path, a, f.req("aB", c.method, fmt.Sprintf(c.path, ghost), "{}"))
		f.ok("r19", a.code == 403 || (c.method == "POST" && a.code == 404), "%s answered %d %.100s", c.path, a.code, a.body) // evaluate: 404 for an id that is no table
	}
	// a decision that exists: B's evaluate must not tell it from a ghost (the 404 above is for a table that is not there)
	var d string
	if err := f.pool.QueryRow(context.Background(), `SELECT id::text FROM decisions LIMIT 1`).Scan(&d); err != nil {
		f.notes = append(f.notes, "r19: no decision row to try: "+err.Error())
	} else {
		f.same("r19", "evaluate of a table that exists", f.req("aB", "POST", "/decisions/"+d+"/evaluate", "{}"), f.req("aB", "POST", "/decisions/"+ghost+"/evaluate", "{}"))
	}
	for _, p := range []string{"/audits", "/flow_runs", "/decisions"} {
		f.is("r19", p, f.req("aB", "GET", p, ""), 403)
	}
}

// r20: B's agent key.
func (f *fx) r20() {
	f.is("r20", "own doc", f.req("keyB", "GET", "/docs/"+f.id["B.doc"], ""), 200)
	f.ok("r20", len(f.titles("keyB", "/docs")) >= 2, "the key lists %v", f.titles("keyB", "/docs"))
	a := f.req("keyB", "GET", "/docs/"+f.id["A.doc"], "")
	f.same("r20", "doc of A", a, f.req("keyB", "GET", "/docs/"+ghost, ""))
	f.is("r20", "doc of A", a, 404)
	f.same("r20", "list by org of A", f.req("keyB", "GET", "/docs?org_id="+f.id["A.org"], ""), f.req("keyB", "GET", "/docs?org_id="+ghost, ""))
	f.same("r20", "id_in of A", f.req("keyB", "GET", "/docs?id_in="+f.id["A.doc"], ""), f.req("keyB", "GET", "/docs?id_in="+ghost, ""))
}

// r21: P, active in both orgs, links a doc of one to a department of the other.
func (f *fx) r21() {
	ok := fmt.Sprintf(`{"org_id":%q,"title":"bx-p","department_id":%q}`, f.id["B.org"], f.id["B.child"])
	f.is("r21", "control", f.req("p", "POST", "/docs", ok), 201)
	A, B := f.id["A.org"], f.id["B.org"]
	f.patch("r21", "aA", "/members/"+f.id["A.pseat"], `{"seat":"admin"}`)
	f.patch("r21", "aB", "/members/"+f.id["B.pseat"], `{"seat":"admin"}`)
	for name, c := range map[string][3]string{ // P is an admin of both orgs, so only the rows same-org stand between the orgs
		"A doc in a B department":        {"POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"ax-p","department_id":%q}`, A, f.id["B.child"])},
		"B doc in an A department":       {"POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-p2","department_id":%q}`, B, f.id["A.child"])},
		"B department under an A parent": {"POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"p-d","parent_id":%q}`, B, f.id["A.root"])},
		"B position in an A department":  {"POST", "/positions", fmt.Sprintf(`{"org_id":%q,"title":"p-q","department_id":%q}`, B, f.id["A.child"])},
		"B seat in an A department":      {"PATCH", "/members/" + f.id["B.mseat"], fmt.Sprintf(`{"department_id":%q}`, f.id["A.child"])},
		"B seat under an A manager":      {"PATCH", "/members/" + f.id["B.mseat"], fmt.Sprintf(`{"manager_id":%q}`, f.id["A.hseat"])},
	} {
		r := f.req("p", c[0], c[1], c[2])
		f.ok("r21", r.code == 403 && strings.Contains(r.body, "same-org"), "%s: %d %.150s", name, r.code, r.body)
	}
}

// isolation runs the matrix on a fixture. Row 17 (a flow) has a fixture of its own (channels_test.go): it needs an owner and the rows of the flow's account.
func isolation(t *testing.T, seed []byte) *fx { return isolationWaiting(t, seed, 0) }

// isolationWaiting is isolation whose waits for an invite's mail end after wait (0: pgtest.Patience): a mutation that stops the mail
// waits that long for each, and a mail later than it only fails the row the mutation wants to fail.
func isolationWaiting(t *testing.T, seed []byte, wait time.Duration) *fx {
	f := newFx(t, seed)
	f.mail.wait = wait
	for _, r := range []func(){f.r1, f.r2, f.r3, f.r4, f.r5, f.r6, f.r7, f.r8, f.r9, f.r10, f.r12, f.r13, f.r14, f.r15, f.r16, f.r18, f.r19, f.r20, f.r21, f.r11} {
		r()
	}
	f.ok("churn", len(f.churnFailed) == 0, "the churn of A was refused: %v", f.churnFailed)
	return f
}

// edit changes the rows of one table of seed.json.
func edit(t *testing.T, table string, fn func(rows []any) []any) []byte {
	t.Helper()
	var all []map[string]any
	if err := json.Unmarshal(seed, &all); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tb := range all {
		if tb["name"] == table {
			tt := tb["table"].(map[string]any)
			tt["rows"] = fn(tt["rows"].([]any))
			n++
		}
	}
	if n != 1 {
		t.Fatalf("table %s: %d found", table, n)
	}
	b, _ := json.Marshal(all)
	return b
}

func isRow(key string) func(any) bool {
	return func(r any) bool { return r.(map[string]any)["key"] == key }
}

// remove drops the row of a table.
func remove(table, row string) func(*testing.T) []byte {
	return func(t *testing.T) []byte {
		return edit(t, table, func(rows []any) []any {
			if !slices.ContainsFunc(rows, isRow(row)) {
				t.Fatalf("%s/%s: no such row", table, row)
			}
			return slices.DeleteFunc(rows, isRow(row))
		})
	}
}

// widen drops from a row the condition on one field: the row then reaches beyond the org.
func widen(table, row, field string) func(*testing.T) []byte {
	return func(t *testing.T) []byte {
		return edit(t, table, func(rows []any) []any {
			i := slices.IndexFunc(rows, isRow(row))
			if i < 0 {
				t.Fatalf("%s/%s: no such row", table, row)
			}
			when := rows[i].(map[string]any)["when"].(map[string]any)
			all := when["all"].([]any)
			when["all"] = slices.DeleteFunc(slices.Clone(all), func(c any) bool { return c.(map[string]any)["field"] == field })
			if len(when["all"].([]any)) == len(all) {
				t.Fatalf("%s/%s: no condition on %s", table, row, field)
			}
			return rows
		})
	}
}

// open adds a row that lets every signed-in person do the actions of a resource (a table of its own for a resource with none).
func open(table, resource string, actions ...string) func(*testing.T) []byte {
	row := map[string]any{"key": "open", "then": map[string]any{"effect": "allow"}, "when": map[string]any{"all": []any{
		map[string]any{"field": "$actor.present", "eq": true}, map[string]any{"field": "$request.action", "in": actions}}}}
	return func(t *testing.T) []byte {
		var all []map[string]any
		if err := json.Unmarshal(seed, &all); err != nil {
			t.Fatal(err)
		}
		for _, tb := range all {
			if tb["name"] == table { // a resource has one table: the row joins it
				tt := tb["table"].(map[string]any)
				tt["rows"] = append(tt["rows"].([]any), row)
				b, _ := json.Marshal(all)
				return b
			}
		}
		all = append(all, map[string]any{"name": table, "resource": resource, "table": map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []any{"deny", "allow"}}},
			"default": map[string]any{"effect": "deny"}, "inputs": []any{}, "rows": []any{row}}})
		b, _ := json.Marshal(all)
		return b
	}
}

// TestEveryIsolationRowMatters changes the seed one group of rows at a time (a row removed, its org condition dropped, a row added that opens a
// closed resource) and wants the rows of the matrix that rest on it to fail: a row that stays green without its group proves nothing. Rows 14, 16
// and 17 have no test (see the handoff).
func TestEveryIsolationRowMatters(t *testing.T) {
	t.Parallel()
	muts := []struct {
		name string
		seed func(*testing.T) []byte
		rows []string
	}{
		{"remove orgs/members-read", remove("orgs", "members-read"), []string{"r1", "r8"}},
		{"remove orgs/admin-edit", remove("orgs", "admin-edit"), []string{"r2"}},
		{"remove members/org-reads", remove("members", "org-reads"), []string{"r1", "r9"}},
		{"remove members/admin-edits", remove("members", "admin-edits"), []string{"r2", "r9"}},
		{"remove members/admin-invites", remove("members", "admin-invites"), []string{"r3", "r10"}},
		{"remove departments/org-reads", remove("departments", "org-reads"), []string{"r1"}},
		{"remove departments/admin-writes", remove("departments", "admin-writes"), []string{"r2", "r3", "r11"}},
		{"remove positions/org-reads", remove("positions", "org-reads"), []string{"r1"}},
		{"remove positions/admin-writes", remove("positions", "admin-writes"), []string{"r2"}},
		{"remove docs/dept-member", remove("docs", "dept-member"), []string{"r5", "r7", "r12", "r20"}},
		{"remove docs/org-admin", remove("docs", "org-admin"), []string{"r13", "r14", "r15"}}, // the MCP key is B's admin's
		{"remove docs/head-below", remove("docs", "head-below"), []string{"r6"}},
		{"remove members/keep-one-admin", remove("members", "keep-one-admin"), []string{"r6"}},
		{"remove members/first-seat", remove("members", "first-seat"), []string{"r6"}},
		{"remove members/same-org-department", remove("members", "same-org-department"), []string{"r21"}},
		{"remove members/same-org-manager", remove("members", "same-org-manager"), []string{"r21"}},
		{"remove departments/same-org", remove("departments", "same-org"), []string{"r21"}},
		{"remove positions/same-org", remove("positions", "same-org"), []string{"r21"}},
		{"remove docs/same-org", remove("docs", "same-org"), []string{"r21"}},
		{"remove users/co-member", remove("users", "co-member"), []string{"r1"}},
		{"remove users/self", remove("users", "self"), []string{"r2"}},
		{"widen orgs/members-read", widen("orgs", "members-read", "id"), []string{"r1", "r4"}},
		{"widen members/org-reads", widen("members", "org-reads", "org_id"), []string{"r1", "r4"}},
		{"widen docs/dept-member", widen("docs", "dept-member", "department_id"), []string{"r1"}},
		{"widen departments/org-reads", widen("departments", "org-reads", "org_id"), []string{"r1"}},
		{"widen docs/org-admin", widen("docs", "org-admin", "org_id"), []string{"r1", "r14"}},
		{"widen positions/org-reads", widen("positions", "org-reads", "org_id"), []string{"r1"}},
		{"widen members/admin-edits", widen("members", "admin-edits", "org_id"), []string{"r2"}},
		{"open users disable", open("users", "user", "disable", "enable", "reset_factors", "end_sessions"), []string{"r18"}},
		{"open audits", open("audits-open", "audit", "get", "list"), []string{"r19"}},
	}
	covered := map[string]bool{}
	for _, m := range muts {
		for _, r := range m.rows {
			covered[r] = true
		}
	}
	for _, r := range []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8", "r9", "r10", "r11", "r12", "r13", "r14", "r15", "r18", "r19", "r20", "r21"} { // r16 and r17 have mutations of their own (channels_test.go)
		if !covered[r] {
			t.Errorf("no mutation covers %s", r)
		}
	}
	for _, m := range muts {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			f := isolationWaiting(t, m.seed(t), 10*time.Second)
			for _, r := range m.rows {
				if f.failed[r] == "" {
					t.Errorf("%s still holds with %s", r, m.name)
				}
			}
		})
	}
}

func TestIsolation(t *testing.T) {
	t.Parallel()
	f := isolation(t, seed)
	for _, n := range f.notes {
		t.Log(n)
	}
	for r, why := range f.failed {
		t.Errorf("%s: %s", r, why)
	}
}
