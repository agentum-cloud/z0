// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package erptest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

// The base of the ERP acceptance build: the three kinds of token, and the probes P1 to P6, each a test
// of an unknown the cases rest on. A probe that finds a core gap is skipped with the gap's reason.

func TestMain(m *testing.M) { erptest.Main(m) }

// flowRow lets the flow of the name make the actions on a resource.
func flowRow(key, flow string, actions ...string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","eq":{"flow":"` + flow + `"}},{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

// ok is the outcome a completed step row kept (its answer, the outputs among it).
func ok(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	b, _ := json.Marshal(o["ok"])
	return string(b)
}

// TestBaseTokens: a person's login, an agent's consent (the code grant of the assistant's client) and a standing agent (client_credentials of a machine
// client) are three principals the rows tell apart by $request.kind and $actor.via, and a write records the actor, the kind and the via of each.
// The three tokens are all access, so the $request.token atom of each row is the same (it keeps the rows to a login's or a client's token, never
// a key or a run). A table of customer has one create row for each, on its own code: each token creates its own and none of the other two.
func TestBaseTokens(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	toks := map[string]string{
		"person":   w.Person("ann"),
		"consent":  w.Consent("ann", "customers:create customers:read"),
		"standing": w.Standing("erpbot", "customers:create customers:read"),
	}
	ann, bot := w.UserID("ann"), w.UserID("erpbot")
	for name, want := range map[string]struct {
		actor, via, token string
		kind              z0.Kind
	}{
		"person":   {ann, "", "access", z0.KindPerson},
		"consent":  {ann, w.Assistant, "access", z0.KindAgent},
		"standing": {bot, "", "access", z0.KindAgent},
	} {
		p, err := w.ID.Verify(context.Background(), toks[name])
		if err != nil || p.Actor != want.actor || p.Via != want.via || p.Kind != want.kind || p.Claims["token_kind"] != want.token {
			t.Errorf("%s: %+v %v, want actor %s via %q kind %s token %s", name, p, err, want.actor, want.via, want.kind, want.token)
		}
	}
	direct := `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}}`
	rows := []string{
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`,
		`{"key":"person","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"code","eq":"by-person"},{"field":"$request.kind","eq":"person"},{"field":"$request.token","eq":"access"},` + direct + `]},"then":{"effect":"allow"}}`,
		`{"key":"consent","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"code","eq":"by-consent"},{"field":"$request.kind","eq":"agent"},{"field":"$request.token","eq":"access"},{"field":"$actor.via","has":"` + w.Assistant + `"}]},"then":{"effect":"allow"}}`,
		`{"key":"standing","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"code","eq":"by-standing"},{"field":"$request.kind","eq":"agent"},{"field":"$request.token","eq":"access"},` + direct + `]},"then":{"effect":"allow"}}`,
	}
	w.Put("customer", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+strings.Join(rows, ",")+`]}`)
	for _, tok := range []string{"person", "consent", "standing"} {
		for _, code := range []string{"person", "consent", "standing"} {
			got, out, _ := w.Do(toks[tok], "POST", "/customers", `{"code":"by-`+code+`","name":"`+tok+`"}`)
			if tok == code && got != 201 || tok != code && !erptest.Refused(got, out, "default") {
				t.Errorf("the %s token creates by-%s: %d %v", tok, code, got, out)
			}
		}
	}
	for code, want := range map[string][3]string{"by-person": {ann, "person", ""}, "by-consent": {ann, "agent", w.Assistant}, "by-standing": {bot, "agent", ""}} {
		if n := w.Count(`SELECT count(*) FROM customers WHERE code = $1 AND created_by = $2 AND created_kind = $3 AND coalesce(created_via, '') = $4`, code, want[0], want[1], want[2]); n != 1 {
			t.Errorf("%s does not record actor %s, kind %s, via %q", code, want[0], want[1], want[2])
		}
	}
}

// TestMasterStaffOnly: staff and customers are separate. erp-web admits no sign-up (staff join by invitation), and a stranger who signs up
// through the shop's client is a customer: no staff_member, so the master tables give them the catalogue and no write. Their vendor create and their
// product reprice are 403, and their vendor approve is 404, the vendor being hidden from a customer; the records stay as they were. A staff
// member makes the same three writes, and then no longer patches the approved vendor.
func TestMasterStaffOnly(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	if c, out, _ := w.Do("", "POST", "/auth/signup", `{"email":"walkin@example.com","password":"`+erptest.Password+`","client_id":"`+erptest.WebClient+`"}`); c != 404 {
		t.Errorf("a sign-up through erp-web: %d %v, want 404", c, out)
	}
	staff, eve := w.Person("sam"), w.Customer("eve")
	v := w.Make(staff, "/vendors", `{"code":"V1","name":"A"}`)
	p := w.Make(staff, "/products", `{"sku":"P1","name":"p","price":"9.00","vendor_id":"`+v+`"}`)
	tag := func(path string) string { _, _, h := w.Do(staff, "GET", path, ""); return h.Get("ETag") }
	if c, out, _ := w.Do(eve, "POST", "/vendors", `{"code":"V2","name":"B"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("the customer creates a vendor: %d %v", c, out)
	}
	if c, out, _ := w.Do(eve, "PATCH", "/products/"+p, `{"price":"0.01"}`, "If-Match", tag("/products/"+p)); !erptest.Refused(c, out, "default") {
		t.Errorf("the customer reprices a product: %d %v", c, out)
	}
	if c, out, _ := w.Do(eve, "POST", "/vendors/"+v+"/approve", `{}`, "If-Match", tag("/vendors/"+v)); c != 404 {
		t.Errorf("the customer approves a vendor: %d %v, want 404", c, out)
	}
	if n := w.Count(`SELECT count(*) FROM vendors WHERE status = 'new'`) + w.Count(`SELECT count(*) FROM products WHERE id = $1 AND price = 9.00`, p); n != 2 {
		t.Errorf("a refused write changed the master data")
	}
	w.Get(eve, "/products/"+p) // the catalogue
	w.Make(staff, "/customers", `{"code":"C1","name":"One"}`)
	if c, out, _ := w.Do(eve, "GET", "/customers", ""); c == 200 && out["items"] != nil && len(out["items"].([]any)) != 0 {
		t.Errorf("the customer lists the customers: %v", out)
	}
	if c := w.Move(staff, "/vendors/"+v, "approve", ""); c != 200 {
		t.Errorf("the staff member approves the vendor: %d", c)
	}
	// an approved vendor is frozen (staff-writes asks $old.status eq new): its name and address stay what the approver saw
	if c, out := w.PatchOut(staff, "/vendors/"+v, `{"name":"Someone else"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("the staff member renames the approved vendor: %d %v", c, out)
	}
	if c := w.Patch(staff, "/products/"+p, `{"price":"8.00"}`); c != 200 {
		t.Errorf("the staff member reprices the product: %d", c)
	}
}

// P1 (cases 7, 14, 15): a flow that reads $old and $new of email_verified_at starts one run when identity proves an address (the module's
// own confirmed fact, a write with no actor): none for a sign-up that is not proved, and none for a later proof of an address that was verified
// already (a password reset). The trigger names the action, user.verify_email: a flow on user.patch hears none of the proofs (measured), though the
// event's Op is patch (docs/identity.md, "Events of the user").
//
// ann's first run ends before her reset, so one_run_per_record refuses nothing and only the $old atom can keep the reset from a second run;
// the control, the same flow without that atom, counts the second run.
func TestProbeP1VerifiedAddressStartsOneRun(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		criteria string
		ann      int
	}{
		"probe":   {`{"field":"$old.email_verified_at","eq":null},{"field":"$new.email_verified_at","ne":null}`, 1},
		"control": {`{"field":"$new.email_verified_at","ne":null}`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := erptest.New(t)
			fid, ver := w.Flow("p1-verified", `{"trigger":{"type":"user.verify_email","criteria":{"all":[`+c.criteria+`]}},
				"steps":[{"stepId":"read","operationId":"get_user","parameters":{"id":"$input.id"}}]}`)
			w.AddRows("user", flowRow("p1-reads", "p1-verified", "get"))
			w.Activate(ver)
			w.Customer("ann")
			ann := w.UserID("ann")
			if run := w.RunOn(fid, ann); w.Ends(run) != "completed" {
				t.Fatalf("ann's first run: %v", w.Steps(run))
			}
			// bob signs up and proves nothing; ann resets her password, which proves her address again
			if c, out, _ := w.Do("", "POST", "/auth/signup", `{"email":"bob@example.com","password":"`+erptest.Password+`","client_id":"`+w.Shop+`"}`); c != 202 {
				t.Fatalf("bob's sign-up: %d %v", c, out)
			}
			seen := w.Mail.Seen("ann@example.com", "reset")
			c2, out, _ := w.Do("", "POST", "/auth/otp", `{"email":"ann@example.com","purpose":"reset"}`)
			if c2 != 202 {
				t.Fatalf("ann asks a reset: %d %v", c2, out)
			}
			body := fmt.Sprintf(`{"challenge":%q,"email":"ann@example.com","purpose":"reset","code":%q,"password":"another horse battery staple"}`, out["challenge"], w.Mail.Code(t, "ann@example.com", "reset", seen))
			if c, out, _ := w.Do("", "POST", "/auth/otp/verify", body); c != 200 {
				t.Fatalf("ann's reset: %d %v", c, out)
			}
			// every event of ann and bob is in the outbox from its commit: none pending means each was delivered, the flow's trigger included
			w.Eventually("the outbox delivered ann's and bob's writes", func() bool {
				return w.Count(`SELECT count(*) FROM z0_outbox WHERE status IN ('pending', 'claimed')
					AND record_id::text IN (SELECT id::text FROM users WHERE email IN ('ann@example.com', 'bob@example.com'))`) == 0
			})
			if n := w.Count(`SELECT count(*) FROM flow_runs WHERE flow_id = $1 AND record_id = $2`, fid, ann); n != c.ann {
				t.Errorf("ann's proof and reset started %d runs, want %d", n, c.ann)
			}
			if n := w.Count(`SELECT count(*) FROM flow_runs r JOIN users u ON u.id::text = r.record_id WHERE r.flow_id = $1 AND u.email = 'bob@example.com'`, fid); n != 0 {
				t.Errorf("bob's sign-up that proved nothing started %d runs", n)
			}
		})
	}
}

// P2 (case 8): a flow step calls disable on a user under an app row that names the flow; the person's token is refused from then on.
func TestProbeP2FlowDisablesAUser(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	vic := w.Person("vic")
	// the trigger names the resource a run is on: no test enables a user, so only the start by hand makes a run
	fid, ver := w.Flow("p2-disable", `{"trigger":{"type":"user.enable"},"steps":[{"stepId":"off","operationId":"disable_user","parameters":{"id":"$input.id"}}]}`)
	w.AddRows("user", flowRow("p2-disables", "p2-disable", "get", "disable")) // the owner's get of a user is the world's (Person)
	w.Activate(ver)
	run := w.Start(fid, w.UserID("vic"))
	if got := w.Ends(run); got != "completed" {
		t.Fatalf("the run is %s: %v", got, w.Steps(run))
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE id = $1 AND disabled_at IS NOT NULL`, w.UserID("vic")); n != 1 {
		t.Errorf("the user is not disabled")
	}
	if c, _, _ := w.Do(vic, "GET", "/customers", ""); c != 401 {
		t.Errorf("the disabled person's token reads: %d", c)
	}
}

// P3 (cases 6, 15): a step lists, and the next step reads the first id it kept.
//
// A call step of a list operation is a list step: it keeps $steps.<step>.ids and $steps.<step>.first, ids only, and a later step gets
// a field by the id (case 15's round robin takes the first of a list sorted by a stored counter). Also: a flow with no trigger cannot read $input
// (the save answers unknown_path "id is not an input"), so its trigger names the resource it is started on.
func TestProbeP3OutputOfAList(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	o := w.Person("sam")
	w.Make(o, "/customers", `{"code":"C1","name":"One"}`)
	two := w.Make(o, "/customers", `{"code":"C2","name":"Two"}`)
	fid, ver := w.Flow("p3-first", `{"trigger":{"type":"customer.patch","fields":["tier"]},"steps":[
		{"stepId":"find","operationId":"list_customers","parameters":{"code":"$input.code"}},
		{"stepId":"read","operationId":"get_customer","parameters":{"id":"$steps.find.first"},"outputs":{"name":"$response.body#/name"}}]}`)
	w.AddRows("customer", flowRow("p3-reads", "p3-first", "get", "list"), `{"key":"owner-starts","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`)
	w.Activate(ver)
	run := w.Start(fid, two)
	if got := w.Ends(run); got != "completed" || !strings.Contains(ok(w.Steps(run)["read"]), `"Two"`) {
		t.Errorf("the run is %s: %v", got, w.Steps(run))
	}
}

// P4 (cases 2, 17): each runs its body for the records of a list filtered by an edge (vendor_id), and for no other.
func TestProbeP4EachByAnEdge(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	o := w.Person("sam")
	v1, v2 := w.Make(o, "/vendors", `{"code":"V1","name":"A"}`), w.Make(o, "/vendors", `{"code":"V2","name":"B"}`)
	for i, v := range []string{v1, v1, v2} {
		w.Make(o, "/products", fmt.Sprintf(`{"sku":"P%d","name":"p","price":"1.00","vendor_id":%q}`, i, v))
	}
	// the trigger names the resource a run is on ($input is typed by it): no test approves a vendor, so only the start by hand makes a run
	fid, ver := w.Flow("p4-each", `{"trigger":{"type":"vendor.approve"},"steps":[{"stepId":"off","each":{"operationId":"list_products","parameters":{"vendor_id":"$input.id"}},
		"steps":[{"stepId":"deactivate","operationId":"patch_product","parameters":{"id":"$item.id"},"requestBody":{"active":false}}]}]}`)
	// the owner starts the run by hand on a vendor, so reads it: a test actor's admin row (the master gives reads to staff alone)
	w.AddRows("vendor", flowRow("p4-reads", "p4-each", "get"), `{"key":"owner-starts","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`)
	w.AddRows("product", flowRow("p4-writes", "p4-each", "get", "list", "patch"))
	w.Activate(ver)
	run := w.Start(fid, v1)
	if got := w.Ends(run); got != "completed" {
		t.Fatalf("the run is %s: %v", got, w.Steps(run))
	}
	if off, on := w.Count(`SELECT count(*) FROM products WHERE vendor_id = $1 AND NOT active`, v1), w.Count(`SELECT count(*) FROM products WHERE vendor_id = $1 AND active`, v2); off != 2 || on != 1 {
		t.Errorf("the products of V1 off: %d (want 2), of V2 on: %d (want 1)", off, on)
	}
}

// P5 (case 7): an accepted invitation is a record a flow joins to another record by its address. The accept starts a run of a flow on
// invitation.accept whose input holds the address (measured); the join, an each over the customers of $input.email that marks the one it finds.
// Core's kind rule holds (a reference has the kind of the field it is compared with, docs/policy-reference.md,
// kind_mismatch): identity declares its addresses (invitation.email, user.email) as z0.Email, the kind an app's address is, so the
// each's filter on customer.email saves and runs.
func TestProbeP5InvitationJoinsByAddress(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	s, o := w.Person("sam"), w.Owner() // the staff member writes the customers, the owner invites (the world's rows, Person)
	other := w.Make(s, "/customers", `{"code":"H0","name":"Other","email":"other@example.com"}`)
	hire := w.Make(s, "/customers", `{"code":"H1","name":"Hire","email":"hire@example.com"}`)
	fid, ver := w.Flow("p5-hears", `{"trigger":{"type":"invitation.accept"},"steps":[{"stepId":"hold","delay":"1h"}]}`)
	w.AddRows("invitation", flowRow("p5-reads", "p5-hears", "get"))
	w.Activate(ver)
	seen := w.Mail.Seen("hire@example.com", "invite")
	inv := w.Make(o, "/invitations", `{"email":"hire@example.com"}`)
	token := w.Mail.Code(t, "hire@example.com", "invite", seen)
	if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+token+`","client_id":"`+erptest.WebClient+`"}`); c != 204 {
		t.Fatalf("the accept: %d %v", c, out)
	}
	if in, _ := w.Get(o, "/flow_runs/"+w.RunOn(fid, inv))["input"].(map[string]any); in["email"] != "hire@example.com" || in["status"] != "accepted" {
		t.Fatalf("the run's input: %v", in)
	}
	t.Run("join", func(t *testing.T) {
		fid, ver := w.Flow("p5-join", `{"trigger":{"type":"invitation.accept"},"steps":[{"stepId":"find","each":{"operationId":"list_customers","parameters":{"email":"$input.email"}},
			"steps":[{"stepId":"mark","operationId":"patch_customer","parameters":{"id":"$item.id"},"requestBody":{"tier":"gold"}}]}]}`)
		w.AddRows("invitation", flowRow("p5-join-reads", "p5-join", "get"))
		w.AddRows("customer", flowRow("p5-marks", "p5-join", "get", "list", "patch"))
		w.Activate(ver)
		seen := w.Mail.Seen("hire@example.com", "invite")
		inv := w.Make(o, "/invitations", `{"email":"hire@example.com"}`)
		token := w.Mail.Code(t, "hire@example.com", "invite", seen)
		if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+token+`","client_id":"`+erptest.WebClient+`"}`); c != 204 {
			t.Fatalf("the accept: %d %v", c, out)
		}
		if got := w.Ends(w.RunOn(fid, inv)); got != "completed" {
			t.Fatalf("the run is %s", got)
		}
		if h, x := w.Get(s, "/customers/"+hire)["tier"], w.Get(s, "/customers/"+other)["tier"]; h != "gold" || x != "standard" {
			t.Errorf("the hire's customer is %v, the other %v: want gold and standard", h, x)
		}
	})
}

// P6. In the owner's files the master table comes before the ops flow it names.
// The support table comes after the agents flow it names. Both keep the id.
func TestProbeP6TableNamesAnotherModulesFlow(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	for resource, name := range map[string]string{"customer": "ops-order", "ticket": "agents-triage"} {
		fid := w.FlowID(name)
		if n := w.Count(`SELECT count(*) FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id
			WHERE d.resource = $1 AND v."table"::text LIKE '%' || $2 || '%'`, resource, fid); n != 1 {
			t.Errorf("the %s table in force does not name the flow %s", resource, fid)
		}
	}
}

// A fresh ERP keeps only the platform's tables and flow and the staff client.
// Even the owner is refused a customer.
func TestTheERPStartsClosed(t *testing.T) {
	t.Parallel()
	w := erptest.New(t, erptest.Closed())
	var own []string
	for _, r := range app.All {
		own = append(own, z0.ResourceName(r))
	}
	if n := w.Count(`SELECT count(*) FROM decisions WHERE resource = ANY($1)`, own); n != 0 || len(own) < 50 {
		t.Errorf("%d of the %d resources of the app have a table", n, len(own))
	}
	if n := w.Count(`SELECT count(*) FROM flows`); n != 1 {
		t.Errorf("%d flows, want the one of the platform", n)
	}
	if n, web := w.Count(`SELECT count(*) FROM oauth_clients`), w.Count(`SELECT count(*) FROM oauth_clients WHERE client_id = $1`, erptest.WebClient); n != 1 || web != 1 {
		t.Errorf("%d clients, %d of them the staff's: want that one alone", n, web)
	}
	c, out, _ := w.Do(w.Owner(), "POST", "/customers", `{"code":"C-1","name":"One"}`)
	if !erptest.NoRule(c, out, "customer") {
		t.Errorf("the owner makes a customer before anybody chose who may: %d %v", c, out)
	}
}

// The owner's rules and flows (rules/*.json) are in force, each put there by the owner themselves, and none has an idle allow row or a warning of
// the row lint: no row lets a write through after the deciding state (write_after_decided), no step expects an action_refused its target's
// table cannot answer (expect_unreachable). The older warnings (unindexed_read, null_unguarded) are the apps' to weigh, not this test's.
// One row is idle and stands: the first table of session says apart that the module writes the record of a login (identity-writes-session), beside the row that lets
// everybody sign in (issue). It is what keeps the sign-in once an owner narrows that row.
func TestTheOwnersRulesSaveWithNoWarning(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	rows, err := w.Pool.Query(context.Background(), `SELECT name, (SELECT jsonb_agg(x) FROM jsonb_array_elements(CASE jsonb_typeof(warnings::jsonb) WHEN 'array' THEN warnings::jsonb END) x
			WHERE x->>'code' IN ('write_after_decided', 'expect_unreachable', 'row_idle') AND NOT (name = 'table session' AND x->'by' = '["issue"]'))::text
		FROM (SELECT 'table ' || d.name AS name, v.warnings FROM decision_versions v JOIN decisions d ON d.id = v.decision_id
		UNION ALL SELECT 'flow ' || f.name, v.warnings FROM flow_versions v JOIN flows f ON f.id = v.flow_id) s`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		var warns *string
		if err := rows.Scan(&name, &warns); err != nil {
			t.Fatal(err)
		}
		if warns != nil && *warns != "null" {
			t.Errorf("%s saves with %s", name, *warns)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	const inForce = `SELECT count(*) FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id`
	if all, owners := w.Count(inForce), w.Count(inForce+` WHERE v.created_by = $1 AND v.created_kind = 'person'`, w.OwnerID()); all != 89 || owners != 63 {
		t.Errorf("%d tables are in force, %d of them the owner's: want 89 and 63, the 58 of the modules and 5 of identity's with the rows of the ERP", all, owners)
	}
	if n := w.Count(`SELECT count(*) FROM flows f JOIN flow_versions v ON v.id = f.active_version_id WHERE v.created_by = $1 AND v.created_kind = 'person'`, w.OwnerID()); n != 28 {
		t.Errorf("%d flows of the owner are in force, want 28", n)
	}
}

// The way from v0.10.0 in the README gives the owner of an ERP that runs the weekly run word for word, as these tests run it.
func TestTheWayFromV0100GivesTheWeeklyRun(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile("rules/finance.json")
	if err != nil {
		t.Fatal(err)
	}
	type entry struct {
		Name       string
		Definition any
	}
	var entries []entry
	if err := json.Unmarshal(own, &entries); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(entries, func(e entry) bool { return e.Name == "ap-weekly-run" })
	_, after, _ := strings.Cut(string(readme), "```json\n")
	block, _, _ := strings.Cut(after, "```")
	var said any
	if err := json.Unmarshal([]byte(block), &said); err != nil || i < 0 || !reflect.DeepEqual(said, entries[i].Definition) {
		t.Errorf("the README gives another definition of the weekly run: %v\n%s", err, block)
	}
}

// The test lint flags each line of testdata/lint marked "flagged" (five asserts that name no row, and four
// shapes of a success: a case list on the status, http.StatusOK and its kin, an || of
// successes, < 300 and /100 == 2; then the two bounds together and the comparisons the other way round) and no other line there, and nothing in the ERP's own tests, which Main lints before any test of a package runs.
func TestTheLintFlagsAnAssertThatNamesNoRow(t *testing.T) {
	t.Parallel()
	const fixture = "testdata/lint/unnamed_test.go"
	src, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i, l := range strings.Split(string(src), "\n") {
		if strings.HasSuffix(l, "// flagged") {
			want = append(want, fmt.Sprintf("%s:%d", fixture, i+1))
		}
	}
	found, err := erptest.Lint("testdata/lint")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		at := strings.SplitN(f, ":", 3)
		if l := at[0] + ":" + at[1]; !slices.Contains(got, l) {
			got = append(got, l)
		}
	}
	if len(want) < 22 || !slices.Equal(got, want) {
		t.Errorf("the lint flags %v, want %v", got, want)
	}
	if found, err := erptest.Lint("../.."); err != nil || len(found) > 0 {
		t.Errorf("the ERP's tests: %v %v", found, err)
	}
}

// What the README has a team apply is the whole trail: the start says nothing of it, and one write leaves one row, which says who and what.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheTrailIsWhole(t *testing.T) {
	want, err := audit.SQL(app.Audited())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", "./z0/trail")
	cmd.Dir = "../.."
	if got, err := cmd.Output(); err != nil || string(got) != want {
		t.Errorf("go run ./z0/trail prints %d bytes, want the %d of audit.SQL: %v", len(got), len(want), err)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil || !strings.Contains(string(readme), "\ngo run ./z0/trail | psql ") {
		t.Errorf("the README does not apply it: %v", err)
	}
	var log locked
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	w := erptest.New(t)
	if strings.Contains(log.String(), "audit") {
		t.Errorf("the start speaks of the trail: %s", log.String())
	}
	ann := w.Person("ann")
	w.Put("customer", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]}`)
	id := w.Make(ann, "/customers", `{"code":"C-1","name":"Bakery"}`)
	if n := w.Count(`SELECT count(*) FROM audits WHERE resource = 'customer' AND record_id = $1`, id); n != 1 {
		t.Errorf("%d rows of the trail for one write", n)
	}
	if n := w.Count(`SELECT count(*) FROM audits WHERE record_id = $1 AND op = 'create' AND created_by = $2 AND changes ->> 'name' = 'Bakery'`, id, w.UserID("ann")); n != 1 {
		t.Error("the row does not say who made what")
	}
}

// locked is a log that several goroutines write.
type locked struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *locked) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
