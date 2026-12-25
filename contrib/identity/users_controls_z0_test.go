// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// ownSteps are the actions of a user that are steps of a page or a program for the person's own account (a password, a code, a passkey, a link):
// each has its route, its scope and its rows, and no control.
var ownSteps = []string{"end_other_sessions", "change_password", "request_email_change", "enrol_authenticator", "confirm_authenticator", "remove_authenticator",
	"regenerate_recovery_codes", "begin_passkey", "add_passkey", "begin_link", "link"}

// controlsOf is the controls that the document of the user id offers to the bearer tok.
func (r *tokRig) controlsOf(t *testing.T, tok, id string) map[string]map[string]any {
	t.Helper()
	c, out, _ := r.do(t, "GET", "/users/"+id, tok, "", "Accept", "application/vnd.z0+json")
	all, ok := out["_controls"].(map[string]any)
	if c != 200 || !ok {
		t.Fatalf("GET /users/%s: %d %v, want 200 with controls", id, c, out)
	}
	found := map[string]map[string]any{}
	for name, ctl := range all {
		found[name], _ = ctl.(map[string]any)
	}
	return found
}

// What an administrator does to a user is done by the document alone, as a client does it that knows no action: the headers of the control, a key
// unless it says that it takes none, no body when it names none. Each asks for nothing (the instants are the module's own), and what ends
// something asks the person first.
func TestTheControlsOfAUserWorkAsTheyStand(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	for i, action := range []string{"end_sessions", "disable", "enable", "reset_factors"} {
		ctl := o.r.controlsOf(t, o.bobTok, o.ann)[action]
		if ctl == nil {
			t.Fatalf("no control %s on ann for the administrator", action)
		}
		if ctl["type"] != nil || ctl["fields"] != nil {
			t.Errorf("the control %s asks for values: %v", action, ctl)
		}
		if asks := ctl["high_impact"] == true; asks != (action != "enable") {
			t.Errorf("the control %s: high_impact %v", action, ctl["high_impact"])
		}
		if says, _ := ctl["description"].(string); !strings.HasPrefix(says, "The") { // They ..., Their ...: to a person, of the user
			t.Errorf("the control %s says to the person: %q", action, says)
		}
		var hdr []string
		headers, _ := ctl["headers"].(map[string]any)
		for name, v := range headers {
			hdr = append(hdr, name, v.(string))
		}
		if ctl["idempotent"] != false {
			hdr = append(hdr, "Idempotency-Key", "press-"+string(rune('a'+i)))
		}
		if c, out, _ := o.r.do(t, "POST", ctl["href"].(string), o.bobTok, "", hdr...); c != acted(action) {
			t.Errorf("%s as its control says: %d %v, want %d", action, c, out, acted(action))
		}
	}
}

// shippedAdmin is the shipped rows of an administrator of the users (testdata/tables.json), who is bob here.
func (o *offboard) shippedAdmin() []string {
	var rows []string
	for _, key := range []string{"admin-offboards", "admin-enables"} {
		rows = append(rows, strings.ReplaceAll(identity.ShippedRow("user", key), "00000000-0000-4000-8000-0000000000ad", o.bob))
	}
	return rows
}

