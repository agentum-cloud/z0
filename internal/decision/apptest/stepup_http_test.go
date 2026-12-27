// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// stepUpVerify is verify, and four tokens of ann: pwd a password login an hour old, mfa a fresh login with a second factor, key a key
// (amr NULL) and cc a client_credentials token (amr empty).
func stepUpVerify(ctx context.Context, tok string) (z0.Principal, error) {
	now := time.Now()
	claims, ok := map[string]map[string]any{
		"pwd": claimsOf(now.Add(-time.Hour), "pwd"),
		"mfa": claimsOf(now, "pwd", "otp", "mfa"),
		"key": {"token_kind": "key"},
		"cc":  {"token_kind": "access", "amr": []string{}},
	}[tok]
	if !ok {
		return verify(ctx, tok)
	}
	return z0.Principal{Actor: "ann", Kind: z0.KindPerson, Scopes: allScopes, Audience: []string{aud}, Claims: claims}, nil
}

// stepUpApp is the app of refunds under the real judge over store, seeded for the owner ann; the decision of refunds made.
type stepUpApp struct {
	decisionsAPI
	refunds string
}

func newStepUp(t *testing.T) stepUpApp {
	t.Helper()
	t.Setenv("Z0_OWNER", worldOwner) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	opts = append(opts, z0.WithAuth(aud, stepUpVerify, "https://idp.test"))
	_, pool := emptyPG(t, "testdata/schema_decisions.sql")
	opts = append(opts, z0.WithPool(pool))
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	a := stepUpApp{decisionsAPI: decisionsAPI{t, ts.URL}}
	a.refunds = a.decision("refunds-access", "refund")
	return a
}

// rules puts in force a table of refunds of rows.
func (a stepUpApp) rules(rows ...string) {
	a.t.Helper()
	v := a.want(201, "POST", "/decision_versions", versionOf(a.refunds, permTable("", strings.Join(rows, ","))))["id"].(string)
	a.activate(200, "/decision_versions/"+v)
}

// challenged demands the 401 of a step-up for tok, with the row, and the challenge header that asks for acr ("" none) and max_age.
func (a stepUpApp) challenged(tok, method, path, body, row, acr, maxAge string) {
	a.t.Helper()
	hdr := []string{}
	if method == "PATCH" {
		_, _, h := send(a.t, "mfa", "GET", a.url+path, "")
		hdr = []string{"If-Match", h.Get("ETag")}
	}
	code, got, h := send(a.t, tok, method, a.url+path, body, hdr...)
	ch := h.Get("WWW-Authenticate")
	if code != 401 || !strings.Contains(got, `"code":"insufficient_user_authentication"`) || !strings.Contains(got, `"decision":"refunds-access"`) ||
		!strings.Contains(got, `"row":"`+row+`"`) || !strings.HasPrefix(ch, `Bearer error="insufficient_user_authentication"`) ||
		strings.Contains(ch, "acr_values") != (acr != "") || !strings.Contains(ch, acr) || strings.Contains(ch, "max_age") != (maxAge != "") ||
		maxAge != "" && !strings.Contains(ch, `max_age="`+maxAge+`"`) {
		a.t.Fatalf("%s %s %s: want the challenge of row %s (acr %q, max_age %q), got %d %s %s", tok, method, path, row, acr, maxAge, code, ch, got)
	}
}

// plain demands a 403 with code and no challenge.
func (a stepUpApp) plain(tok, method, path, code string) {
	a.t.Helper()
	status, got, h := send(a.t, tok, method, a.url+path, "")
	if status != 403 || !strings.Contains(got, `"code":"`+code+`"`) || strings.Contains(h.Get("WWW-Authenticate"), "insufficient_user_authentication") {
		a.t.Fatalf("%s %s %s: want a plain 403 %s, got %d %s %s", tok, method, path, code, status, h.Get("WWW-Authenticate"), got)
	}
}

const mfaACR = "http://schemas.openid.net/pape/policies/2007/06/multi-factor"

var (
	everyAction = row("all", "allow", actionIn(crud))
	needMFA     = row("mfa", "deny", `{"field":"$request.amr","lacks":"mfa"}`)
	fresh       = row("fresh", "allow", `{"field":"$request.auth_age","lte":300}`)
)

