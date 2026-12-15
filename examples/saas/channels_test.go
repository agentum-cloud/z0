// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, phase 4: the three channels that do not pass through a person's request: MCP (row 14), an outbox handler (row 16) and a flow (row 17),
// and F6 by flow (the claim as a flow run). Each row has a control (B's own works) and a mutation (the row that bounds the channel is broken and the
// row must fail).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// mcp calls a tool of /mcp as a key whose audience is <resource>/mcp (the answer of the tool: its status and the text of the document).
func (w *world) mcp(who, tool string, args map[string]any) res {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	w.hdr = map[string]string{"Accept": "application/json, text/event-stream", "Mcp-Protocol-Version": "2025-03-26"}
	defer func() { w.hdr = nil }()
	code, out, _ := w.send(w.tok[who], "POST", "/mcp", string(b), "")
	if code != 200 {
		return res{code, out}
	}
	if i := strings.Index(out, "data: "); i >= 0 {
		out = strings.SplitN(out[i+6:], "\n", 2)[0]
	}
	var r struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	if json.Unmarshal([]byte(out), &r) != nil || len(r.Result.Content) == 0 {
		return res{code, out}
	}
	text := r.Result.Content[0].Text
	var env struct{ Status int }
	_ = json.Unmarshal([]byte(text), &env)
	return res{env.Status, text}
}

// r14: MCP open and run repeat rows 1 to 4 for a key of B's admin whose audience is the MCP endpoint.
func (f *fx) r14() {
	_, out := f.do("aB", "POST", "/api_keys", fmt.Sprintf(`{"name":"mcp","kind":"agent","scopes":"docs:read docs:list docs:create docs:patch orgs:read orgs:list departments:read departments:list","audience":%q}`, resource+"/mcp"))
	f.tok["mcpB"] = field(out, "digest") // core answers the key once, in the member digest
	f.ok("r14", f.tok["mcpB"] != "", "mint the key: %.150s", out)
	open := func(href string) res { return f.mcp("mcpB", "open", map[string]any{"href": href}) }
	run := func(href, control string, input map[string]any) res {
		args := map[string]any{"href": href, "control": control, "input": input}
		if control != "create" { // a create takes no version
			args["version"] = "1"
		}
		return f.mcp("mcpB", "run", args)
	}
	B, A := f.id["B.doc"], f.id["A.doc"]
	f.is("r14", "own doc", open("/docs/"+B), 200) // the control: B reads its own through MCP
	a := open("/docs/" + A)
	f.same("r14", "open a doc of A", a, open("/docs/"+ghost))
	f.is("r14", "open a doc of A", a, 404)
	p := run("/docs/"+A, "patch", map[string]any{"title": "bx-mcp"})
	f.same("r14", "patch a doc of A", p, run("/docs/"+ghost, "patch", map[string]any{"title": "bx-mcp"}))
	f.ok("r14", p.code >= 400, "patch of A's doc answered %d %.150s", p.code, p.body)
	create := func(org string) res {
		return run("/docs", "create", map[string]any{"org_id": org, "title": "bx-mcp", "department_id": f.id["B.child"]})
	}
	c := create(f.id["A.org"])
	f.same("r14", "create naming A's org", c, create(ghost))
	f.ok("r14", c.code >= 400, "create in A answered %d %.150s", c.code, c.body)
	f.is("r14", "control: create in B", create(f.id["B.org"]), 201)
	f.same("r14", "list by A's org", open("/docs?org_id="+f.id["A.org"]), open("/docs?org_id="+ghost))
	f.ok("r14", strings.Contains(open("/docs").body, B) && !strings.Contains(open("/docs").body, A), "the list of B through MCP")
	f.blind("r14", func() string {
		return fmt.Sprint(open("/docs"), open("/docs?title_prefix=bx"), open("/docs/"+B), open("/members"))
	})
}

// waitMail waits for the handler to have mailed an invite.
func (m *mailbox) waitMail(member string) string {
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if to := m.invited(member); to != "" {
			return to
		}
	}
	return ""
}

