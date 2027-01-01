// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

func TestMain(m *testing.M) { erptest.Main(m) }

// bob is the second owner of the browser tests: what one owner changes, the other approves.
const bob = "bob@example.com"

// screensOf gives a world the pages of the app, as main does.
func screensOf(t *testing.T) func(w *erptest.World) z0.Option {
	return func(w *erptest.World) z0.Option {
		screens, err := app.Screens(w.ID)
		if err != nil {
			t.Fatal(err)
		}
		return screens
	}
}

// webApp serves the ERP as main wires it, with the pages, over TLS on https://localhost and on a database of its own, and gives its address: the two owners of Z0_OWNER;
// kim, sam and lee of the staff, who may ask for approvals and vote; quotes and a bill of the department accounting that a rule holds back until somebody else
// approves them; and flows that stop
// (flowsThatStop).
func webApp(t *testing.T) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	base := "https://localhost" + srv.Listener.Addr().String()[strings.LastIndex(srv.Listener.Addr().String(), ":"):]
	w := erptest.New(t, erptest.At(base), erptest.With(screensOf(t)))
	srv.Config.Handler = withLostAnswers(w)
	srv.StartTLS()
	t.Cleanup(srv.Close)

	sam, kim := w.Person("sam"), w.Person("kim")
	w.Person("lee")
	staff := []string{w.UserID("sam"), w.UserID("kim"), w.UserID("lee")}
	ids, _ := json.Marshal(staff)
	row := func(key string, actions string) string {
		return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","in":` + string(ids) + `},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}`
	}
	w.AddRows("approval_request", row("staff-ask", `"create","get","list","cancel"`))
	w.AddRows("approval", row("staff-vote", `"create","get","list"`))

	customer := w.Make(sam, "/customers", `{"code":"C-100","name":"Bến Thành Trading","email":"orders@benthanh.example"}`)
	product := w.Make(sam, "/products", `{"sku":"P-1","name":"Oak table","price":"480.00"}`)
	for discount, subject := range map[int]string{5: "One table", 15: "Two tables for the hall", 25: "Forty tables for the hotel"} {
		quote := w.Make(sam, "/quotes", fmt.Sprintf(`{"customer_id":%q,"subject":%q,"discount_pct":%d}`, customer, subject, discount))
		w.Make(sam, "/quote_lines", fmt.Sprintf(`{"quote_id":%q,"product_id":%q,"qty":2}`, quote, product))
		if c := w.Move(sam, "/quotes/"+quote, "submit", ""); c != 200 {
			t.Fatalf("submit the quote of %d%%: %d", discount, c)
		}
	}
	vendor := w.Make(sam, "/vendors", `{"code":"V-7","name":"Sông Hương Timber"}`)
	if c := w.Move(kim, "/vendors/"+vendor, "approve", ""); c != 200 {
		t.Fatalf("approve the vendor: %d", c)
	}
	bill := w.Make(sam, "/vendor_bills", fmt.Sprintf(`{"vendor_id":%q,"reference":"B-2041","amount":"60000.00","due_at":%q}`, vendor, time.Now().Add(72*time.Hour).UTC().Format(time.RFC3339)))
	w.Make(sam, "/vendor_bill_lines", fmt.Sprintf(`{"vendor_bill_id":%q,"description":"Oak boards","qty":100,"unit_price":"600.00"}`, bill))

	// the bills are for the department accounting, and whoever is in it reads their own membership alone
	w.Department("accounting", []string{"vendor_bill"}, append(staff, w.OwnerID())...)

	flowsThatStop(w, customer, product)

	// the last: from here on a rule and a flow are put in force only with the approval of the other owner
	needsASecondOwner(t, w, "flow")
	needsASecondOwner(t, w, "decision")

	for _, email := range []string{erptest.OwnerMail, bob} { // the deploy made them with no password: each chooses one, as on the page of a forgotten password (which ends every sign-in of before)
		seen := w.Mail.Seen(email, "reset")
		_, asked, _ := w.Do("", "POST", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email))
		if c, out, _ := w.Do("", "POST", "/auth/otp/verify", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":%q}`, asked["challenge"], email, w.Mail.Code(t, email, "reset", seen), erptest.Password)); c != 200 {
			t.Fatalf("the password of %s: %d %v", email, c, out)
		}
	}

	// every browser of the tests has one address, which the throttle of the sign-in counts
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_, _ = w.Pool.Exec(ctx, `DELETE FROM attempt`)
			}
		}
	}()
	t.Cleanup(func() { stop(); <-done })
	return base
}

