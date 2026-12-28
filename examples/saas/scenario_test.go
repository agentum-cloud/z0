// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// A client of the app over HTTP, the way a customer of the SaaS would use it. People sign up with a mailed code, one makes
// an org and is seated as its admin, invites others by address, the department tree and the head and manager rows give reads, one admin is kept,
// and an agent key acts as its person and no more. Each check is named for the rows it rests on; TestEveryRowGroupMatters removes the rows one
// group at a time and wants the check to fail, so no assertion passes by default.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/saas/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

const resource = "http://localhost:8080"

// mailbox keeps the mail the identity module sends, so a test reads the code as a person reads their inbox.
type mailbox struct {
	mu      sync.Mutex
	msgs    []mail.Message
	invites map[string]string // member id -> the address the invite handler mailed
	wait    time.Duration     // how long the matrix waits for an invite's mail (0: pgtest.Patience)
}

// patience is how long the matrix waits for an invite's mail: a mutation that stops the mail waits less than a gate under load may need.
func (m *mailbox) patience() time.Duration {
	if m.wait > 0 {
		return m.wait
	}
	return pgtest.Patience
}

// invite is the mailer of the invite handler (main.go inviteMail).
func (m *mailbox) invite(_ context.Context, to, member string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.invites == nil {
		m.invites = map[string]string{}
	}
	m.invites[member] = to
	return nil
}

func (m *mailbox) invited(member string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.invites[member]
}

func (m *mailbox) send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// code waits for the newest mail of purpose to an address (the sender runs after the commit, in a goroutine).
func (m *mailbox) code(t *testing.T, to, purpose string) string {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		m.mu.Lock()
		for i := len(m.msgs) - 1; i >= 0; i-- {
			if m.msgs[i].To == to && m.msgs[i].Purpose == purpose {
				c := m.msgs[i].Code
				m.mu.Unlock()
				return c
			}
		}
		m.mu.Unlock()
	}
	t.Fatalf("no %s mail to %s", purpose, to)
	return ""
}

// world is one app on a database of its own and the people, ids and answers of one run of the scenario. A check that fails is recorded under
// its name: the scenario reports them, and the mutation test wants the right ones.
type world struct {
	t      *testing.T
	app    *z0.App
	pool   *pgxpool.Pool
	mail   *mailbox
	tok    map[string]string // person -> access token, a key by its own name
	uid    map[string]string // person -> user id
	failed map[string]string // check -> what went wrong
	notes  []string
	hdr    map[string]string // headers added to every request (Accept for the hypermedia type, Idempotency-Key)
}

