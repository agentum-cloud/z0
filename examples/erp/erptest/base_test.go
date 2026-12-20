// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package erptest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// The base of the ERP acceptance build (the hub's docs/epics/18.23-plan.md, B): the three kinds of token, and the probes P1 to P6, each a test
// of an unknown the cases rest on. A probe that finds a core gap is skipped with the gap's reason.

func TestMain(m *testing.M) { erptest.Main(m) }

// flowRow lets the flow of the name make the actions on a resource.
func flowRow(key, flow string, actions ...string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","eq":{"flow":"` + flow + `"}},{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

// actorRow lets the actor id make the actions on a resource.
func actorRow(key, id string, actions ...string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","eq":"` + id + `"},{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

// ok is the outcome a completed step row kept (its answer, the outputs among it).
func ok(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	b, _ := json.Marshal(o["ok"])
	return string(b)
}

// TestBaseTokens: a person's login, an agent's consent (the code grant of erp-assistant) and a standing agent (client_credentials of a machine
// client) are three principals the rows tell apart by $request.kind, $actor.via and $request.token, and a write records the actor, the kind and
// the via of each. A table of customer has one create row for each, on its own code: each token creates its own and none of the other two.
func TestBaseTokens(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	ann, bot := w.UserID("ann"), w.UserID("erpbot")
	toks := map[string]string{
		"person":   w.Person("ann"),
		"consent":  w.Consent("ann", "customers:create customers:read"),
		"standing": w.Standing("erpbot", "customers:create customers:read"),
	}
	for name, want := range map[string]struct {
		actor, via, token string
		kind              z0.Kind
	}{
		"person":   {ann, "", "access", z0.KindPerson},
		"consent":  {ann, erptest.AssistantClient, "access", z0.KindAgent},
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
		`{"key":"consent","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"code","eq":"by-consent"},{"field":"$request.kind","eq":"agent"},{"field":"$request.token","eq":"access"},{"field":"$actor.via","has":"` + erptest.AssistantClient + `"}]},"then":{"effect":"allow"}}`,
		`{"key":"standing","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"code","eq":"by-standing"},{"field":"$request.kind","eq":"agent"},{"field":"$request.token","eq":"access"},` + direct + `]},"then":{"effect":"allow"}}`,
	}
	w.Put("customer", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+strings.Join(rows, ",")+`]}`)
	for _, tok := range []string{"person", "consent", "standing"} {
		for _, code := range []string{"person", "consent", "standing"} {
			got, out, _ := w.Do(toks[tok], "POST", "/customers", `{"code":"by-`+code+`","name":"`+tok+`"}`)
			if want := map[bool]int{true: 201, false: 403}[tok == code]; got != want {
				t.Errorf("the %s token creates by-%s: %d %v, want %d", tok, code, got, out, want)
			}
		}
	}
	for code, want := range map[string][3]string{"by-person": {ann, "person", ""}, "by-consent": {ann, "agent", erptest.AssistantClient}, "by-standing": {bot, "agent", ""}} {
		if n := w.Count(`SELECT count(*) FROM customers WHERE code = $1 AND created_by = $2 AND created_kind = $3 AND coalesce(created_via, '') = $4`, code, want[0], want[1], want[2]); n != 1 {
			t.Errorf("%s does not record actor %s, kind %s, via %q", code, want[0], want[1], want[2])
		}
	}
}

// P1 (cases 7, 14, 15): a seed flow that reads $old and $new of email_verified_at starts one run when identity proves an address (the module's
// own confirmed fact, a write with no actor): none for a sign-up that is not proved, and none for a later proof of an address that was verified
// already (a password reset). The trigger names the action, user.proof: a flow on user.patch hears none of the proofs (measured), though the
// event's Op is patch (docs/identity.md, "Events of the user").
func TestProbeP1VerifiedAddressStartsOneRun(t *testing.T) {
	t.Parallel()
	w := erptest.New(t, erptest.Seed([]byte(`[{"name":"p1-verified","definition":{"trigger":{"type":"user.proof","criteria":{"all":[
		{"field":"$old.email_verified_at","eq":null},{"field":"$new.email_verified_at","ne":null}]}},"steps":[{"stepId":"hold","delay":"1h"}]}}]`)))
	w.AddRows("user", flowRow("p1-reads", "p1-verified", "get"))
	fid := w.FlowID("p1-verified")
	if f := w.Get(w.Owner(), "/flows/"+fid); f["active_version_id"] == nil {
		t.Fatalf("the seed flow is not in force: %v", f)
	}
	w.Person("ann")
	ann := w.UserID("ann")
	w.RunOn(fid, ann)
	// bob signs up and proves nothing; ann resets her password, which proves her address again
	if c, out, _ := w.Do("", "POST", "/auth/signup", `{"email":"bob@example.com","password":"`+erptest.Password+`","client_id":"`+erptest.WebClient+`"}`); c != 202 {
		t.Fatalf("bob's sign-up: %d %v", c, out)
	}
	c, out, _ := w.Do("", "POST", "/auth/otp", `{"email":"ann@example.com","purpose":"reset"}`)
	if c != 202 {
		t.Fatalf("ann asks a reset: %d %v", c, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":"ann@example.com","purpose":"reset","code":%q,"password":"another horse battery staple"}`, out["challenge"], w.Mail.Code(t, "ann@example.com", "reset"))
	if c, out, _ := w.Do("", "POST", "/auth/otp/verify", body); c != 200 {
		t.Fatalf("ann's reset: %d %v", c, out)
	}
	w.Person("cy") // a third proof: its run is the mark that the writes before it were delivered
	w.RunOn(fid, w.UserID("cy"))
	time.Sleep(300 * time.Millisecond)
	if n := w.Count(`SELECT count(*) FROM flow_runs WHERE flow_id = $1 AND record_id = $2`, fid, ann); n != 1 {
		t.Errorf("ann's proof and reset started %d runs, want 1", n)
	}
	if n := w.Count(`SELECT count(*) FROM flow_runs r JOIN users u ON u.id::text = r.record_id WHERE r.flow_id = $1 AND u.email = 'bob@example.com'`, fid); n != 0 {
		t.Errorf("bob's sign-up that proved nothing started %d runs", n)
	}
}

// P2 (case 8): a flow step calls disable on a user under an app row that names the flow; the person's token is refused from then on.
func TestProbeP2FlowDisablesAUser(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	vic := w.Person("vic")
	// the trigger names the resource a run is on: no test enables a user, so only the start by hand makes a run
	fid, ver := w.Flow("p2-disable", `{"trigger":{"type":"user.enable"},"steps":[{"stepId":"off","operationId":"disable_user","parameters":{"id":"$input.id"}}]}`)
	w.AddRows("user", actorRow("owner-reads", w.OwnerID(), "get"), flowRow("p2-disables", "p2-disable", "get", "disable"))
	w.Activate(ver)
	run := w.Start(fid, w.UserID("vic"))
	if got := w.Ends(run); got != "done" {
		t.Fatalf("the run is %s: %v", got, w.Steps(run))
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE id = $1 AND disabled_at IS NOT NULL`, w.UserID("vic")); n != 1 {
		t.Errorf("the user is not disabled")
	}
	if c, _, _ := w.Do(vic, "GET", "/customers", ""); c != 401 {
		t.Errorf("the disabled person's token reads: %d", c)
	}
}

// P3 (cases 6, 15): a step keeps $response.body#/items/0/id of a list call, and the next step reads it.
//
// GAP: the save refuses a call step of a list operation (422 not_supported "a step calls no list, upload or download", at
// /definition/steps/0/operationId), so a flow cannot take the first record of a list; and a flow with no trigger cannot read $input (the save
// answers unknown_path "id is not an input"), so its trigger names the resource it is started on. The one way over a list is each (P4, P5),
// which runs its body for every record and has no first.
func TestProbeP3OutputOfAList(t *testing.T) {
	t.Skip("core gap: a flow call step cannot call a list operation (422 not_supported at the save); each is the only way over a list, and it has no first item")
	t.Parallel()
	w := erptest.New(t)
	o := w.Owner()
	w.Make(o, "/customers", `{"code":"C1","name":"One"}`)
	two := w.Make(o, "/customers", `{"code":"C2","name":"Two"}`)
	fid, ver := w.Flow("p3-first", `{"trigger":{"type":"customer.patch","fields":["tier"]},"steps":[
		{"stepId":"find","operationId":"list_customers","parameters":{"code":"$input.code"},"outputs":{"first":"$response.body#/items/0/id"}},
		{"stepId":"read","operationId":"get_customer","parameters":{"id":"$steps.find.first"},"outputs":{"name":"$response.body#/name"}}]}`)
	w.AddRows("customer", flowRow("p3-reads", "p3-first", "get", "list"))
	w.Activate(ver)
	run := w.Start(fid, two)
	if got := w.Ends(run); got != "done" || !strings.Contains(ok(w.Steps(run)["read"]), `"Two"`) {
		t.Errorf("the run is %s: %v", got, w.Steps(run))
	}
}

// P4 (cases 2, 17): each runs its body for the records of a list filtered by an edge (vendor_id), and for no other.
func TestProbeP4EachByAnEdge(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	o := w.Owner()
	v1, v2 := w.Make(o, "/vendors", `{"code":"V1","name":"A"}`), w.Make(o, "/vendors", `{"code":"V2","name":"B"}`)
	for i, v := range []string{v1, v1, v2} {
		w.Make(o, "/products", fmt.Sprintf(`{"sku":"P%d","name":"p","price":"1.00","vendor_id":%q}`, i, v))
	}
	// the trigger names the resource a run is on ($input is typed by it): no test approves a vendor, so only the start by hand makes a run
	fid, ver := w.Flow("p4-each", `{"trigger":{"type":"vendor.approve"},"steps":[{"stepId":"off","each":{"operationId":"list_products","parameters":{"vendor_id":"$input.id"}},
		"steps":[{"stepId":"deactivate","operationId":"patch_product","parameters":{"id":"$item.id"},"requestBody":{"active":false}}]}]}`)
	w.AddRows("vendor", flowRow("p4-reads", "p4-each", "get"))
	w.AddRows("product", flowRow("p4-writes", "p4-each", "get", "list", "patch"))
	w.Activate(ver)
	run := w.Start(fid, v1)
	if got := w.Ends(run); got != "done" {
		t.Fatalf("the run is %s: %v", got, w.Steps(run))
	}
	if off, on := w.Count(`SELECT count(*) FROM products WHERE vendor_id = $1 AND NOT active`, v1), w.Count(`SELECT count(*) FROM products WHERE vendor_id = $1 AND active`, v2); off != 2 || on != 1 {
		t.Errorf("the products of V1 off: %d (want 2), of V2 on: %d (want 1)", off, on)
	}
}

// P5 (case 7): an accepted invitation is a record a flow joins to another record by its address. The accept starts a run of a flow on
// invitation.accept whose input holds the address (measured); the join, an each over the customers of $input.email that marks the one it finds
// (a call step cannot list, P3), is refused at the save.
//
// GAP: identity's addresses (invitation.email, user.email) are String fields and an app's address is a z0.Email field, and a flow value has no
// cast: the each's filter is 422 kind_mismatch ("email" is a string and "email" a email). An app that joins by address declares its own address
// as a String (MaxLen 254), the kind identity uses.
func TestProbeP5InvitationJoinsByAddress(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	o := w.Owner()
	other := w.Make(o, "/customers", `{"code":"H0","name":"Other","email":"other@example.com"}`)
	hire := w.Make(o, "/customers", `{"code":"H1","name":"Hire","email":"hire@example.com"}`)
	fid, ver := w.Flow("p5-hears", `{"trigger":{"type":"invitation.accept"},"steps":[{"stepId":"hold","delay":"1h"}]}`)
	w.AddRows("invitation", actorRow("owner-invites", w.OwnerID(), "create", "get", "list"), flowRow("p5-reads", "p5-hears", "get"))
	w.Activate(ver)
	inv := w.Make(o, "/invitations", `{"email":"hire@example.com"}`)
	token := w.Mail.Code(t, "hire@example.com", "invite")
	if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+token+`","client_id":"`+erptest.WebClient+`"}`); c != 204 {
		t.Fatalf("the accept: %d %v", c, out)
	}
	if in, _ := w.Get(o, "/flow_runs/"+w.RunOn(fid, inv))["input"].(map[string]any); in["email"] != "hire@example.com" || in["state"] != "accepted" {
		t.Fatalf("the run's input: %v", in)
	}
	t.Run("join", func(t *testing.T) {
		t.Skip("core gap: invitation.email is a String and customer.email a z0.Email; a flow value has no cast, so the each's filter is 422 kind_mismatch")
		fid, ver := w.Flow("p5-join", `{"trigger":{"type":"invitation.accept"},"steps":[{"stepId":"find","each":{"operationId":"list_customers","parameters":{"email":"$input.email"}},
			"steps":[{"stepId":"mark","operationId":"patch_customer","parameters":{"id":"$item.id"},"requestBody":{"tier":"gold"}}]}]}`)
		w.AddRows("invitation", flowRow("p5-join-reads", "p5-join", "get"))
		w.AddRows("customer", flowRow("p5-marks", "p5-join", "get", "list", "patch"))
		w.Activate(ver)
		inv := w.Make(o, "/invitations", `{"email":"hire@example.com"}`)
		token := w.Mail.Code(t, "hire@example.com", "invite")
		if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+token+`","client_id":"`+erptest.WebClient+`"}`); c != 204 {
			t.Fatalf("the accept: %d %v", c, out)
		}
		if got := w.Ends(w.RunOn(fid, inv)); got != "done" {
			t.Fatalf("the run is %s", got)
		}
		if h, x := w.Get(o, "/customers/"+hire)["tier"], w.Get(o, "/customers/"+other)["tier"]; h != "gold" || x != "standard" {
			t.Errorf("the hire's customer is %v, the other %v: want gold and standard", h, x)
		}
	})
}

// seedDocs are the app's seed documents as the generator reads them (z0/app/**/seed/*.json, in path order).
func seedDocs(t *testing.T) (names []string, docs [][]byte) {
	t.Helper()
	for _, pat := range []string{"../z0/app/*/seed/*.json", "../z0/app/seed/*.json"} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, m...)
	}
	slices.Sort(names)
	for _, n := range names {
		b, err := os.ReadFile(n) // #nosec G304 -- the app's own seed files
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, b)
	}
	return names, docs
}