// The laws of Z0laws StepUp over HTTP on PostgreSQL, for a row on the request alone: challenge_iff_lift (a refusal the
// stronger login lifts is the 401 that asks for it, one that nothing lifts the 403), challenge_lifts (the login asked is let in),
// reask_pure (the challenged write stores nothing) and no_amr_no_challenge (a key, a client_credentials token, an undetermined row).
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestStepUpARowOnTheRequestChallengesListGetAndWrites(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			a := newStepUp(t)
			a.rules(everyAction)
			id := a.want(201, "POST", "/refunds", `{"amount":50}`)["id"].(string)

			a.rules(needMFA, everyAction)
			for _, p := range []string{"/refunds", "/refunds/" + id} {
				a.challenged("pwd", "GET", p, "", "mfa", mfaACR, "")
				a.by("mfa", 200, "GET", p, "")
			}
			a.challenged("pwd", "POST", "/refunds", `{"amount":7}`, "mfa", mfaACR, "")
			if n := len(a.by("mfa", 200, "GET", "/refunds", "")["items"].([]any)); n != 1 {
				t.Fatalf("the challenged create stored a record: %d", n)
			}
			a.by("mfa", 201, "POST", "/refunds", `{"amount":7}`)
			a.plain("cc", "GET", "/refunds", "forbidden")     // amr empty: the deny row fires, no login to step up
			a.plain("key", "GET", "/refunds", "undetermined") // amr NULL: the deny row is undetermined, never a challenge

			a.rules(fresh)
			a.challenged("pwd", "GET", "/refunds", "", "default", "", "0")
			a.by("mfa", 200, "GET", "/refunds", "")
			a.plain("key", "GET", "/refunds", "forbidden")
			a.plain("cc", "GET", "/refunds", "forbidden")

			a.rules(row("list-only", "allow", actionIn(`"list"`)))
			a.plain("pwd", "GET", "/refunds/"+id, "forbidden") // no login lifts it
		})
	}
}

// challenge_where_row_shows: a row on a record field is a filter: the record it hides is absent from a list and a get of it is 404, with
// no challenge; a write the re-ask lifts on a record the caller reads is the 401 with the row.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestStepUpARowOnTheRecordFiltersAndAWriteIsChallenged(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			a := newStepUp(t)
			a.rules(everyAction)
			small := a.want(201, "POST", "/refunds", `{"amount":50}`)["id"].(string)
			big := a.want(201, "POST", "/refunds", `{"amount":500}`)["id"].(string)

			a.rules(row("small", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"amount","lte":100}]}`),
				row("big", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"amount","gt":100},{"field":"$request.amr","has":"mfa"}]}`),
				row("edit", "allow", `{"all":[`+actionIn(`"create","patch","update"`)+`,{"field":"$request.amr","has":"mfa"}]}`))
			// the controls keep the button of a refusal the re-ask lifts, on the record and on the collection
			for _, c := range []struct{ path, control string }{{"/refunds/" + small, "patch"}, {"/refunds", "create"}} {
				code, got, _ := send(t, "pwd", "GET", a.url+c.path, "", "Accept", "application/vnd.z0+json")
				var doc struct {
					Controls map[string]any `json:"_controls"`
				}
				if err := json.Unmarshal([]byte(got), &doc); err != nil || code != 200 || doc.Controls[c.control] == nil {
					t.Fatalf("pwd GET %s: no control %s: %d %s", c.path, c.control, code, got)
				}
			}
			if items := a.by("pwd", 200, "GET", "/refunds", "")["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != small {
				t.Fatalf("pwd lists %v, want the small one", items)
			}
			if items := a.by("mfa", 200, "GET", "/refunds", "")["items"].([]any); len(items) != 2 {
				t.Fatalf("mfa lists %v, want both", items)
			}
			if code, got, h := send(t, "pwd", "GET", a.url+"/refunds/"+big, ""); code != 404 || h.Get("WWW-Authenticate") != "" {
				t.Fatalf("a get of the hidden record: %d %s %s", code, h.Get("WWW-Authenticate"), got)
			}
			a.challenged("pwd", "PATCH", "/refunds/"+small, `{"amount":60}`, "default", mfaACR, "")
			a.by("mfa", 200, "PATCH", "/refunds/"+small, `{"amount":60}`)
		})
	}
}

