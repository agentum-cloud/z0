// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// noBobPatch denies bob a plain patch and admits every other request, the reject and the confirm of an action included.
const noBobPatch = `[{"name":"no-bob-patch","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"no-patch","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$actor.id","eq":"bob"}]},"then":{"effect":"deny"}},
{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`

// 18.27b F1 (ruling D, L4c): proposed_by and proposed_via are HookSet, so a change of them is the Hook's and no edit. A reject of a RESET
// proposal changes only the proposal and them, so it is judged by the reject rows alone: bob, denied a plain patch, may reject it. A reject
// of a SET proposal also moves proposed_value, an edit, so the patch rows are asked too and bob is refused.
func TestARejectOfAResetProposalIsJudgedByTheRejectRowsAlone(t *testing.T) {
	h := newHIWith(t, newPG(t), settings.Setting{}, append(settings.Options(), z0.WithSeed([]byte(noBobPatch))))
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","proposal":"set","proposed_value":"50"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`) // in force
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"reset"}`)
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"proposal":"rejected"}`)
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"set","proposed_value":"60"}`)
	if c, m := h.call("bob", "PATCH", "/settings/"+id, `{"proposal":"rejected"}`); c != 403 {
		t.Fatalf("a reject of a set proposal by one denied the patch: %d %v, want 403", c, m)
	}
}

// ownConfirmDenied is the separation row in short: nobody confirms a proposal they made.
const ownConfirmDenied = `[{"name":"own-confirm","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"not-own","when":{"all":[{"field":"$request.action","eq":"confirm"},{"field":"$old.proposed_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}},
{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`

// 18.27b F2 (RT81 H14): a proposal a handler makes for ann names ann as proposer, from the principal and never core's stamp (a handler's
// Do stamps no created_by), so the separation row refuses ann's own confirm and admits bob's.
func TestAHandlerProposalForAPersonNamesThemAsProposer(t *testing.T) {
	db := newPG(t)
	hd, opt := z0.WithHandler(z0.Handler{Name: "z0_proposer"})
	app, err := z0.New([]z0.Interface{settings.Setting{}}, append(settings.Options(), db.opt, opt, z0.WithSeed([]byte(ownConfirmDenied)), z0.WithSettings(rate),
		z0.WithAuth(aud, verifyHI, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	h := hi{t, ts.URL}
	ann := z0.Principal{Actor: "ann", Kind: z0.KindPerson, Scopes: []string{"settings:read", "settings:update"}}
	if err := z0.Do(app.Context(t.Context()), z0.AsHandlerFor(hd, ann), func(tx z0.Tx) error {
		_, err := tx.Create("setting", map[string]any{"key": "shop.api.rate", "proposal": "set", "proposed_value": "50"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, rows := h.call("ann", "GET", "/settings", "")
	m, _ := rows["items"].([]any)[0].(map[string]any)
	id := str(m, "id")
	if str(m, "proposed_by") != "ann" {
		t.Fatalf("the proposer of the handler's proposal: %v", m)
	}
	if c, b := h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`); c != 403 {
		t.Fatalf("ann confirms what the handler proposed for her: %d %v, want 403", c, b)
	}
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`)
}

// 18.27b F4: a PUT shares the PATCH's refusal (another value of a HookSet field is 400 generated) and keeps what it omits.
func TestAPutNamingAHookSetFieldIsRefusedAndAnOmissionKeepsThem(t *testing.T) {
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","proposal":"set","proposed_value":"50"}`), "id")
	code, m := h.call("ann", "PUT", "/settings/"+id, `{"key":"shop.api.rate","proposal":"set","proposed_value":"50","status":"active"}`)
	if code != 400 || !hasCode(m, "generated") {
		t.Errorf("a PUT naming status: %d %v, want 400 generated", code, m)
	}
	h.must(200, "ann", "PUT", "/settings/"+id, `{"key":"shop.api.rate","proposal":"set","proposed_value":"50"}`)
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "inactive" || str(m, "proposed_by") != "ann" || str(m, "base") != "shop.api.rate" || m["redacted"] != false {
		t.Errorf("a PUT that omits the five changed them: %v", m)
	}
}

// The five fields the Hook keeps are HookSet (RT81 S3): a body that names one with another value is the 400 generated, on a create, a
// PATCH and a PUT, where it used to be overwritten without a word.
func TestABodyNamingAHookSetFieldIsRefused(t *testing.T) {
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","proposal":"set","proposed_value":"5"}`), "id")
	for field, v := range map[string]string{"status": `"active"`, "proposed_by": `"bob"`, "proposed_via": `"x"`, "base": `"shop.api.x"`, "redacted": `true`} {
		body := `{"` + field + `":` + v + `}`
		for _, c := range []struct{ method, path, body string }{
			{"POST", "/settings", `{"key":"shop.api.rate",` + body[1:]},
			{"PATCH", "/settings/" + id, body},
		} {
			code, m := h.call("ann", c.method, c.path, c.body)
			if code != 400 || !hasCode(m, "generated") {
				t.Errorf("%s naming %s: %d %v, want 400 generated", c.method, field, code, m)
			}
		}
	}
	if _, m := h.call("ann", "GET", "/settings/"+id, ""); str(m, "status") != "inactive" || str(m, "proposed_by") != "ann" || m["redacted"] != false {
		t.Errorf("a refused body changed the record: %v", m)
	}
	// what a GET showed may be sent back: a repeat of the stored value is no change
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"status":"inactive","proposed_by":"ann"}`)
}

// hasCode says an invalid_record answer lists a field fault with code.
func hasCode(m map[string]any, code string) bool {
	errs, _ := m["errors"].([]any)
	for _, e := range errs {
		if f, _ := e.(map[string]any); str(f, "code") == code {
			return true
		}
	}
	return false
}

// OpenAPI marks the five read only: a client reads what the module keeps and never writes it.
func TestTheDocumentMarksTheHookSetFieldsReadOnly(t *testing.T) {
	h := newHI(t)
	_, doc := h.call("ann", "GET", "/openapi.json", "")
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	found := false
	for _, s := range schemas {
		props, _ := s.(map[string]any)["properties"].(map[string]any)
		if props["proposed_via"] == nil || props["proposal"] == nil {
			continue
		}
		found = true
		for _, f := range []string{"status", "proposed_by", "proposed_via", "base", "redacted"} {
			if p, _ := props[f].(map[string]any); p["readOnly"] != true {
				t.Errorf("%s is not readOnly: %v", f, p)
			}
		}
		if p, _ := props["proposal"].(map[string]any); p["readOnly"] == true {
			t.Errorf("proposal is a client's field: %v", p)
		}
	}
	if !found {
		t.Fatal("no schema of a setting in the document")
	}
}
