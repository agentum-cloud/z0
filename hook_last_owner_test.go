// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Lodge's Hook refuses the delete of a lodge titled "last" with ErrLastOwner, after it read the owner set in force through the write; it keeps
// what it read and its context (lodgeSeen).
type Lodge struct{ Schema }

// lodgeSeen is the owner set the last call of Lodge's Hook read, and its context.
var lodgeSeen struct {
	sync.Mutex
	owners []string
	ctx    context.Context
}

func (Lodge) Fields() []Field { return []Field{String("title"), String("owner")} }
func (Lodge) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		owners, err := Owners(ctx)
		if err != nil {
			return err
		}
		lodgeSeen.Lock()
		lodgeSeen.owners, lodgeSeen.ctx = owners, ctx
		lodgeSeen.Unlock()
		if req.Op == OpDelete && req.Old["title"] == "last" {
			return fmt.Errorf("the last one: %w", ErrLastOwner)
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Lodge{})] = vestibuleRows }

// A Hook's ErrLastOwner is held as a step-up is: the rule is asked first, so a caller it refuses gets its refusal and a caller who cannot get
// the record its 404, the same answers as for a delete the Hook lets through; where the rule allows, 409 last_owner, and nothing is deleted.
// Owners answers in a Hook the set the deploy declared, and is an error outside one and in a context a Hook kept after it returned.
func TestAHooksLastOwnerIsA409OnlyWhereTheRuleAllows(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Lodge{}}, append(allowAllSeed([]Interface{Lodge{}}), owned)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "DELETE" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	made := func(actor, title string) string {
		code, body := do("POST", "/lodges", actor, `{"title":"`+title+`","owner":"`+actor+`"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("%s makes a lodge: %d %s", actor, code, body)
		}
		return rec.ID
	}
	annLast, annFine, bobLast, bobFine := made("ann", "last"), made("ann", "fine"), made("bob", "last"), made("bob", "fine")
	for _, c := range []struct{ name, actor, last, fine string }{{"the rule refuses", "cal", annLast, annFine}, {"outside the scope", "ann", bobLast, bobFine}} {
		want, wbody := do("DELETE", "/lodges/"+c.fine, c.actor, "")
		got, body := do("DELETE", "/lodges/"+c.last, c.actor, "")
		if got != want || got < 400 || strings.Contains(body, "last_owner") {
			t.Errorf("%s: %d %s, want the answer %d %s", c.name, got, body, want, wbody)
		}
	}
	if code, body := do("DELETE", "/lodges/"+annLast, "ann", ""); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("the rule allows the delete of the last: %d %s, want 409 last_owner", code, body)
	}
	if code, body := do("GET", "/lodges/"+annLast, "ann", ""); code != 200 {
		t.Errorf("a refused delete was stored: %d %s", code, body)
	}
	lodgeSeen.Lock()
	seen, kept := lodgeSeen.owners, lodgeSeen.ctx
	lodgeSeen.Unlock()
	if !slices.Equal(seen, []string{tableOwner}) {
		t.Errorf("the Hook read the owners %v, want the declared %s", seen, tableOwner)
	}
	if _, err := Owners(kept); err == nil {
		t.Error("Owners answers in a context a Hook kept after it returned")
	}
	if _, err := Owners(context.Background()); err == nil {
		t.Error("Owners answers outside a hook")
	}
}
