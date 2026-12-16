// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, phase 2: a client of the app over HTTP, the way a customer of the SaaS would use it. People sign up with a mailed code, one makes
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

// newWorld starts the app on the seed; a variant adds an option made from the world (row 16 adds a handler that leaks).
func newWorld(t *testing.T, seed []byte, variants ...func(*world) z0.Option) *world {
	t.Helper()
	pool := postgres(t)
	w := &world{t: t, pool: pool, mail: &mailbox{}, tok: map[string]string{}, uid: map[string]string{}, failed: map[string]string{}}
	_, mailPlugin := mail.New(w.mail.send)
	opts := []z0.Option{inviteMail(w.mail.invite), mailPlugin}
	for _, v := range variants {
		opts = append(opts, v(w))
	}
	id, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true},
		identity.WithScopes("docs:read", "docs:list", "docs:write", "docs:create", "docs:patch", "orgs:read", "orgs:list", "departments:read", "departments:list", "members:write"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	auditPlugin := audit.Plugin()
	w.app, err = z0.New(schemas(), slices.Concat([]z0.Option{id.Plugin(), auditPlugin}, opts, []z0.Option{z0.WithPool(pool), z0.WithSeed(seed), z0.WithAuth(resource, id.Verify, id.Issuer()), kek()})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.app.Close)
	return w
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
	if err := w.pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	w.uid[name] = id
}

// join is an admin inviting a person by address and the person claiming the seat; it returns the member id.
func (w *world) join(inviteCheck, _, admin, name, org, seat string) string {
	m := w.create(inviteCheck, admin, "/members", fmt.Sprintf(`{"org_id":%q,"email":%q,"seat":%q}`, org, name+"@example.com", seat))
	code, out := w.do(name, "POST", "/members/"+m+"/claim", `{}`)
	w.ok("claim-cannot", code != 200, "F6 is fixed in core: the claim of %s answered %d %s; the test seats by claim again", name, code, out)
	w.seat(name, m)
	return m
}

// seat is F6 of the plan: with no row that lets the invitee read the org, the claim is refused (a patch reads every ref it carries, internal/engine/refs.go),
// and no workaround may weaken isolation. The fixture seats the person in the database, as the claim would have.
func (w *world) seat(name, member string) {
	if _, err := w.pool.Exec(context.Background(), `UPDATE members SET state = 'active', user_id = $1::uuid, person = $2 WHERE id::text = $3`, w.uid[name], w.uid[name], member); err != nil {
		w.t.Fatal(err)
	}
}

// run is the scenario.
func (w *world) run() {
	for _, p := range []string{"ann", "bob", "cy", "dee", "eve"} {
		w.signup(p)
	}

	// The first seat: the person who makes an org is its admin, in the transaction of the create (the Hook, judged by the row first-seat).
	acme := w.create("first-seat", "ann", "/orgs", `{"name":"Acme"}`)
	code, out := w.do("ann", "GET", "/members?org_id="+acme, "")
	w.ok("first-seat", code == 200 && strings.Contains(out, `"seat":"admin"`) && strings.Contains(out, `"state":"active"`) && strings.Contains(out, w.uid["ann"]), "the seat of the creator: %d %s", code, out)
	var annSeat string
	if its := items(out); len(its) == 1 {
		annSeat, _ = its[0]["id"].(string)
	}
	w.refused("first-seat", "ann", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"user_id":%q,"seat":"admin","state":"active"}`, acme, w.uid["ann"]), 403, "")
	w.refused("org-wall", "bob", "GET", "/orgs/"+acme, "", 404, "")

	// Invite and claim: an address is invited by an admin of the org; the person who proves that address claims the seat.
	inv := w.create("admin-invites", "ann", "/members", fmt.Sprintf(`{"org_id":%q,"email":"bob@example.com"}`, acme))
	w.refused("admin-invites", "cy", "POST", "/members", fmt.Sprintf(`{"org_id":%q,"email":"cy@example.com"}`, acme), 403, "") // cy is no admin of Acme
	w.refused("claim", "cy", "POST", "/members/"+inv+"/claim", `{}`, 404, "")                                                  // another address
	bobSeat := inv
	code, out = w.do("bob", "GET", "/members/"+inv, "") // the invitee reads the invite (row invitee) but cannot claim it (F6, see seat)
	w.ok("invitee", code == 200 && field(out, "state") == "invited", "bob reads his invite: %d %s", code, out)
	code, out = w.do("bob", "POST", "/members/"+inv+"/claim", `{}`)
	w.ok("claim-cannot", code != 200, "F6 is fixed in core: the claim answered %d %s", code, out)
	w.seat("bob", inv)

	// A second org, and the person active in both: ann is an admin of Other as well.
	other := w.create("setup", "cy", "/orgs", `{"name":"Other"}`)
	x := w.create("setup", "cy", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"X"}`, other))
	w.join("setup", "setup", "cy", "ann", other, "admin")

	// The department tree.
	eng := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Eng"}`, acme))
	plat := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Platform","parent_id":%q}`, acme, eng))
	infra := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Infra","parent_id":%q}`, acme, plat))
	sales := w.create("dept-write", "ann", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Sales"}`, acme))
	w.refused("dept-write", "bob", "POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Mine"}`, acme), 403, "")
	code, out = w.do("ann", "GET", "/departments?parent_id="+plat, "")
	w.ok("dept-write", code == 200 && strings.Contains(out, infra), "children of Platform: %d %s", code, out)
	w.refused("same-org-parent", "ann", "POST", "/departments", fmt.Sprintf(`{"org_id":%q,"name":"Bad","parent_id":%q}`, acme, x), 403, "same-org")

	// The people of the tree: dee heads Platform, eve is in Sales and reports to bob, bob is in Eng.
	dee := w.join("setup", "setup", "ann", "dee", acme, "member")
	eve := w.join("setup", "setup", "ann", "eve", acme, "member")
	w.patch("member-edit", "ann", "/members/"+dee, fmt.Sprintf(`{"department_id":%q,"leads":true}`, plat))
	w.patch("member-edit", "ann", "/members/"+bobSeat, fmt.Sprintf(`{"department_id":%q}`, eng))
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
	w.ok("remove", code == 200 && field(out, "state") == "removed", "bob removes eve: %d %s", code, out)
	w.refused("remove", "eve", "GET", "/orgs/"+acme, "", 404, "") // a removed member sees nothing of the org
	w.ok("remove", len(w.titles("eve", "/docs")) == 0, "eve still sees %v", w.titles("eve", "/docs"))
}

func TestScenario(t *testing.T) {
	t.Parallel()
	w := newWorld(t, seed)
	w.run()
	for _, n := range w.notes {
		t.Log(n)
	}
	for c, why := range w.failed {
		t.Errorf("%s: %s", c, why)
	}
}

// without is the seed with the row of "table/row" removed.
func without(t *testing.T, which string) []byte {
	t.Helper()
	table, row, _ := strings.Cut(which, "/")
	var all []map[string]any
	if err := json.Unmarshal(seed, &all); err != nil {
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