// newWorld starts the app, whose owner puts these rules in force; a variant adds an option made from the world (row 16 adds a handler that leaks).
func newWorld(t *testing.T, rules []byte, variants ...func(*world) z0.Option) *world {
	t.Helper()
	w, err := opened(t, rules, variants...)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// opened is newWorld with what the requests of the owner met: the first of them that was refused.
func opened(t *testing.T, rules []byte, variants ...func(*world) z0.Option) (*world, error) {
	t.Helper()
	pool := postgres(t)
	w := &world{t: t, pool: pool, mail: &mailbox{}, tok: map[string]string{}, uid: map[string]string{}, failed: map[string]string{}}
	_, mailPlugin := mail.New(w.mail.send)
	opts := []z0.Option{inviteMail(w.mail.invite), mailPlugin}
	for _, v := range variants {
		opts = append(opts, v(w))
	}
	id, err := identity.New(context.Background(), nil, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true},
		identity.WithScopes("docs:read", "docs:list", "docs:write", "docs:create", "docs:patch", "orgs:read", "orgs:list", "departments:read", "departments:list", "members:write"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	auditPlugin := audit.Plugin(audit.Of(schema.All))
	w.app, err = z0.New(schema.All, slices.Concat([]z0.Option{id.Plugin(), auditPlugin}, opts, []z0.Option{z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer())}, kek())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.app.Close)
	w.owner()
	return w, ownertest.PutInForce(w.app, ownertest.Bearer(w.tok["owner"]), rules)
}

// owner signs in the owner the deploy declares (Z0_OWNER), whose account the start made: flows and tables are the owner's.
func (w *world) owner() {
	const email = "owner@example.com"
	code, out, _ := w.send("", "POST", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email), "")
	if code != 202 {
		w.t.Fatalf("owner: request the code: %d %s", code, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":"correct horse battery staple"}`, field(out, "challenge"), email, w.mail.code(w.t, email, "reset"))
	code, out, _ = w.send("", "POST", "/auth/otp/verify", body, "")
	if code != 200 {
		w.t.Fatalf("owner: prove the address: %d %s", code, out)
	}
	w.tok["owner"] = field(out, "access_token")
}

// send is one HTTP request as a bearer token ("" for none).
func (w *world) send(tok, method, path, body, ifMatch string) (int, string, http.Header) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost:8080"
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	for k, v := range w.hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.app.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

// do sends as a person (or a token held in w.tok); a PATCH, a DELETE and an action carry the ETag of the record as that person reads it.
func (w *world) do(who, method, path, body string) (int, string) {
	tok := w.tok[who]
	tag := ""
	if segs := strings.Split(strings.Trim(path, "/"), "/"); len(segs) >= 2 && (method == "PATCH" || method == "PUT" || method == "DELETE" || (method == "POST" && len(segs) == 3)) {
		tag = `"1"`
		saved := w.hdr
		if strings.HasSuffix(path, "/restore") { // a deleted record is read in the hypermedia type only
			w.hdr = map[string]string{"Accept": "application/vnd.z0+json"}
		}
		if code, _, h := w.send(tok, "GET", "/"+segs[0]+"/"+segs[1], "", ""); code == 200 {
			tag = h.Get("ETag")
		}
		w.hdr = saved
	}
	code, out, _ := w.send(tok, method, path, body, tag)
	return code, out
}

// ok records a failed check under its name.
func (w *world) ok(check string, cond bool, format string, a ...any) {
	if !cond {
		w.failed[check] += fmt.Sprintf(format, a...) + "; "
	}
}

func field(body, key string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	s, _ := m[key].(string)
	return s
}

// items are the records of a list answer: the plain JSON list is an object with items, or an array.
func items(body string) []map[string]any {
	var a []map[string]any
	if json.Unmarshal([]byte(body), &a) == nil {
		return a
	}
	var o map[string][]map[string]any
	_ = json.Unmarshal([]byte(body), &o)
	for _, k := range []string{"items", "_items", "data"} {
		if o[k] != nil {
			return o[k]
		}
	}
	return nil
}

// create is a POST that must answer 201; it returns the id.
func (w *world) create(check, who, path, body string) string {
	code, out := w.do(who, "POST", path, body)
	w.ok(check, code == 201, "POST %s as %s: %d %s", path, who, code, out)
	return field(out, "id")
}

// patch is a PATCH that must answer 200.
func (w *world) patch(check, who, path, body string) {
	code, out := w.do(who, "PATCH", path, body)
	w.ok(check, code == 200, "PATCH %s as %s: %d %s", path, who, code, out)
}

// refused wants a refusal of the stated status, and that the body names the row when row is not empty.
func (w *world) refused(check, who, method, path, body string, want int, row string) {
	code, out := w.do(who, method, path, body)
	w.ok(check, code == want && strings.Contains(out, row), "%s %s as %s: %d %s, want %d %s", method, path, who, code, out, want, row)
}

// titles lists a path as a person and returns the sorted titles.
func (w *world) titles(who, path string) []string {
	code, out := w.do(who, "GET", path, "")
	if code != 200 {
		w.notes = append(w.notes, fmt.Sprintf("GET %s as %s: %d %.200s", path, who, code, out))
		return nil
	}
	var ts []string
	for _, r := range items(out) {
		s, _ := r["title"].(string)
		ts = append(ts, s)
	}
	slices.Sort(ts)
	return ts
}

// signup is the whole way in: a sign-up, the mailed code, the proof of the address (which is also a login).
func (w *world) signup(name string) {
	t := w.t
	email := name + "@example.com"
	code, out, _ := w.send("", "POST", "/auth/signup", fmt.Sprintf(`{"email":%q,"password":"correct horse battery staple"}`, email), "")
	if code != 202 {
		t.Fatalf("signup %s: %d %s", name, code, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"verify","code":%q}`, field(out, "challenge"), email, w.mail.code(t, email, "verify"))
	code, out, _ = w.send("", "POST", "/auth/otp/verify", body, "")
	if code != 200 {
		t.Fatalf("verify %s: %d %s", name, code, out)
	}
	w.tok[name] = field(out, "access_token")
	var id string
	// core's Email keeps the address in lower case; the test's names have capitals
	if err := w.pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = lower($1)`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	w.uid[name] = id
}

// join is an admin inviting a person by address and the person accepting; it returns the member id.
func (w *world) join(inviteCheck, _, admin, name, org, seat string) string {
	m := w.create(inviteCheck, admin, "/members", fmt.Sprintf(`{"org_id":%q,"email":%q,"seat":%q}`, org, name+"@example.com", seat))
	w.accept(name, m)
	return m
}

// accept is the invitee taking the seat by the row invitee-accepts. The accept names no org, so it needs no read of it (a write judges only the references it names).
func (w *world) accept(name, member string) {
	code, out := w.do(name, "POST", "/members/"+member+"/accept", `{}`)
	w.ok("accept", code == 200 && field(out, "status") == "active" && field(out, "user_id") == w.uid[name], "the accept of %s: %d %s", name, code, out)
}

// bounded wants who's PATCH of a member refused (403, or 404 where who cannot read it). It sends the ETag an admin of Acme reads, so a
// refusal never comes from a stale version.
func (w *world) bounded(who, member, body string) {
	_, _, h := w.send(w.tok["ann"], "GET", "/members/"+member, "", "")
	code, out, _ := w.send(w.tok[who], "PATCH", "/members/"+member, body, h.Get("ETag"))
	w.ok("accept-bounds", code == 403 || code == 404, "PATCH %s %s as %s: %d %s", member, body, who, code, out)
}

// acceptBounds tries every widening of an accept, one guard of the row invitee-accepts at a time, so dropping any one guard turns accept-bounds
// red (TestEveryAcceptGuardMatters, which says why $new.user_id has no mutant; $old.status is probed in run, on bob's active seat). Bob's
// invite inv is still open.
func (w *world) acceptBounds(acme, inv, annSeat, eng, pos string) {
	bob, cy := w.uid["bob"], w.uid["cy"]
	for _, extra := range []string{
		`"seat":"admin"`,
		`"leads":true`,
		fmt.Sprintf(`"department_id":%q`, eng),
		fmt.Sprintf(`"position_id":%q`, pos),
		fmt.Sprintf(`"manager_id":%q`, annSeat),
		`"salary":"100.00"`,
	} {
		w.bounded("bob", inv, fmt.Sprintf(`{"status":"active","user_id":%q,%s}`, bob, extra))
	}
	// A person on a seat still invited ($new.status); another address ($input.invitee, its email_key).
	w.bounded("bob", inv, fmt.Sprintf(`{"user_id":%q}`, bob))
	w.bounded("cy", inv, fmt.Sprintf(`{"status":"active","user_id":%q}`, cy))
	// A removed invite is not accepted again (404: cy cannot get it).
	gone := w.create("setup", "ann", "/members", fmt.Sprintf(`{"org_id":%q,"email":"cy@example.com"}`, acme))
	code, out := w.do("ann", "POST", "/members/"+gone+"/remove", `{}`)
	w.ok("setup", code == 200, "ann removes cy's invite: %d %s", code, out)
	w.bounded("cy", gone, fmt.Sprintf(`{"status":"active","user_id":%q}`, cy))
	// An address no longer proved (the input invitee's email_verified_at).
	fay := w.create("setup", "ann", "/members", fmt.Sprintf(`{"org_id":%q,"email":"fay@example.com"}`, acme))
	if _, err := w.pool.Exec(context.Background(), `UPDATE users SET email_verified_at = NULL WHERE id = $1`, w.uid["fay"]); err != nil {
		w.t.Fatal(err)
	}
	w.refused("accept-bounds", "fay", "POST", "/members/"+fay+"/accept", `{}`, 404, "")
}

// run is the scenario.
func (w *world) run() {
	for _, p := range []string{"ann", "bob", "cy", "dee", "eve", "fay"} {
		w.signup(p)
	}

	// The first seat: the person who makes an org is its admin, in the transaction of the create (the Hook, judged by the row first-seat).
	acme := w.create("first-seat", "ann", "/orgs", `{"name":"Acme"}`)
	code, out := w.do("ann", "GET", "/members?org_id="+acme, "")
	w.ok("first-seat", code == 200 && strings.Contains(out, `"seat":"admin"`) && strings.Contains(out, `"status":"active"`) && strings.Contains(out, w.uid["ann"]), "the seat of the creator: %d %s", code, out)
	var annSeat string
	if its := items(out); len(its) == 1 {
		annSeat, _ = its[0]["id"].(string)
	}
	w.refused("first-seat", "ann", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"user_id":%q,"seat":"admin","status":"active"}`, acme, w.uid["ann"]), 403, "")
	w.refused("org-wall", "bob", "GET", "/orgs/"+acme, "", 404, "")

	// A second org, and the person active in both: ann is an admin of Other as well.
	other := w.create("setup", "cy", "/orgs", `{"name":"Other"}`)
	x := w.create("setup", "cy", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"X"}`, other))
	w.join("setup", "setup", "cy", "ann", other, "admin")

	// The department tree, and a position: the accept's probes name them.
	eng := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Eng"}`, acme))
	plat := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Platform","parent_id":%q}`, acme, eng))
	infra := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Infra","parent_id":%q}`, acme, plat))
	sales := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Sales"}`, acme))
	code, out = w.do("ann", "GET", "/departments?parent_id="+plat, "")
	w.ok("dept-write", code == 200 && strings.Contains(out, infra), "children of Platform: %d %s", code, out)
	w.refused("same-org-parent", "ann", "POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Bad","parent_id":%q}`, acme, x), 403, "same-org")
	pos := w.create("setup", "ann", "/positions", fmt.Sprintf(`{"org_id":%q,"title":"Dev","department_id":%q}`, acme, eng))

	// Invite and accept: an address is invited by an admin of the org; the person who proves that address takes the seat, and nothing more.
	inv := w.create("admin-invites", "ann", "/members", fmt.Sprintf(`{"org_id":%q,"email":"bob@example.com"}`, acme))
	w.refused("admin-invites", "cy", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"cy@example.com"}`, acme), 403, "") // cy is no admin of Acme
	w.refused("accept", "cy", "POST", "/members/"+inv+"/accept", `{}`, 404, "")                                                // another address
	bobSeat := inv
	code, out = w.do("bob", "GET", "/members/"+inv, "") // the invitee reads the invite (row invitee) and accepts it (row invitee-accepts)
	w.ok("invitee", code == 200 && field(out, "status") == "invited", "bob reads his invite: %d %s", code, out)
	w.acceptBounds(acme, inv, annSeat, eng, pos)
	w.accept("bob", inv)
	w.refused("dept-write", "bob", "POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Mine"}`, acme), 403, "") // a member, no admin

	// The people of the tree: dee heads Platform, eve is in Sales and reports to bob, bob is in Eng.
	dee := w.join("setup", "setup", "ann", "dee", acme, "member")
	eve := w.join("setup", "setup", "ann", "eve", acme, "member")
	w.patch("member-edit", "ann", "/members/"+dee, fmt.Sprintf(`{"department_id":%q,"leads":true}`, plat))
	w.patch("member-edit", "ann", "/members/"+bobSeat, fmt.Sprintf(`{"department_id":%q}`, eng))
	// An active member does not empty what the admin set on the seat: invitee-accepts wants the seat invited ($old.status), not only its fields null.
	w.refused("accept-bounds", "bob", "PATCH", "/members/"+bobSeat, `{"department_id":null}`, 403, "")
	w.patch("member-edit", "ann", "/members/"+eve, fmt.Sprintf(`{"department_id":%q,"manager_id":%q}`, sales, bobSeat))
	w.refused("same-org-member", "ann", "PATCH", "/members/"+bobSeat, fmt.Sprintf(`{"department_id":%q}`, x), 403, "same-org")

	// Docs: the head reads below her department, a manager reads the docs of her reports, a member the docs of her department.
	for _, d := range [][2]string{{"eng-doc", eng}, {"plat-doc", plat}, {"infra-doc", infra}, {"sales-ann", sales}} {
		w.create("setup", "ann", "/docs", fmt.Sprintf(`{"org_id":%q,"title":%q,"department_id":%q}`, acme, d[0], d[1]))
	}
	w.create("dept-member", "eve", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"sales-eve","department_id":%q}`, acme, sales))
	w.refused("same-org-doc", "ann", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bad","department_id":%q}`, acme, x), 403, "same-org")
	w.ok("head-below", slices.Equal(w.titles("dee", "/docs"), []string{"infra-doc", "plat-doc"}), "the head sees %v", w.titles("dee", "/docs"))
	w.ok("dept-member", slices.Equal(w.titles("eve", "/docs"), []string{"sales-ann", "sales-eve"}), "a member sees %v", w.titles("eve", "/docs"))
	w.ok("manager", slices.Equal(w.titles("bob", "/docs"), []string{"eng-doc", "sales-eve"}), "the manager sees %v", w.titles("bob", "/docs"))
	w.ok("org-wall", w.titles("cy", "/docs") == nil || len(w.titles("cy", "/docs")) == 0, "an outsider sees %v", w.titles("cy", "/docs"))

	// An agent key acts as its person: dee's key reads what dee reads, writes nothing its scope lacks, and invites nobody.
	code, out = w.do("dee", "POST", "/api_keys", fmt.Sprintf(`{"name":"agent","kind":"agent","scopes":"docs:read docs:list","audience":%q}`, resource))
	w.ok("agent-key", code == 201, "mint a key: %d %s", code, out)
	w.tok["dee-key"] = field(out, "digest") // core answers the key once, in the member digest
	w.ok("agent-key", slices.Equal(w.titles("dee-key", "/docs"), []string{"infra-doc", "plat-doc"}), "the key sees %v", w.titles("dee-key", "/docs"))
	w.refused("agent-key", "dee-key", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"nope","department_id":%q}`, acme, plat), 403, "")
	w.refused("agent-key", "dee-key", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"zed@example.com"}`, acme), 403, "")

	// One admin is kept: the last admin of an org neither leaves nor steps down; with two, one may.
	w.refused("keep-one-admin", "ann", "POST", "/members/"+annSeat+"/remove", `{}`, 403, "keep-one-admin")
	w.refused("keep-one-admin", "ann", "PATCH", "/members/"+annSeat, `{"seat":"member"}`, 403, "keep-one-admin")
	w.patch("keep-one-admin", "ann", "/members/"+bobSeat, `{"seat":"admin"}`)
	w.patch("keep-one-admin", "ann", "/members/"+annSeat, `{"seat":"member"}`)
	w.refused("keep-one-admin", "bob", "POST", "/members/"+bobSeat+"/remove", `{}`, 403, "keep-one-admin")
	code, out = w.do("bob", "POST", "/members/"+eve+"/remove", `{}`)
	w.ok("remove", code == 200 && field(out, "status") == "removed", "bob removes eve: %d %s", code, out)
	w.refused("remove", "eve", "GET", "/orgs/"+acme, "", 404, "") // a removed member sees nothing of the org
	w.ok("remove", len(w.titles("eve", "/docs")) == 0, "eve still sees %v", w.titles("eve", "/docs"))
}

