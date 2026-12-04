// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const aud = "https://policy.test"

var allScopes = []string{
	"policy_versions:read", "policy_versions:create", "policy_versions:update", "policy_head:read", "policy_approvals:read", "policy_activations:read",
}

// verify: ann is a person who holds every scope; bot an agent that holds every scope; viaann is ann with the agent bot behind the token;
// noscope a person with no scope; svc a service.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: allScopes, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cal": // three persons
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "noscope":
		p.Scopes = nil
	case "svc":
		p.Kind = z0.KindService
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

func newApp(t *testing.T) string {
	t.Helper()
	resetCatalogue()
	schemas, err := Schemas([]z0.Interface{Order{}, Tag{}, Membership{}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, z0.InMemory(), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

func send(t *testing.T, tok, method, url, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	r, _ := http.NewRequest(method, url, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func version(doc string) string {
	return `{"title":"v","reason":"first","document":` + doc + `}`
}

// resetCatalogue forgets the catalogue the process registered: for a test of a process that has none.
func resetCatalogue() {
	runningMu.Lock()
	running, runningSchemas = nil, nil
	runningMu.Unlock()
}

func TestDocumentTheHookRefusesABadDocumentWithItsPointers(t *testing.T) {
	url := newApp(t)
	for name, doc := range map[string]string{
		"an unknown member":   replace(`"schema":1`, `"schema":1,"x":1`),
		"an unknown resource": replace(`"resource":"order"`, `"resource":"nothing"`),
		"a bad enum value":    replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"$request.kind","ne":"person"},{"field":"status","eq":"shipped"}`),
	} {
		code, body, _ := send(t, "ann", "POST", url+"/policy_versions", version(doc))
		if code != 422 || !strings.Contains(body, "/") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}
	code, body, _ := send(t, "ann", "POST", url+"/policy_versions", version(replace(`"schema":1`, `"schema":1,"x":1`)))
	if code != 422 || !strings.Contains(body, "/x") || !strings.Contains(body, FaultUnknown) {
		t.Fatalf("the refusal names the pointer and the code: %d %s", code, body)
	}
}

func TestDocumentADocumentThatIsNotDraftDoesNotChange(t *testing.T) {
	newApp(t) // registers the catalogue
	hook := PolicyVersion{}.Hook()
	old := map[string]any{"status": StatusChecked, "document": map[string]any{"schema": json.Number("1")}}
	rec := map[string]any{"status": StatusChecked, "title": "t", "document": map[string]any{"schema": json.Number("1"), "tables": []any{}}}
	err := hook(context.Background(), z0.Request{Op: z0.OpPatch, Old: old}, rec)
	if err == nil || !strings.Contains(err.Error(), "no longer a draft") {
		t.Fatalf("a checked document changed: %v", err)
	}
}

// With no catalogue the save does not fail open: it is refused. And a process never checks against another app's catalogue.
func TestDocumentASaveWithNoCatalogueIsRefused(t *testing.T) {
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	var doc any
	_ = json.Unmarshal([]byte(goldenDoc), &doc)
	rec := map[string]any{"title": "t", "reason": "r", "document": doc}
	hook, req := PolicyVersion{}.Hook(), z0.Request{Op: z0.OpCreate}
	err := hook(context.Background(), req, rec)
	if err == nil || !strings.Contains(err.Error(), "no catalogue") {
		t.Fatalf("a good document, no catalogue: %v", err)
	}
}

func TestDocumentOneCatalogueForAProcess(t *testing.T) {
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	one, two := []z0.Interface{Order{}}, []z0.Interface{Order{}, Tag{}}
	if _, err := Schemas(one); err != nil {
		t.Fatal(err)
	}
	if _, err := Schemas(one); err != nil {
		t.Fatalf("the same schemas are the same catalogue: %v", err)
	}
	if _, err := Schemas(two); err == nil {
		t.Fatal("another app's schemas replaced the catalogue the first is checked against")
	}
}

func TestDocumentTheCatalogueIsTheAppsNotAGlobal(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Order{}, Tag{}})
	if err != nil {
		t.Fatal(err)
	}
	o := cat["order"]
	if !o.Writers || cat["tag"].Writers || o.Fields["status"].Enum[1] != "paid" || o.Fields["created_by"].Kind != "string" || o.Fields["price"].Scale != 2 {
		t.Fatalf("%+v", o)
	}
	for _, a := range []string{"read", "create", "pay", "update"} {
		if !slices.Contains(o.Actions, a) {
			t.Fatalf("no action %s in %v", a, o.Actions)
		}
	}
}

// What names who or proves what is never taken from the body: a value for it is a 400 (before any rule is asked).
func TestDocumentWhatNamesWhoOrProvesWhatIsNeverTheClients(t *testing.T) {
	url := newApp(t)
	ver := `"policy_version_id":"` + uuidZero + `"`
	for name, c := range map[string]struct{ path, body string }{
		"a hash":                {"/policy_activations", `{"kind":"activate","reason":"r",` + ver + `,"hash":"abc"}`},
		"a prev_hash":           {"/policy_activations", `{"kind":"activate","reason":"r",` + ver + `,"prev_hash":"abc"}`},
		"a seq":                 {"/policy_activations", `{"kind":"activate","reason":"r",` + ver + `,"seq":7}`},
		"an activation digest":  {"/policy_activations", `{"kind":"activate","reason":"r",` + ver + `,"report_digest":"abc"}`},
		"an approval digest":    {"/policy_approvals", `{"reason":"r",` + ver + `,"report_digest":"abc"}`},
		"an approver as person": {"/policy_approvals", `{"reason":"r",` + ver + `,"person":"bob"}`},
		"an actor":              {"/policy_activations", `{"kind":"activate","reason":"r",` + ver + `,"actor":"bob"}`},
		"a digest":              {"/policy_versions", `{"title":"v","reason":"r","document":` + goldenDoc + `,"digest":"abc"}`},
		"a number":              {"/policy_versions", `{"title":"v","reason":"r","document":` + goldenDoc + `,"number":9}`},
	} {
		if code, b, _ := send(t, "ann", "POST", url+c.path, c.body); code != 400 {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
}

// A report is made by a check, so a body that carries one is refused by the Hook (a 422), as a number or a digest is by the field (a 400).
func TestDocumentAReportIsNeverTheClients(t *testing.T) {
	url := newApp(t)
	if code, b, _ := send(t, "ann", "POST", url+"/policy_versions", `{"title":"v","reason":"r","document":`+goldenDoc+`,"report":{}}`); code != 422 {
		t.Errorf("a report: %d %s", code, b)
	}
}

const uuidZero = "00000000-0000-4000-8000-000000000001"

// The principals of the matrix: a person with every scope, an AI with every scope, a person with an agent behind the token, a person with no
// scope, a service, and a visitor with no token. With no meta document in force none of them may do anything to the four resources.
var principals = []string{"ann", "bot", "viaann", "noscope", "svc", ""}

// closedMatrix sends every operation on the four resources as every principal: none may answer 2xx. ids are the records that exist (or a
// made-up id on the memory store).
func closedMatrix(t *testing.T, url string, ids map[string]string) {
	t.Helper()
	for res, id := range ids {
		coll, one := "/"+res, "/"+res+"/"+id
		type call struct{ method, path, body string }
		calls := []call{{"GET", coll, ""}, {"GET", one, ""}, {"POST", coll, ""}, {"PUT", one, "{}"}, {"PATCH", one, `{}`}, {"DELETE", one, ""}, {"POST", one + "/restore", ""}}
		switch res {
		case "policy_versions":
			calls = append(calls, call{"POST", coll, version(goldenDoc)}, call{"PATCH", one, `{"title":"x"}`}, call{"PATCH", one, `{"status":"active"}`})
			for _, mv := range []string{"check", "activate", "retire", "discard"} {
				calls = append(calls, call{"POST", one + "/" + mv, ""})
			}
		case "policy_head":
			calls = append(calls, call{"POST", coll, `{"active_id":"` + ids["policy_versions"] + `"}`}, call{"PATCH", one, `{"active_id":"` + ids["policy_versions"] + `"}`})
		case "policy_approvals":
			calls = append(calls, call{"POST", coll, `{"reason":"fine","policy_version_id":"` + ids["policy_versions"] + `"}`})
		case "policy_activations":
			calls = append(calls, call{"POST", coll, `{"kind":"activate","reason":"fine","policy_version_id":"` + ids["policy_versions"] + `"}`})
		}
		for _, tok := range principals {
			for _, c := range calls {
				code, b, _ := send(t, tok, c.method, url+c.path, c.body, "If-Match", `"1"`)
				if code < 300 {
					t.Errorf("%q %s %s: %d %s", tok, c.method, c.path, code, b)
				}
			}
		}
	}
}

func TestDocumentWithNoActiveMetaEveryRequestIsRefused(t *testing.T) {
	url := newApp(t)
	closedMatrix(t, url, map[string]string{"policy_versions": uuidZero, "policy_head": uuidZero, "policy_approvals": uuidZero, "policy_activations": uuidZero})
}