func (m *mailbox) mailedTo(addr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, to := range m.invites {
		if to == addr {
			return true
		}
	}
	return false
}

// r16: the outbox handler of an invite reads the invite as its admin and writes nothing: B's view does not move when A invites, and the mail of
// each invite is to its own address.
func (f *fx) r16() {
	for _, o := range []string{"A", "B"} { // the control: the handler works in each org, as the admin who invited
		got := f.mail.waitMail(f.id[o+".inv"])
		f.ok("r16", got == "inv"+o+"@example.com", "the invite of %s was mailed to %q", o, got)
	}
	f.ok("r16", f.mail.invited(f.id["A.aseat"]) == "", "the seat the Hook made was mailed as an invite")
	view := func() string {
		return f.vw("aB", "/members", "/docs", "/departments", "/orgs", "/notes") + f.vw("mB", "/docs", "/members") + f.vh("aB", "/members", "/docs")
	}
	before := view()
	n := f.n + 1
	f.churn() // A invites, among others, late<n>
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end) && !f.mail.mailedTo(fmt.Sprintf("late%d@example.com", n)); time.Sleep(50 * time.Millisecond) {
	}
	f.ok("r16", f.mail.mailedTo(fmt.Sprintf("late%d@example.com", n)), "the handler never mailed A's new invite")
	time.Sleep(3 * time.Second) //testhygiene:ok an absence has no condition to wait for: a handler that writes into B has had its turn (each polls on its own)
	after := view()
	f.ok("r16", before == after, "B's view moved when A invited %s", firstDiff(before, after))
	f.ok("r16", len(before) > 200, "the view of B is empty")
}

// leak is the mutation of row 16: a handler written wrong, which for an invite of any org acts for B's admin and writes a doc in B.
type leak struct {
	mu               sync.Mutex
	org, dept, admin string
	armed            bool
}

func (l *leak) arm(org, dept, admin string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.org, l.dept, l.admin, l.armed = org, dept, admin, true
}

