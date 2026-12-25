// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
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