// Under the shipped rows an account that is not disabled does not offer "enable", which would change nothing; a disabled one does, it runs, and is gone
// again.
func TestEnableIsOfferedOnADisabledAccountAlone(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, o.shippedAdmin()...)
	offered := func() string {
		all := slices.Sorted(maps.Keys(o.r.controlsOf(t, o.bobTok, o.ann)))
		return strings.Join(slices.DeleteFunc(all, func(name string) bool { return !strings.Contains("disable enable end_sessions reset_factors", name) }), " ")
	}
	if got := offered(); got != "disable end_sessions reset_factors" {
		t.Errorf("an account that is enabled offers %q", got)
	}
	// the rows let ann read her own record and no more: she is offered none of the four, reset_factors, which the module serves, among them
	own := o.r.controlsOf(t, o.annTok, o.ann)
	for _, action := range []string{"disable", "enable", "end_sessions", "reset_factors"} {
		if own[action] != nil {
			t.Errorf("her own record offers her %s", action)
		}
		if c := o.act(t, o.annTok, o.ann, action); c != 403 {
			t.Errorf("%s of her own record by herself: %d, want 403", action, c)
		}
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 403 {
		t.Errorf("enable of an account that is enabled: %d, want 403", c)
	}
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	if got := offered(); got != "disable enable end_sessions reset_factors" {
		t.Errorf("an account that is disabled offers %q", got)
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 200 {
		t.Errorf("enable of a disabled account: %d, want 200", c)
	}
	if got := offered(); got != "disable end_sessions reset_factors" {
		t.Errorf("an account that was enabled again offers %q", got)
	}
}

// A factor reset names the version of the record, as its control and the OpenAPI document say: a press on an old page does not remove what the person has
// set up since. Without a version it is 428 and with another one 412; the rows answer first; and nothing is written.
func TestAFactorResetIsOfTheVersionThatWasSeen(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok)
	path := "/users/" + o.ann + "/reset_factors"
	reset := func(tok, body string, hdr ...string) (int, any) {
		c, out, _ := o.r.do(t, "POST", path, tok, body, hdr...)
		return c, out["code"]
	}
	seen := o.r.controlsOf(t, o.bobTok, o.ann)["reset_factors"]["headers"].(map[string]any)["If-Match"].(string)
	for name, tag := range map[string]string{"none": "", "*": "*"} {
		if c, code := reset(o.bobTok, "", "If-Match", tag); c != 428 || code != "precondition_required" {
			t.Errorf("a reset with the If-Match %s: %d %v, want 428", name, c, code)
		}
	}
	for _, tag := range []string{`"999.z0"`, `W/` + seen, strings.Trim(seen, `"`), seen + `, "999.z0"`} {
		if c, code := reset(o.bobTok, "", "If-Match", tag); c != 412 || code != "precondition_failed" {
			t.Errorf("a reset with the If-Match %s: %d %v, want 412", tag, c, code)
		}
	}
	for _, body := range []string{`{"factors_reset_at":"2001-01-01T00:00:00Z"}`, `{"factors_reset_at":null}`, `{"disabled_at":null}`, `[]`} {
		if c, _ := reset(o.bobTok, body, "If-Match", seen); c != 400 {
			t.Errorf("a reset with the body %s: %d, want 400", body, c)
		}
	}
	if c, _ := reset(o.annTok, "", "If-Match", `"999.z0"`); c != 403 { // no word of the version to one who may not
		t.Errorf("a reset by one the rows refuse, with another version: %d, want 403", c)
	}
	if c, out, _ := o.r.do(t, "POST", "/users/00000000-0000-4000-8000-000000000404/reset_factors", o.bobTok, "", "If-Match", seen); c != 404 || out["code"] != "not_found" {
		t.Errorf("a reset of nobody: %d %v, want 404", c, out)
	}
	o.unreset(t, 0, 0)
	if c, code := reset(o.bobTok, "{}", "If-Match", seen); c != 204 { // (an empty object names nothing)
		t.Fatalf("a reset of the version that was seen: %d %v", c, code)
	}
	_, tk := o.r.login(t, "ann@example.com", annPassword)
	o.r.confirmed(t, s(tk, "access_token"))
	if c, code := reset(o.bobTok, "", "If-Match", seen); c != 412 || code != "precondition_failed" {
		t.Errorf("the same press again, after the person has a new factor: %d %v, want 412", c, code)
	}
	if n := o.r.count(t, `SELECT count(*) FROM mfa WHERE user_id = '`+o.ann+`' AND identity.factor_on(user_id)`); n != 1 {
		t.Error("the new factor is gone")
	}
}

// A step of a page is on nobody's record: not on a colleague's, and not on the person's own.
func TestNoRecordOfAUserOffersAStepOfAPage(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, allowAllRow)
	for who, offered := range map[string]map[string]map[string]any{"a colleague": o.r.controlsOf(t, o.bobTok, o.ann), "the person": o.r.controlsOf(t, o.annTok, o.ann)} {
		for _, step := range ownSteps {
			if offered[step] != nil {
				t.Errorf("%s is offered %s", who, step)
			}
		}
		if offered["reset_factors"] == nil || offered["end_sessions"] == nil {
			t.Errorf("%s is offered %v: the actions of an administrator are missing", who, slices.Sorted(maps.Keys(offered)))
		}
	}
}