func leaky(l *leak) func(*world) z0.Option {
	return func(*world) z0.Option {
		var h z0.Handler
		h, opt := z0.WithPlugin(z0.Plugin{Name: "leaky", Handler: z0.Handler{
			Resources: []string{"member"},
			Match: func(_ context.Context, r z0.Request) []string {
				if r.Op == z0.OpCreate && r.New != nil && r.New["state"] == "invited" {
					return []string{"invited"}
				}
				return nil
			},
			Func: func(ctx context.Context, api http.Handler, _ z0.Event) error {
				l.mu.Lock()
				org, dept, admin, armed := l.org, l.dept, l.admin, l.armed
				l.mu.Unlock()
				if !armed {
					return nil
				}
				req := httptest.NewRequestWithContext(z0.WithAuthority(ctx, z0.AsHandlerFor(h, z0.Principal{Actor: admin, Kind: z0.KindPerson})), "POST", "/docs",
					strings.NewReader(fmt.Sprintf(`{"org_id":%q,"title":"bx-leak","department_id":%q}`, org, dept)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				api.ServeHTTP(w, req)
				if w.Code != http.StatusCreated {
					return fmt.Errorf("leak: %d %s", w.Code, w.Body)
				}
				return nil
			},
		}})
		return opt
	}
}

func TestRow16Matters(t *testing.T) {
	t.Parallel()
	l := &leak{}
	f := newFx(t, seed, leaky(l))
	l.arm(f.id["B.org"], f.id["B.child"], f.uid["aB"])
	f.r16()
	if f.failed["r16"] == "" {
		t.Error("r16 still holds with a handler that writes into B for an invite of A")
	}
	t.Log(f.failed["r16"])
}

// addRow puts a new version of the table of a resource in force, as the owner: the active table with inputs and rows added.
func (f *fx) addRow(check, resource string, inputs []string, rows ...string) {
	f.t.Helper()
	_, out := f.do("owner", "GET", "/decisions?resource="+resource, "")
	ds := items(out)
	if len(ds) != 1 {
		f.ok(check, false, "the decision of %s: %.200s", resource, out)
		return
	}
	d, _ := ds[0]["id"].(string)
	_, out = f.do("owner", "GET", "/decision_versions?decision_id="+d, "")
	var table map[string]any
	for _, v := range items(out) {
		if v["id"] == ds[0]["active_version_id"] { // the version in force is the one the decision names (RT98)
			table, _ = v["table"].(map[string]any)
		}
	}
	if table == nil {
		f.ok(check, false, "no active table of %s: %.200s", resource, out)
		return
	}
	for _, in := range inputs {
		var m any
		if err := json.Unmarshal([]byte(in), &m); err != nil {
			f.t.Fatal(err)
		}
		table["inputs"] = append(asList(table["inputs"]), m)
	}
	for _, r := range rows {
		var m any
		if err := json.Unmarshal([]byte(r), &m); err != nil {
			f.t.Fatal(err)
		}
		table["rows"] = append(asList(table["rows"]), m)
	}
	b, _ := json.Marshal(table)
	v := f.create(check, "owner", "/decision_versions", fmt.Sprintf(`{"decision_id":%q,"table":%s}`, d, b))
	code, out := f.do("owner", "POST", "/decisions/"+d+"/activate", fmt.Sprintf(`{"active_version_id":%q}`, v))
	f.ok(check, code == 200, "activate the table of %s: %d %.300s", resource, code, out)
}

func asList(v any) []any { l, _ := v.([]any); return l }

// flow makes a flow and puts its first version in force.
func (f *fx) flow(check, name, definition, fid string) {
	v := f.create(check, "owner", "/flow_versions", fmt.Sprintf(`{"flow_id":%q,"definition":%s}`, fid, definition))
	code, out := f.do("owner", "POST", "/flows/"+fid+"/activate", fmt.Sprintf(`{"active_version_id":%q}`, v))
	f.ok(check, code == 200, "activate the version of %s: %d %.300s", name, code, out)
}

// settle waits for n runs of a flow to have left running, and returns them.
func (f *fx) settle(check, fid string, n int) []map[string]any {
	var rs []map[string]any
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		_, out := f.do("owner", "GET", "/flow_runs?flow_id="+fid+"&limit=100", "")
		rs = items(out)
		done := len(rs) >= n
		for _, r := range rs {
			if r["status"] == "running" {
				done = false
			}
		}
		if done {
			return rs
		}
	}
	f.ok(check, false, "the runs of the flow did not settle: %d of %d", len(rs), n)
	return rs
}

func (f *fx) count(q string, args ...any) int {
	var n int
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

const starterInOrg = `{"name":"starter_in_org","value":{"count":{"resource":"member","where":{"all":[{"field":"org_id","eq":{"ref":"$record.org_id"}},{"field":"state","eq":"active"},{"field":"person","ne":null},{"field":"person","in":{"ref":"$actor.via"}}]}}}}`

// r17: a flow that makes a note of every doc. The account of the flow reads the doc and creates the note only where the starter is an active member
// of the org of the record (the input starter_in_org); a run started by B writes only in B. variant "" is the flow as shipped; "literal" is a flow
// written wrong (its note names A's org), which the row must stop; "nostarter" is that flow with the row's condition on the starter dropped.
func (f *fx) r17(variant string) {
	f.owner() // the owner the deploy declares (Z0_OWNER): flows and tables are the owner's
	A, B := f.id["A.org"], f.id["B.org"]
	fid := f.create("r17", "owner", "/flows", `{"name":"note_on_doc"}`)
	starter := `,{"field":"$input.starter_in_org","gte":1}`
	if variant == "nostarter" {
		starter = ""
	}
	f.addRow("r17", "doc", []string{starterInOrg}, fmt.Sprintf(`{"key":"flow-reads","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":%q},{"field":"$request.action","in":["get"]},{"field":"$input.starter_in_org","gte":1}]}}`, fid))
	f.addRow("r17", "note", []string{starterInOrg}, fmt.Sprintf(`{"key":"flow-creates","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":%q},{"field":"$request.action","in":["create"]}%s]}}`, fid, starter))
	// a write reads every ref it carries as the actor (F6): the note's org is read by the flow's account, so a row on org lets it, bound to the starter
	orgStarter := `,{"field":"$input.starter_org","gte":1}`
	if variant == "nostarter" {
		orgStarter = ""
	}
	f.addRow("r17", "org", []string{strings.Replace(strings.Replace(starterInOrg, "starter_in_org", "starter_org", 1), "$record.org_id", "$record.id", 1)},
		fmt.Sprintf(`{"key":"flow-reads-org","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":%q},{"field":"$request.action","in":["get"]}%s]}}`, fid, orgStarter))
	org := `"$input.org_id"`
	if variant != "" {
		org = fmt.Sprintf("%q", A)
	}
	f.flow("r17", "note_on_doc", fmt.Sprintf(`{"trigger":{"type":"doc.create"},"steps":[{"stepId":"note","operationId":"create_note","requestBody":{"org_id":%s,"title":"$input.title"}}]}`, org), fid)

	f.create("r17", "mB", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-flow","department_id":%q}`, B, f.id["B.child"]))
	f.create("r17", "aA", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"ax-flow","department_id":%q}`, A, f.id["A.child"]))
	runs := f.settle("r17", fid, 2)
	status := ""
	for _, r := range runs {
		status += fmt.Sprintf("%v/%v ", r["status"], r["why"])
	}
	f.notes = append(f.notes, "r17 "+variant+": runs "+status)
	f.ok("r17", f.count(`SELECT count(*) FROM notes WHERE org_id = $1::uuid AND title = 'bx-flow'`, A) == 0, "a run started by B wrote a note in A (%s)", status)
	if variant == "" {
		f.ok("r17", f.count(`SELECT count(*) FROM notes WHERE org_id = $1::uuid AND title = 'bx-flow'`, B) == 1, "the control: B's doc made no note in B (%s)", status)
		f.ok("r17", f.count(`SELECT count(*) FROM notes WHERE org_id = $1::uuid AND title = 'ax-flow'`, A) == 1, "the control: A's doc made no note in A (%s)", status)
		f.ok("r17", strings.Contains(f.req("aB", "GET", "/notes", "").body, "bx-flow") && !strings.Contains(f.req("aB", "GET", "/notes", "").body, "ax-flow"), "B lists its note only")
		// the runs are the owner's (gap 16): B's admin, whose org they are, is refused, and so is A's
		f.is("r17", "B's admin reads the runs of its org (gap 16)", f.req("aB", "GET", "/flow_runs?flow_id="+fid, ""), 403)
		before := f.vw("aB", "/notes", "/docs") + f.vw("mB", "/notes")
		f.n++
		d := field(func() string {
			_, o := f.do("aA", "POST", "/docs", fmt.Sprintf(`{"org_id":%q,"title":"bx-flow-churn","department_id":%q}`, A, f.id["A.child"]))
			return o
		}(), "id")
		f.ok("r17", d != "", "the churn doc")
		f.settle("r17", fid, 3)
		after := f.vw("aB", "/notes", "/docs") + f.vw("mB", "/notes")
		f.ok("r17", before == after && len(before) > 100, "B's notes moved when A's flow ran %s", firstDiff(before, after))
	}
}

// TestRow17: the flow as shipped holds, a flow written wrong is stopped by the row on the starter, and without that row it leaks.
func TestRow17(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		variant string
		holds   bool
	}{{"", true}, {"literal", true}, {"nostarter", false}} {
		t.Run("variant "+c.variant, func(t *testing.T) {
			t.Parallel()
			f := newFx(t, seed)
			f.r17(c.variant)
			for _, n := range f.notes {
				t.Log(n)
			}
			if c.holds && f.failed["r17"] != "" {
				t.Errorf("r17: %s", f.failed["r17"])
			}
			if !c.holds && f.failed["r17"] == "" {
				t.Error("r17 still holds without the condition on the starter")
			}
		})
	}
}

// TestF6ByFlow: the claim of an invite as a flow run. The invitee starts the run, the account of the flow claims the seat. The Hook of claim sets
// user_id to the actor of the write, which is the flow, never the starter, and a step reads no starter: the flow cannot seat its starter. The test
// pins what a run does today; when core lets a step name its starter, it fails, and the fixture seats by claim again.
func TestF6ByFlow(t *testing.T) {
	t.Parallel()
	f := newFx(t, seed)
	f.owner()
	f.signup("invB") // the address of B's pending invite
	fid := f.create("f6", "owner", "/flows", `{"name":"seat_by_claim"}`)
	f.addRow("f6", "member", nil, fmt.Sprintf(`{"key":"flow-claims","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":%q},{"field":"$request.action","in":["get","claim"]},{"field":"state","eq":"invited"}]}}`, fid))
	f.addRow("f6", "flow_run", nil, `{"key":"person-starts","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["create","get"]}]}}`)
	for _, p := range []string{`"parameters":{"id":"$input.id"}`, `"parameters":{"member_id":"$input.id"}`, `"parameters":{"member":"$input.id"}`, `"requestBody":{}`} { // the name of the path parameter of the action
		// with no trigger a run's $input has no field to name (the finding): the flow declares a resource through the trigger of an invite, and is started by hand
		def := `{"trigger":{"type":"member.create"},"steps":[{"stepId":"claim","operationId":"claim_member",` + p + `}]}`
		code, out := f.do("owner", "POST", "/flow_versions", fmt.Sprintf(`{"flow_id":%q,"definition":%s}`, fid, def))
		f.notes = append(f.notes, fmt.Sprintf("f6: the step with %s: %d %.160s", p, code, out))
		if code == 201 {
			code, out = f.do("owner", "POST", "/flows/"+fid+"/activate", fmt.Sprintf(`{"active_version_id":%q}`, field(out, "id")))
			f.ok("f6", code == 200, "activate: %d %.200s", code, out)
			break
		}
	}
	code, out := f.do("invB", "POST", "/flow_runs", fmt.Sprintf(`{"flow_id":%q,"record_id":%q}`, fid, f.id["B.inv"]))
	f.notes = append(f.notes, fmt.Sprintf("f6: start as the invitee: %d %.200s", code, out))
	// the second finding of F6: a run names its flow, a ref the actor reads, and no row lets an invitee read a flow. It is pinned as it is today: the
	// start is refused, so no run seats anybody; a row that opens flows to every person would start it, and then the Hook still seats the flow, not the invitee.
	f.ok("f6", code == 400 && strings.Contains(out, "unknown_reference"), "the start by the invitee changed: %d %.300s (a run now starts: read its seat below)", code, out)
	var runs []map[string]any
	if code == 201 || code == 202 {
		runs = f.settle("f6", fid, 1)
	}
	var state, user string
	_ = f.pool.QueryRow(context.Background(), `SELECT state, coalesce(user_id::text, '') FROM members WHERE id = $1::uuid`, f.id["B.inv"]).Scan(&state, &user)
	for _, r := range runs {
		f.notes = append(f.notes, fmt.Sprintf("f6: run %v why=%v node=%v; the seat is %s, user_id %q (the invitee is %s, the flow %s)", r["status"], r["why"], r["node"], state, user, f.uid["invB"], fid))
	}
	f.ok("f6", user != f.uid["invB"], "F6 is fixed in core: the flow seated its starter (%s, %s)", state, user)
	for _, n := range f.notes {
		t.Log(n)
	}
	for c, why := range f.failed {
		t.Errorf("%s: %s", c, why)
	}
}

// owner signs in the owner the deploy declares (Z0_OWNER): the start made the user unverified with no password, and the person proves the address
// with the code of a reset, which also sets a password (docs/identity.md, "The first user").
func (f *fx) owner() {
	const email = "owner@example.com"
	code, out, _ := f.send("", "POST", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email), "")
	if code != 202 {
		f.t.Fatalf("owner: request the code: %d %s", code, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":"correct horse battery staple"}`, field(out, "challenge"), email, f.mail.code(f.t, email, "reset"))
	code, out, _ = f.send("", "POST", "/auth/otp/verify", body, "")
	if code != 200 {
		f.t.Fatalf("owner: prove the address: %d %s", code, out)
	}
	f.tok["owner"] = field(out, "access_token")
}