// P6 (N3): a seed table of one module names a seed flow of another module's document, which the start binds to the flow's id, whether the
// flow's document comes after the table's or before it.
func TestProbeP6SeedTableNamesAnotherModulesFlow(t *testing.T) {
	t.Parallel()
	flow := []byte(`[{"name":"p6-flow","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}]`)
	names, docs := seedDocs(t)
	i := slices.IndexFunc(names, func(n string) bool { return strings.HasSuffix(n, "master/seed/master.json") })
	if i < 0 {
		t.Fatalf("no master seed in %v", names)
	}
	var entries []map[string]any
	if err := json.Unmarshal(docs[i], &entries); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e["resource"] == "customer" {
			var row any
			_ = json.Unmarshal([]byte(flowRow("p6", "p6-flow", "get", "list")), &row)
			tb := e["table"].(map[string]any)
			tb["rows"] = append(tb["rows"].([]any), row)
		}
	}
	docs[i], _ = json.Marshal(entries)
	for name, order := range map[string][][]byte{"after": append(slices.Clone(docs), flow), "before": append([][]byte{flow}, docs...)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := erptest.New(t, erptest.Seeds(order...))
			fid := w.FlowID("p6-flow")
			if n := w.Count(`SELECT count(*) FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.resource = 'customer' AND v."table"::text LIKE '%' || $1 || '%'`, fid); n != 1 {
				t.Errorf("the customer table in force does not name the flow %s", fid)
			}
		})
	}
}