// challenge_iff_lift, of a create: a row on the login beside one on the record is judged on the record the create would make. One that it admits is the 401, which a
// newer login lifts; one that no login makes right is the 403, whoever asks; and the list keeps the control for whoever signed in long ago.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestStepUpACreateIsAskedAgainOnTheRecordItWouldMake(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			a := newStepUp(t)
			a.rules(row("read", "allow", actionIn(`"get","list"`)),
				row("small", "allow", `{"all":[`+actionIn(`"create"`)+`,{"field":"$request.auth_age","lte":300},{"field":"amount","lte":100}]}`))
			a.challenged("pwd", "POST", "/refunds", `{"amount":50}`, "default", "", "0")
			for _, tok := range []string{"pwd", "mfa"} {
				if code, got, h := send(t, tok, "POST", a.url+"/refunds", `{"amount":500}`); code != 403 || !strings.Contains(got, `"code":"forbidden"`) || h.Get("WWW-Authenticate") != "" {
					t.Errorf("%s makes one that no row admits: %d %s %s", tok, code, h.Get("WWW-Authenticate"), got)
				}
			}
			for _, tok := range []string{"pwd", "mfa"} {
				if _, got, _ := send(t, tok, "GET", a.url+"/refunds", "", "Accept", "application/vnd.z0+json"); !strings.Contains(got, `"create":{`) {
					t.Errorf("the list has no control create for %s: %s", tok, got)
				}
			}
			if n := len(a.by("mfa", 200, "GET", "/refunds", "")["items"].([]any)); n != 0 {
				t.Errorf("a refused create stored %d records", n)
			}
			a.by("mfa", 201, "POST", "/refunds", `{"amount":50}`)
		})
	}
}

// challenge_iff_lift, of a patch: it is asked again on the record that is stored, and never on the one it would leave, which is all that its own rows can read.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestStepUpAPatchIsAskedAgainOnTheStoredRecord(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			a := newStepUp(t)
			a.rules(everyAction)
			small := a.want(201, "POST", "/refunds", `{"amount":50}`)["id"].(string)
			big := a.want(201, "POST", "/refunds", `{"amount":500}`)["id"].(string)
			a.rules(row("read", "allow", actionIn(`"get","list"`)),
				row("small", "allow", `{"all":[`+actionIn(`"patch"`)+`,{"field":"$request.auth_age","lte":300},{"field":"amount","lte":100}]}`))
			a.challenged("pwd", "PATCH", "/refunds/"+small, `{"amount":60}`, "default", "", "0")
			_, _, h := send(t, "mfa", "GET", a.url+"/refunds/"+big, "")
			if code, got, h := send(t, "pwd", "PATCH", a.url+"/refunds/"+big, `{"amount":50}`, "If-Match", h.Get("ETag")); code != 403 || h.Get("WWW-Authenticate") != "" {
				t.Errorf("a patch that no login lifts: %d %s %s", code, h.Get("WWW-Authenticate"), got)
			}
		})
	}
}

// A create that is refused for who asks, or for a sign-in that is too old, says nothing of a row on the record it would make, whatever the record holds.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestStepUpARefusedCreateTellsNoRowOnItsRecord(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			a := newStepUp(t)
			a.rules(row("too-much", "deny", `{"all":[`+actionIn(`"create"`)+`,{"field":"amount","gt":100}]}`),
				row("fresh", "allow", `{"all":[`+actionIn(`"create"`)+`,{"field":"$request.auth_age","lte":300}]}`))
			for _, tok := range []string{"key", "cc", "pwd"} {
				if code, got, _ := send(t, tok, "POST", a.url+"/refunds", `{"amount":500}`); code != 403 || strings.Contains(got, "too-much") {
					t.Errorf("%s is told what the record says: %d %s", tok, code, got)
				}
			}
			a.challenged("pwd", "POST", "/refunds", `{"amount":50}`, "default", "", "0")
		})
	}
}