func TestScenario(t *testing.T) {
	t.Parallel()
	w := newWorld(t, rules)
	w.run()
	for _, n := range w.notes {
		t.Log(n)
	}
	for c, why := range w.failed {
		t.Errorf("%s: %s", c, why)
	}
}

// without is the rules with the row of "table/row" removed.
func without(t *testing.T, which string) []byte {
	t.Helper()
	table, row, _ := strings.Cut(which, "/")
	var all []map[string]any
	if err := json.Unmarshal(rules, &all); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tb := range all {
		if tb["name"] != table {
			continue
		}
		rows := tb["table"].(map[string]any)["rows"].([]any)
		tb["table"].(map[string]any)["rows"] = slices.DeleteFunc(rows, func(r any) bool {
			hit := r.(map[string]any)["key"] == row
			if hit {
				n++
			}
			return hit
		})
	}
	if n != 1 {
		t.Fatalf("%s: %d rows removed", which, n)
	}
	b, _ := json.Marshal(all)
	return b
}

// TestEveryRowGroupMatters removes one group of rows and wants the checks that rest on it to fail: an assertion that stays green without its row
// proves nothing.
func TestEveryRowGroupMatters(t *testing.T) {
	t.Parallel()
	for _, m := range []struct {
		row    string
		checks []string
	}{
		{"members/first-seat", []string{"first-seat"}},
		{"orgs/creator-reads", []string{"first-seat"}},
		{"members/admin-invites", []string{"admin-invites"}},
		{"members/invitee", []string{"invitee"}},
		{"members/invitee-accepts", []string{"accept"}},
		{"members/admin-edits", []string{"member-edit"}},
		{"members/same-org-department", []string{"same-org-member"}},
		{"members/keep-one-admin", []string{"keep-one-admin"}},
		{"departments/admin-writes", []string{"dept-write"}},
		{"departments/same-org", []string{"same-org-parent"}},
		{"docs/same-org", []string{"same-org-doc"}},
		{"docs/dept-member", []string{"dept-member"}},
		{"docs/head-below", []string{"head-below", "agent-key"}},
		{"docs/manager", []string{"manager"}},
	} {
		t.Run(m.row, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, without(t, m.row))
			w.run()
			for _, c := range m.checks {
				if w.failed[c] == "" {
					t.Errorf("check %s still passes with %s removed", c, m.row)
				}
			}
		})
	}
}