// flowsThatStop makes the flows of the ERP stop where the browser tests want one: ops-quote approves no quote of a customer who has no address (staff mend
// that), nor of the one customer whom a rule holds back (an owner mends that), and ops-order takes no payment. The owner is one of the staff, for whoever
// gets a run going again has to see what it is about; and eve shops for the first customer.
func flowsThatStop(w *erptest.World, customer, product string) {
	w.T.Helper()
	sam, eve := w.Person("sam"), w.Customer("eve")
	w.Make(w.Owner(), "/staff_members", fmt.Sprintf(`{"user_id":%q}`, w.OwnerID()))
	held := w.Make(sam, "/customers", `{"code":"C-300","name":"Sài Gòn Lights","email":"buy@saigonlights.example"}`)
	_, quotes := decision(w, "quote")
	quotes["inputs"] = append(quotes["inputs"].([]any), json.RawMessage(`{"name":"no_address","value":{"count":{"resource":"customer","where":{"all":[{"field":"id","eq":{"ref":"$record.customer_id"}},{"field":"email","eq":null}]}}}}`))
	b, _ := json.Marshal(quotes)
	w.Put("quote", string(b))
	stops := func(key, more string) string {
		return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$request.token","eq":"run"},` + more + `]},"then":{"effect":"deny"}}`
	}
	w.AddRows("quote", stops("customer-has-no-address", `{"field":"$input.no_address","gte":1}`), stops("new-customers-wait", `{"field":"customer_id","eq":"`+held+`"}`))
	w.AddRows("payment_intent", `{"key":"payments-are-closed","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.token","eq":"run"}]},"then":{"effect":"deny"}}`)

	w.Make(sam, "/stock_levels", fmt.Sprintf(`{"product_id":%q,"reorder_point":0,"reorder_qty":1}`, product))
	w.Make(sam, "/stock_moves", fmt.Sprintf(`{"product_id":%q,"qty":1000}`, product))
	w.Make(sam, "/shop_accounts", fmt.Sprintf(`{"shopper":%q,"customer_id":%q}`, w.UserID("eve"), customer))
	order := w.Make(eve, "/sales_orders", fmt.Sprintf(`{"customer_id":%q}`, customer))
	w.Make(eve, "/sales_order_lines", fmt.Sprintf(`{"sales_order_id":%q,"product_id":%q,"qty":2}`, order, product))
	if c := w.Move(eve, "/sales_orders/"+order, "place", ""); c != 200 {
		w.T.Fatalf("place the order: %d", c)
	}
}

