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
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/erptest"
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
// kim, sam and lee of the staff, who may ask for approvals and vote; and quotes and a bill that a rule holds back until somebody else approves them.
func webApp(t *testing.T) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	base := "https://localhost" + srv.Listener.Addr().String()[strings.LastIndex(srv.Listener.Addr().String(), ":"):]
	w := erptest.New(t, erptest.At(base), erptest.With(screensOf(t)))
	srv.Config.Handler = w.App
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

	// the last: from here on a rule is put in force only with the approval of the other owner
	rule, table := decision(w, "decision")
	table["inputs"] = append(table["inputs"].([]any), json.RawMessage(`{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}`)) // beside the ones core's rows read
	table["rows"] = append(table["rows"].([]any), json.RawMessage(`{"key":"needs-a-second-owner","when":{"all":[{"field":"$request.action","eq":"activate"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`))
	b, _ := json.Marshal(map[string]any{"decision_id": rule, "table": table, "reason": "A rule is put in force by two owners"})
	v := w.Make(w.Owner(), "/decision_versions", string(b))
	if c := w.Move(w.Owner(), "/decisions/"+rule, "activate", `{"active_version_id":"`+v+`"}`); c != 200 {
		t.Fatalf("the rule of the rules: %d", c)
	}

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

// decision is the rule of a resource and its table in force.
func decision(w *erptest.World, resource string) (id string, table map[string]any) {
	d := w.Items(w.Owner(), "/decisions?resource="+resource)[0]
	id, _ = d["id"].(string)
	version, _ := d["active_version_id"].(string)
	table, _ = w.Get(w.Owner(), "/decision_versions/"+version)["table"].(map[string]any)
	return id, table
}

// TestTheRulesInABrowser reads, changes and approves the rules of the ERP with a browser (contrib/ui/web/e2e/rules.spec.ts, Playwright): `bin/check
// --web-e2e` sets Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser: Chromium, or WebKit with Z0_WEB_BROWSER=webkit.
// Z0_UI_PICTURES=<folder> takes the pictures of the screens into that folder instead. Z0_WEB_SERVE=1 serves the app for a person to look at, until it is
// stopped: the owners are owner@example.com and bob@example.com, the staff sam, kim and lee, and the password of each is erptest.Password.
//
//testhygiene:serial t.Setenv: the owners are read from the environment
func TestTheRulesInABrowser(t *testing.T) {
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	t.Setenv("Z0_OWNER", erptest.OwnerMail+","+bob) //testhygiene:ok the start reads the owners from the environment by design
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

// The pages are in front of the ERP: with no session the app leads to the sign-in.
func TestTheERPOpensItsScreens(t *testing.T) {
	t.Parallel()
	w := erptest.New(t, erptest.With(screensOf(t)))
	c, _, h := w.Do("", "GET", "/app", "", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")
	if c != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/login?") {
		t.Errorf("GET /app with no session: %d to %q, want the sign-in", c, h.Get("Location"))
	}
}