// withoutAtom is the rules with one condition removed: the one on field, in the row or the input named "table/key".
func withoutAtom(t *testing.T, which, field string) []byte {
	t.Helper()
	table, key, _ := strings.Cut(which, "/")
	var all []map[string]any
	if err := json.Unmarshal(rules, &all); err != nil {
		t.Fatal(err)
	}
	n := 0
	drop := func(where any) {
		w := where.(map[string]any)
		w["all"] = slices.DeleteFunc(w["all"].([]any), func(c any) bool {
			hit := c.(map[string]any)["field"] == field
			if hit {
				n++
			}
			return hit
		})
	}
	for _, tb := range all {
		if tb["name"] != table {
			continue
		}
		tab := tb["table"].(map[string]any)
		for _, r := range tab["rows"].([]any) {
			if r := r.(map[string]any); r["key"] == key {
				drop(r["when"])
			}
		}
		for _, in := range tab["inputs"].([]any) {
			if in := in.(map[string]any); in["name"] == key {
				drop(in["value"].(map[string]any)["count"].(map[string]any)["where"])
			}
		}
	}
	if n != 1 {
		t.Fatalf("%s %s: %d conditions removed", which, field, n)
	}
	b, _ := json.Marshal(all)
	return b
}

// TestEveryAcceptGuardMatters drops one guard of the accept at a time and wants its check to fail: the row invitee-accepts is all that bounds
// what an invitee writes on the accept and on a PATCH to active. One guard is not dropped, as no request can tell it apart from its absence:
// $new.user_id = $actor.id, because the Hook writes the actor into user_id on the move invited -> active.
func TestEveryAcceptGuardMatters(t *testing.T) {
	t.Parallel()
	for _, m := range [][3]string{
		{"members/invitee-accepts", "$old.status", "accept-bounds"}, // bob, active, empties the department ann set
		{"members/invitee-accepts", "$new.status", "accept-bounds"},
		{"members/invitee-accepts", "$new.seat", "accept-bounds"},
		{"members/invitee-accepts", "$new.leads", "accept-bounds"},
		{"members/invitee-accepts", "$new.department_id", "accept-bounds"},
		{"members/invitee-accepts", "$new.position_id", "accept-bounds"},
		{"members/invitee-accepts", "$new.manager_id", "accept-bounds"},
		{"members/invitee-accepts", "$new.salary", "accept-bounds"},
		{"members/invitee-accepts", "$input.invitee", "accept-bounds"},
		{"members/invitee", "email", "accept"}, // cy then reads bob's invite and accepts it
		{"members/invitee", "email_verified_at", "accept-bounds"},
	} {
		t.Run(m[0]+"/"+m[1], func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, withoutAtom(t, m[0], m[1]))
			w.run()
			if w.failed[m[2]] == "" {
				t.Errorf("check %s still passes with %s of %s dropped", m[2], m[1], m[0])
			}
		})
	}
}