// withLostAnswers is the app, and for the browser tests one address beside it that makes the answer of a step lost, which no request of theirs can: POST
// /test/lost/<run> leaves the step that the run stopped at as one that was sent and never answered, a day ago, or now with ?now=1.
func withLostAnswers(w *erptest.World) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", w.App)
	mux.HandleFunc("POST /test/lost/{run}", func(rw http.ResponseWriter, r *http.Request) {
		ago := "1 day"
		if r.URL.Query().Has("now") {
			ago = "0"
		}
		for _, q := range []string{
			`UPDATE flow_steps s SET status = 'failed', outcome = '{"no":{"code":"outcome_unknown"}}', sends = 1, sent_at = now() - $2::interval, last_sent_at = now() - $2::interval, version = s.version + 1
			 FROM flow_runs r WHERE r.id = $1 AND s.flow_run_id = r.id AND s.node = r.node`,
			`UPDATE flow_runs SET incident_code = 'outcome_unknown', created_at = now() - $2::interval, version = version + 1 WHERE id = $1`,
		} {
			if tag, err := w.Pool.Exec(r.Context(), q, r.PathValue("run"), ago); err != nil || tag.RowsAffected() != 1 {
				http.Error(rw, fmt.Sprint(tag, err), http.StatusInternalServerError)
				return
			}
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// needsASecondOwner puts a rule of core in force that lets nobody put a version in force without the approval of somebody else.
func needsASecondOwner(t *testing.T, w *erptest.World, resource string) {
	t.Helper()
	rule, table := decision(w, resource)
	inputs, _ := table["inputs"].([]any) // beside the ones core's rows read
	table["inputs"] = append(inputs, json.RawMessage(`{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}`))
	table["rows"] = append(table["rows"].([]any), json.RawMessage(`{"key":"needs-a-second-owner","when":{"all":[{"field":"$request.action","eq":"activate"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`))
	b, _ := json.Marshal(map[string]any{"decision_id": rule, "table": table, "reason": "A version is put in force by two owners"})
	v := w.Make(w.Owner(), "/decision_versions", string(b))
	if c := w.Move(w.Owner(), "/decisions/"+rule, "activate", `{"active_version_id":"`+v+`"}`); c != 200 {
		t.Fatalf("the rule of %s: %d", resource, c)
	}
}

// decision is the rule of a resource and its table in force.
func decision(w *erptest.World, resource string) (id string, table map[string]any) {
	d := w.Items(w.Owner(), "/decisions?resource="+resource)[0]
	id, _ = d["id"].(string)
	version, _ := d["active_version_id"].(string)
	table, _ = w.Get(w.Owner(), "/decision_versions/"+version)["table"].(map[string]any)
	return id, table
}

// TestTheRulesInABrowser reads, changes and approves the rules and the flows of the ERP, gets its stopped runs going again and changes its settings with a browser
// (contrib/ui/web/e2e/rules.spec.ts and flows.spec.ts, Playwright): `bin/check
// --web-e2e` sets Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser: Chromium, or WebKit with Z0_WEB_BROWSER=webkit.
// Z0_UI_PICTURES=<folder> takes the pictures of the screens into that folder instead. Z0_WEB_SERVE=1 serves the app for a person to look at, until it is
// stopped: the owners are owner@example.com and bob@example.com, the staff sam, kim and lee, and the password of each is erptest.Password.
//
//testhygiene:serial t.Setenv: the owners are read from the environment
func TestTheRulesInABrowser(t *testing.T) {
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	t.Setenv("Z0_OWNER", erptest.OwnerMail+","+bob)     //testhygiene:ok the start reads the owners from the environment by design
	t.Setenv("Z0_SETTINGS", `{"z0.flow.each_max":500}`) //testhygiene:ok as the deployment that pins a setting: a page that cannot change it says why
	base := webApp(t)
	if os.Getenv("Z0_WEB_SERVE") != "" {
		fmt.Fprintln(os.Stderr, "serving", base+"/app")
		select {}
	}
	project := []string{"--project=rules"}
	switch {
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		project = []string{"--project=rules-webkit"}
	case os.Getenv("Z0_UI_PICTURES") != "":
		project = []string{"--project=rules-pictures"}
	}
	args := append([]string{"exec", "playwright", "test"}, project...)
	if only := os.Getenv("Z0_WEB_E2E"); only != "1" { // a part of the title of the tests to run, for the one who writes them
		args = append(args, "--grep", only)
	}
	cmd := exec.CommandContext(t.Context(), "pnpm", args...)
	cmd.Dir = "../../contrib/ui/web" // the browser tests of the web package
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+base)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser tests: %v", err)
	}
}

// TestWhatIsOfferedForALineIsSaved: whatever the page offers for a line of a rule is taken by the save, for each resource of the ERP
// (contrib/ui/web/e2e/offered.test.ts and counted.test.ts, vitest). It needs no browser, but the packages of web, so `bin/check --web-e2e` runs it.
func TestWhatIsOfferedForALineIsSaved(t *testing.T) {
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("it needs the packages of web: it runs under bin/check --web-e2e")
	}
	t.Parallel()
	w := erptest.New(t)
	srv := httptest.NewServer(w.App)
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "pnpm", "exec", "vitest", "run", "--no-file-parallelism", "e2e/offered.test.ts", "e2e/counted.test.ts")
	cmd.Dir = "../../contrib/ui/web"
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+srv.URL, "Z0_E2E_TOKEN="+w.Owner())
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// TestWhatTheCatalogueListsIsSaved: for every resource of the ERP and of its sign-in, each name that `view=rule` lists, in each of its places, is read by a line that a
// save takes, for an action that is not among those it says cannot; and each action that it lists can be tried, on a record that is made up.
func TestWhatTheCatalogueListsIsSaved(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	places := map[string]string{"bare": "", "old": "$old.", "new": "$new."}
	decisions := map[any]any{}
	for _, d := range w.Items(w.Owner(), "/decisions?limit=200") {
		decisions[d["resource"]] = d["id"]
	}
	list := func(v any) (out []string) {
		for _, one := range v.([]any) {
			out = append(out, one.(string))
		}
		return out
	}
	seen := 0
	for _, r := range w.Get(w.Owner(), "/catalogue.json?view=compact")["resources"].([]any) {
		resource, _ := r.(map[string]any)["name"].(string)
		if r.(map[string]any)["rule"] == nil {
			continue
		}
		names := w.Get(w.Owner(), "/catalogue.json?view=rule&resource="+resource)["names"].([]any)
		var actions []string
		for _, n := range names {
			if n := n.(map[string]any); n["name"] == "$request.action" {
				actions = list(n["enum"])
			}
		}
		var rows []string
		for _, n := range names {
			n := n.(map[string]any)
			at := []string{"bare"}
			if n["places"] != nil {
				at = list(n["places"])
			}
			for _, place := range at {
				var no []string
				if refused, _ := n["refused"].(map[string]any); refused[place] != nil {
					no = list(refused[place])
				}
				i := slices.IndexFunc(actions, func(a string) bool { return !slices.Contains(no, a) })
				if i < 0 {
					t.Errorf("%s: %s is listed %s and no action reads it", resource, n["name"], place)
					continue
				}
				rows = append(rows, fmt.Sprintf(`{"key":"row-%d","when":{"all":[{"field":"$request.action","eq":%q},{"field":%q,"eq":null}]},"then":{"effect":"allow"}}`, len(rows), actions[i], places[place]+n["name"].(string)))
			}
		}
		id := decisions[resource]
		if id == nil {
			id = w.Make(w.Owner(), "/decisions", fmt.Sprintf(`{"name":"rule-of-%s","resource":%q}`, resource, resource))
		}
		for _, action := range actions {
			if action == "list" {
				continue
			}
			ask := fmt.Sprintf(`{"action":%q,"record":{},"table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"all","then":{"effect":"allow"}}]}`, action)
			if action == "create" {
				ask = strings.Replace(ask, `"record":{},`, "", 1)
			}
			code, out, _ := w.Do(w.Owner(), "POST", fmt.Sprintf("/decisions/%s/evaluate", id), ask+"}")
			if code == http.StatusBadRequest { // it takes a body
				code, out, _ = w.Do(w.Owner(), "POST", fmt.Sprintf("/decisions/%s/evaluate", id), ask+`,"new":{}}`)
			}
			if code != http.StatusOK && code != http.StatusBadRequest { // (a body without what a record has to have is still no fault of the service)
				t.Errorf("a trial of %s of %s: %d %v", action, resource, code, out)
			}
		}
		for some := range slices.Chunk(rows, 30) {
			body := fmt.Sprintf(`{"dry_run":true,"operations":[{"resource":"decision_versions","op":"create","body":{"decision_id":%q,"table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[%s]}}}]}`, id, strings.Join(some, ","))
			if code, out, _ := w.Do(w.Owner(), "POST", "/batch", body); code != http.StatusOK {
				t.Errorf("%s: %d %v", resource, code, out["errors"])
			}
			seen += len(some)
		}
	}
	if seen < 1000 {
		t.Errorf("only %d names were asked for", seen)
	}
}

// The pages are in front of the ERP: with no session the app leads to the sign-in.
func TestTheERPOpensItsScreens(t *testing.T) {
	t.Parallel()
	w := erptest.New(t, erptest.With(screensOf(t)))
	c, _, h := w.Do("", "GET", "/app", "", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")
	if c != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/login?") {
		t.Errorf("GET /app with no session: %d to %q, want the sign-in", c, h.Get("Location"))
	}
}