// For every action of a user the catalogue, the OpenAPI document, the control and the route itself say alike whether it takes an Idempotency-Key,
// and what a route reads (its body) is what the catalogue says of it.
func TestEveryActionOfAUserSaysAlikeWhetherItTakesAKey(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, allowAllRow)
	c, catalogue, _ := o.r.do(t, "GET", "/catalogue.json?resource=user", o.annTok, "")
	if c != 200 {
		t.Fatalf("the catalogue: %d", c)
	}
	c, doc, _ := o.r.do(t, "GET", "/openapi.json", o.annTok, "")
	if c != 200 {
		t.Fatalf("the OpenAPI document: %d", c)
	}
	controls := o.r.controlsOf(t, o.annTok, o.ann)
	routes := 0
	for _, row := range catalogue["operations"].([]any) {
		op := row.(map[string]any)
		name, path := op["name"].(string), op["path"].(string)
		if !strings.Contains(path, "/{id}/") || op["method"] != "POST" || name == "restore" || name == "erase" {
			continue
		}
		_, refused, _ := o.r.do(t, "POST", strings.Replace(path, "{id}", o.ann, 1), o.annTok, "", "Idempotency-Key", "one")
		detail, _ := refused["detail"].(string)
		takes := !strings.Contains(detail, "Idempotency-Key is not offered")
		if op["idempotent"] != takes {
			t.Errorf("%s: the route takes a key: %v, the catalogue says %v", name, takes, op["idempotent"])
		}
		errs, _ := op["errors"].([]any)
		if slices.Contains(errs, any("key_reused")) != takes {
			t.Errorf("%s: the route takes a key: %v, its errors in the catalogue are %v", name, takes, errs)
		}
		spec, _ := doc["paths"].(map[string]any)[path].(map[string]any)["post"].(map[string]any)
		params, _ := json.Marshal(spec["parameters"])
		headers, _ := controls[name]["headers"].(map[string]any)
		names := headers["If-Match"] != nil // the control names the version: so do the catalogue and OpenAPI, and nothing else does
		if op["if_match"] != names && (controls[name] != nil || !takes) || strings.Contains(string(params), "If-Match") != (op["if_match"] == true) || slices.Contains(errs, any("precondition_required")) != (op["if_match"] == true) {
			t.Errorf("%s: the control names the version: %v, the catalogue says %v with the errors %v, and OpenAPI %s", name, names, op["if_match"], errs, params)
		}
		if (spec["x-z0-high-impact"] == true) != (op["effect"] == "high_impact") {
			t.Errorf("%s: the catalogue says %v, and OpenAPI high impact %v", name, op["effect"], spec["x-z0-high-impact"])
		}
		if strings.Contains(string(params), "Idempotency-Key") != takes {
			t.Errorf("%s: the route takes a key: %v, its parameters in OpenAPI are %s", name, takes, params)
		}
		if ctl := controls[name]; ctl != nil && (ctl["idempotent"] != false) != takes {
			t.Errorf("%s: the route takes a key: %v, the control says %v", name, takes, ctl["idempotent"])
		}
		if takes {
			continue
		}
		routes++
		var said, read []string
		fields, _ := op["fields"].([]any)
		for _, f := range fields {
			said = append(said, f.(map[string]any)["name"].(string))
		}
		if body, ok := spec["requestBody"].(map[string]any); ok {
			schema := body["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
			read = slices.Collect(maps.Keys(schema["properties"].(map[string]any)))
		}
		slices.Sort(said)
		slices.Sort(read)
		if !slices.Equal(said, read) {
			t.Errorf("%s reads %v, and the catalogue says %v", name, read, said)
		}
	}
	if routes != len(ownSteps)+1 {
		t.Errorf("%d actions of a user have a route of the module, want %d: is the new one a step of a page (z0.Route)?", routes, len(ownSteps)+1)
	}
}
