// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"encoding/json"
	stdflag "flag" // the package has its own type flag (own_rules_z0_test.go)
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

var update = stdflag.Bool("update", false, "rewrite testdata golden files")

// The eight routes that read what an anonymous request sends, each with a body that would be good but for the member named in the cases below.
var anonymousBodies = map[string]string{
	"/auth/signup":                  `{"email":"ann@example.com","password":"correct horse battery"}`,
	"/auth/login":                   `{"email":"ann@example.com","password":"correct horse battery"}`,
	"/auth/otp":                     `{"email":"ann@example.com","purpose":"verify"}`,
	"/auth/otp/verify":              `{"challenge":"` + strings.Repeat("a", 43) + `","email":"ann@example.com","purpose":"verify","code":"123456"}`,
	"/auth/login/mfa":               `{"challenge":"z0mf_x","code":"123456"}`,
	"/auth/login/mfa/enrol":         `{"challenge":"z0mf_x"}`,
	"/auth/login/mfa/enrol/confirm": `{"challenge":"z0mf_x","code":"123456"}`,
	"/auth/invitations/accept":      `{"token":"z0in_x"}`,
}

// G3 P3: the body of an anonymous route is core's, read before anything is counted: a body that is refused by what it says (an unknown member, a
// member of the wrong type, one over its length) is a 400 that counts nothing against the throttle, so a client cannot spend another person's
// allowance with bodies that never reached the judge; and a Content-Type that is not JSON is a 415, never read.
func TestTheStaticRefusalOfAnAnonymousBodyCountsNothing(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	for path, good := range anonymousBodies {
		for name, body := range map[string]string{
			"an unknown member": strings.TrimSuffix(good, "}") + `,"admin":true}`,
			"a wrong type":      strings.Replace(good, `"`+firstMember(good)+`":"`, `"`+firstMember(good)+`":1,"x":"`, 1),
			"over its length":   strings.Replace(good, `"`+firstMember(good)+`":"`, `"`+firstMember(good)+`":"`+strings.Repeat("y", 300), 1), // over every bound of a first member, under every cap
		} {
			for i := 0; i < 40; i++ { // more than any limit of a route
				c, out, h := r.do(t, "POST", path, "", body)
				if c != 400 || h.Get("Cache-Control") != "no-store" {
					t.Fatalf("%s %s: %d %v %v, want 400 and no-store", path, name, c, out, h)
				}
			}
		}
		if n := r.count(t, `SELECT count(*) FROM identity.attempt`); n != 0 {
			t.Errorf("%s: a refusal of the body counted %d attempts", path, n)
		}
		for _, ct := range []string{"text/plain", "", "application/x-www-form-urlencoded"} {
			if c, out, _ := r.do(t, "POST", path, "", good, "Content-Type", ct); c != 415 {
				t.Errorf("%s with Content-Type %q: %d %v, want 415", path, ct, c, out)
			}
		}
	}
}

// providerRig is a rig of the provider (an Issuer and a key encryption key), which mounts /token, /revoke and /introspect at the root of the host.
func providerRig(t *testing.T) *tokRig {
	return newCfgRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, identity.WithKeyEncryptionKey(make([]byte, 32)))
}

// firstMember is the name of the first member of a JSON object written as {"name":"...
func firstMember(body string) string { return strings.Split(body, `"`)[1] }

// The three form routes (RFC 6749 3.2, 7009 2.1, 7662 2.1): a member the form does not name is ignored (the answer is the one without it), a member
// over its length is invalid_request, and a member sent twice is refused as it was before the forms were declared (revoke's, below).
func TestTheFormRoutesIgnoreWhatTheyDoNotNameAndBoundWhatTheyDo(t *testing.T) {
	t.Parallel()
	for path, form := range map[string]string{
		"/token":      "grant_type=authorization_code&code=x&client_id=nobody",
		"/revoke":     "token=x&client_id=nobody",
		"/introspect": "token=x&client_id=nobody",
	} {
		t.Run(path, func(t *testing.T) { // one rig each: a client that fails to authenticate is throttled by address, and the three routes share the address
			t.Parallel()
			r := providerRig(t)
			post := func(form string) (int, map[string]any) {
				c, out, _ := r.do(t, "POST", path, "", form, "Content-Type", "application/x-www-form-urlencoded")
				return c, out
			}
			c1, o1 := post(form)
			c2, o2 := post(form + "&bogus=1&" + url.QueryEscape("x y") + "=2")
			if c1 != c2 || fmt.Sprint(o1) != fmt.Sprint(o2) {
				t.Errorf("an unknown member changed the answer: %d %v, then %d %v", c1, o1, c2, o2)
			}
			if c, out := post(form + "&client_secret=" + strings.Repeat("s", 5000)); c != 400 || out["error"] != "invalid_request" {
				t.Errorf("a member over its length: %d %v, want 400 invalid_request", c, out)
			}
			if path == "/revoke" { // a member sent twice keeps its own refusal (revoke reads it before it asks who the client is)
				if c, out := post("token=x&token=y"); c != 400 || out["error"] != "invalid_request" {
					t.Errorf("a token sent twice: %d %v, want 400 invalid_request", c, out)
				}
			}
		})
	}
}

// The request body of each declared route is in the OpenAPI document as the Body of its route (a golden: rerun with -update and read the diff).
func TestTheDocumentWritesTheBodyOfEveryAnonymousRoute(t *testing.T) {
	t.Parallel()
	r := providerRig(t)
	_, login := r.user(t, "ann@example.com") // the document is read with a token, like every path under WithAuth
	c, doc, _ := r.do(t, "GET", "/openapi.json", s(login, "access_token"), "")
	if c != 200 {
		t.Fatal(c, doc)
	}
	paths, _ := doc["paths"].(map[string]any)
	got := map[string]any{}
	for _, p := range []string{"/auth/signup", "/auth/login", "/auth/otp", "/auth/otp/verify", "/auth/login/mfa", "/auth/login/mfa/enrol", "/auth/login/mfa/enrol/confirm",
		"/auth/invitations/accept", "/token", "/revoke", "/introspect"} {
		item, _ := paths[p].(map[string]any)
		op, _ := item["post"].(map[string]any)
		if op == nil || op["requestBody"] == nil {
			t.Fatalf("%s has no request body in the document", p)
		}
		got[p] = op["requestBody"]
	}
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	const golden = "testdata/bodies.golden.json"
	if *update {
		if err := os.WriteFile(golden, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, want) {
		t.Errorf("the bodies of the routes differ from %s; rerun with -update and review the diff", golden)
	}
}
