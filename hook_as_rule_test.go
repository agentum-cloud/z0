// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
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

// A create Hook that returns ErrAsRule gets the answer of the rule, and is refused even where the rule would allow.
func TestAHookRefusesAsTheRule(t *testing.T) {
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
