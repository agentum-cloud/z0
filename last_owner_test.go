// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A Lodge titled "last" stands for the last live owner: a rule of the database (lodgeLastOwner) raises core's SQLSTATE of the last owner on its
// delete, as contrib/identity's trigger does on a user's.
type Lodge struct{ Schema }

func (Lodge) Fields() []Field { return []Field{String("title"), String("owner")} }

// The rows of a lodge are Vestibule's and one more: dan may delete any lodge and get none.
func init() {
	rowsOf[reflect.TypeOf(Lodge{})] = strings.TrimSuffix(vestibuleRows, "]") +
		`,{"key":"dan-deletes","when":{"all":[{"field":"$actor.id","eq":"dan"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}]`
}

// lodgeLastOwner is the rule: the delete of a lodge titled "last" raises Z0O01.
const lodgeLastOwner = `CREATE FUNCTION lodge_last() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF OLD.title = 'last' THEN RAISE EXCEPTION 'the last one' USING ERRCODE = 'Z0O01'; END IF;
  RETURN NEW; END $$;
CREATE TRIGGER lodge_last BEFORE UPDATE OF deleted_at ON lodges FOR EACH ROW WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
  EXECUTE FUNCTION lodge_last()`

// The SQLSTATE of the last owner is answered 409 last_owner, in REST and in /batch, and nothing is stored. The rule runs in the write's statement,
// after the rows: a caller they refuse gets their refusal, and a caller who cannot get the record its 404, the same answers as for a delete the
// rule lets through; a caller whose rows allow the delete and not the get (dan) gets the 409. A Go caller of Do gets ErrLastOwner.
func TestARuleOfTheLastOwnerIsA409AfterTheRows(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Lodge{}}
	seed := allowAllSeed(schemas)
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, seed...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	pool, err := pgxpool.New(context.Background(), fromDDL(t, out.String(), lodgeLastOwner))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(seed, WithPool(pool), withTuning(tuneOf(t)))...)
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
		t.Errorf("the rows allow the delete of the last: %d %s, want 409 last_owner", code, body)
	}
	if code, body := do("GET", "/lodges/"+annLast, "dan", ""); code < 400 {
		t.Fatalf("dan gets the lodge: %d %s, want a refusal", code, body)
	}
	if code, body := do("DELETE", "/lodges/"+annLast, "dan", ""); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("rows that allow the delete and not the get: %d %s, want 409 last_owner", code, body)
	}
	batch := `{"operations":[{"resource":"lodges","op":"delete","id":"` + annFine + `","if_match":1},{"resource":"lodges","op":"delete","id":"` + annLast + `","if_match":1}]}`
	if code, body := do("POST", "/batch", "ann", batch); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("a /batch that deletes the last: %d %s, want 409 last_owner", code, body)
	}
	for _, id := range []string{annLast, annFine} {
		if code, body := do("GET", "/lodges/"+id, "ann", ""); code != 200 {
			t.Errorf("a refused delete was stored: %d %s", code, body)
		}
	}
	err = Do(a.Context(context.Background()), As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { _, e := tx.Delete("lodge", annLast); return e })
	if !errors.Is(err, ErrLastOwner) {
		t.Errorf("a Do's delete of the last: %v, want ErrLastOwner", err)
	}
}
