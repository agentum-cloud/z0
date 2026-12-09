// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Vestibule's hook refuses a titled "no" with ErrAsRule before it would read anything; its rows (vestibuleRows) refuse cal, and show a
// create only to a scope of the owner.
type Vestibule struct{ Schema }

// vestibuleRows: cal is refused (the row "no-cal"); an actor does anything to the records that name them as owner.
const vestibuleRows = `[{"key":"no-cal","when":{"field":"$actor.id","eq":"cal"},"then":{"effect":"deny"}},` + `{"key":"own","when":{"field":"owner","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`

func (Vestibule) Fields() []Field { return []Field{String("title"), String("owner")} }
func (Vestibule) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["title"] == "no" {
			return fmt.Errorf("no: %w", ErrAsRule)
		}
		return nil
	}
}

// An update or a patch Hook that returns ErrAsRule gets the answer of the rule, as a create's does: the same refusal as the rule's for a caller it
// refuses (and the 404 of a record it hides), and a plain 403 where the rule would allow; nothing is stored.
func TestAHookRefusesAnUpdateAsTheRule(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Vestibule{}}, append(allowAllSeed([]Interface{Vestibule{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "PATCH" {
			r.Header.Set("Content-Type", "application/merge-patch+json")
		}
		if method == "PATCH" || method == "PUT" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	made := func(actor, owner string) string {
		code, body := do("POST", "/vestibules", actor, `{"title":"yes","owner":"`+owner+`"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("%s makes a vestibule: %d %s", actor, code, body)
		}
		return rec.ID
	}
	mine, theirs := made("ann", "ann"), made("bob", "bob")
	// a patch names what changes, an update (PUT) the whole record: both are refused as the rule does
	write := func(method, id, actor, title, owner string) (int, string) {
		if method == "PUT" {
			return do(method, "/vestibules/"+id, actor, `{"title":"`+title+`","owner":"`+owner+`"}`)
		}
		return do(method, "/vestibules/"+id, actor, `{"title":"`+title+`"}`)
	}
	for _, method := range []string{"PATCH", "PUT"} {
		for _, c := range []struct{ name, actor, id, owner string }{{"the rule refuses", "cal", mine, "ann"}, {"outside the scope", "ann", theirs, "bob"}} {
			code, body := write(method, c.id, c.actor, "yes", c.owner)
			got, text := write(method, c.id, c.actor, "no", c.owner)
			if got != code || code < 400 || got == 422 || strings.Contains(text, "hook_refused") || strings.Contains(text, "no-cal") != strings.Contains(body, "no-cal") {
				t.Errorf("%s %s: %d %s, want the answer %d %s", method, c.name, got, text, code, body)
			}
		}
		if code, body := write(method, mine, "ann", "no", "ann"); code != 403 || !strings.Contains(body, `"forbidden"`) {
			t.Errorf("%s: the rule would allow and the hook forbids: %d %s", method, code, body)
		}
	}
	if code, body := do("GET", "/vestibules/"+mine, "ann", ""); code != 200 || !strings.Contains(body, `"yes"`) {
		t.Errorf("a refused write was stored: %d %s", code, body)
	}
}

// Foyer is a Vestibule with a field no write changes.
type Foyer struct{ Schema }

func (Foyer) Fields() []Field {
	return []Field{String("title"), String("owner"), String("code").MaxLen(8).Optional().Immutable()}
}
func (Foyer) Hook() Hook { return Vestibule{}.Hook() }

// A Hook that refuses an update as the rule does is answered by the rule on the record as the hook got it: the check of an Immutable field,
// which would answer 400 for the same write, is not asked first (it would tell a caller the rule refuses what the record holds). A write the
// hook lets through is still refused for the field.
func TestAHookRefusesAsTheRuleBeforeTheImmutableCheck(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Foyer{}}, append(allowAllSeed([]Interface{Foyer{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "PATCH" {
			r.Header.Set("Content-Type", "application/merge-patch+json")
		}
		if method == "PATCH" || method == "PUT" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	code, body := do("POST", "/foyers", "ann", `{"title":"yes","owner":"ann","code":"first"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
		t.Fatalf("ann makes a foyer: %d %s", code, body)
	}
	for method, bodies := range map[string][2]string{
		"PATCH": {`{"title":"yes","code":"second"}`, `{"title":"no","code":"second"}`},
		"PUT":   {`{"title":"yes","owner":"ann","code":"second"}`, `{"title":"no","owner":"ann","code":"second"}`},
	} {
		if code, body := do(method, "/foyers/"+rec.ID, "ann", bodies[0]); code != 400 || !strings.Contains(body, `"immutable"`) {
			t.Errorf("%s: a write the hook lets through changes an immutable field: %d %s, want the 400 of the field", method, code, body)
		}
		if code, body := do(method, "/foyers/"+rec.ID, "ann", bodies[1]); code != 403 || !strings.Contains(body, `"forbidden"`) || strings.Contains(body, "immutable") {
			t.Errorf("%s: the hook refuses as the rule: %d %s, want the 403 of the rule and nothing of the field", method, code, body)
		}
	}
	if code, body := do("GET", "/foyers/"+rec.ID, "ann", ""); code != 200 || !strings.Contains(body, `"first"`) {
		t.Errorf("a refused write was stored: %d %s", code, body)
	}
}

// A create Hook that returns ErrAsRule gets the answer of the rule, and is refused even where the rule would allow.
func TestAHookRefusesAsTheRule(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Vestibule{}}, append(allowAllSeed([]Interface{Vestibule{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	post := func(actor, body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/vestibules", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	for _, c := range []struct{ name, actor, owner string }{{"the rule refuses", "cal", "cal"}, {"outside the scope", "ann", "bob"}} {
		code, body := post(c.actor, `{"title":"yes","owner":"`+c.owner+`"}`)
		got, text := post(c.actor, `{"title":"no","owner":"`+c.owner+`"}`)
		if got != 403 || code != 403 || strings.Contains(text, "hook_refused") || strings.Contains(text, "no-cal") != strings.Contains(body, "no-cal") {
			t.Errorf("%s: %d %s, want the answer %d %s", c.name, got, text, code, body)
		}
	}
	if code, body := post("ann", `{"title":"no","owner":"ann"}`); code != 403 || !strings.Contains(body, `"forbidden"`) {
		t.Errorf("the rule would allow and the hook forbids: %d %s", code, body)
	}
}
