// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Sale has a number and a total that the database gives (a BEFORE trigger numbers it and computes the total from the same row) and a region
// that the default of its column gives.
type Sale struct{ Schema }

func (Sale) Fields() []Field {
	return []Field{String("customer").MaxLen(50), Int("qty"), String("number").Generated(), Int("total").Generated(), String("region").Generated()}
}

const saleTrigger = `ALTER TABLE sales ALTER COLUMN region SET DEFAULT 'eu';
CREATE SEQUENCE sales_number;
CREATE FUNCTION sales_number() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF TG_OP = 'INSERT' THEN NEW.number := 'SO-' || lpad(nextval('sales_number')::text, 5, '0'); END IF;
  NEW.total := NEW.qty * 10; RETURN NEW; END $$;
CREATE TRIGGER sales_number BEFORE INSERT OR UPDATE ON sales FOR EACH ROW EXECUTE FUNCTION sales_number();`

func saleServer(t *testing.T, onPostgres bool) string {
	t.Helper()
	rs, err := resources([]Interface{Sale{}})
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	if onPostgres {
		pool, err := pgxpool.New(t.Context(), scratch(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		ddl, err := migrate.DDL(rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{ddl, saleTrigger} {
			if _, err := pool.Exec(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
		store, err := postgres.New(t.Context(), pool, rs)
		if err != nil {
			t.Fatal(err)
		}
		h, err = newHandler(rs, store, newConfig(nil))
		if err != nil {
			t.Fatal(err)
		}
	} else {
		a, err := New([]Interface{Sale{}}, append(allowAllSeed([]Interface{Sale{}}), InMemory())...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		h = a
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL
}

// saleCall sends one request (a merge patch for PATCH, with ifMatch when it is not "") and returns the status, the ETag and the body.
func saleCall(t *testing.T, method, url, ifMatch, body string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("ETag"), string(b)
}

// What a write answers is what the database stored: the number a trigger gave and the total it computed are in the 201, the 200 and
// the ETag names the body a GET shows (the same ETag, the same bytes).
func TestAWriteAnswersWhatTheDatabaseStored(t *testing.T) {
	url := saleServer(t, true)
	c, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
	if c != 201 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":30`) || !strings.Contains(b, `"region":"eu"`) {
		t.Fatalf("create: %d %s, want the number and the total the trigger gave and the default of the column", c, b)
	}
	id := idOf(t, b)
	gc, getTag, gb := saleCall(t, "GET", url+"/sales/"+id, "", "")
	if gc != 200 || getTag != etag || gb != b {
		t.Errorf("get: %d %s %s, want the answer of the create: %s %s", gc, getTag, gb, etag, b)
	}
	// a PUT that leaves the number out keeps it; the total follows the row
	c, etag, b = saleCall(t, "PUT", url+"/sales/"+id, etag, `{"customer":"Ann","qty":5}`)
	if c != 200 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":50`) {
		t.Fatalf("put: %d %s, want the number kept and the total 50", c, b)
	}
	if _, getTag, gb = saleCall(t, "GET", url+"/sales/"+id, "", ""); getTag != etag || gb != b {
		t.Errorf("get after put: %s %s, want %s %s", getTag, gb, etag, b)
	}
	c, etag, b = saleCall(t, "PATCH", url+"/sales/"+id, etag, `{"qty":7}`)
	if c != 200 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":70`) {
		t.Fatalf("patch: %d %s, want the number kept and the total 70", c, b)
	}
	if _, getTag, gb = saleCall(t, "GET", url+"/sales/"+id, "", ""); getTag != etag || gb != b {
		t.Errorf("get after patch: %s %s, want %s %s", getTag, gb, etag, b)
	}
}

// A client cannot write a Generated field, on either store: a create that names it, a replace or a patch that gives another value
// is 400 invalid_record with the code generated; a replace or a patch that repeats the stored value is fine, so a client may send
// back what it read.
func TestAClientCannotWriteAGeneratedField(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			url := saleServer(t, pg)
			if c, _, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3,"number":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) || !strings.Contains(b, "/number") {
				t.Errorf("create naming number: %d %s, want 400 generated on /number", c, b)
			}
			if c, _, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3,"total":null}`); c != 400 || !strings.Contains(b, "/total") {
				t.Errorf("create naming total as null: %d %s, want 400 on /total", c, b)
			}
			_, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
			id := idOf(t, b)
			if pg && !strings.Contains(b, `"number":"SO-`) {
				t.Fatalf("create: %s", b)
			}
			if c, _, b := saleCall(t, "PUT", url+"/sales/"+id, etag, `{"customer":"Ann","qty":3,"number":"other"}`); c != 400 || !strings.Contains(b, `"generated"`) {
				t.Errorf("put naming another number: %d %s, want 400 generated", c, b)
			}
			if c, _, b := saleCall(t, "PATCH", url+"/sales/"+id, etag, `{"number":"other"}`); c != 400 || !strings.Contains(b, `"generated"`) {
				t.Errorf("patch naming another number: %d %s, want 400 generated", c, b)
			}
			// what a get showed may be sent back
			_, _, got := saleCall(t, "GET", url+"/sales/"+id, "", "")
			if c, _, b := saleCall(t, "PUT", url+"/sales/"+id, etag, got); c != 200 {
				t.Errorf("put of what a get showed: %d %s, want 200", c, b)
			}
		})
	}
}

// The memory store runs no trigger: a Generated field stays empty there, and a replace or a patch never clears what is stored.
func TestTheMemoryStoreLeavesAGeneratedFieldEmpty(t *testing.T) {
	url := saleServer(t, false)
	c, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
	if c != 201 || strings.Contains(b, `"number"`) {
		t.Fatalf("create: %d %s, want 201 with no number", c, b)
	}
	if c, _, b := saleCall(t, "PATCH", url+"/sales/"+idOf(t, b), etag, `{"qty":4}`); c != 200 || strings.Contains(b, `"number"`) {
		t.Errorf("patch: %d %s, want 200 with no number", c, b)
	}
}

type GenSecret struct{ Schema }

func (GenSecret) Fields() []Field { return []Field{String("a").Generated().Secret()} }

type GenDefault struct{ Schema }

func (GenDefault) Fields() []Field { return []Field{String("a").Generated().Default("x")} }

// A Generated field that is Secret or has a Default is refused at start: no answer may hold the one, z0 would write the other.
func TestAGeneratedFieldCannotBeSecretOrHaveADefault(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{GenSecret{}, GenDefault{}} {
		if _, err := New([]Interface{s}, append(allowAllSeed([]Interface{s}), InMemory())...); err == nil || !strings.Contains(err.Error(), "Generated") {
			t.Errorf("%T: %v, want a refusal that names Generated", s, err)
		}
	}
}

type Counted struct{ Schema }

func (Counted) Fields() []Field { return []Field{String("name"), Int("n").Generated()} }
func (Counted) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error { rec["n"] = json.Number("99"); return nil }
}

// A Hook cannot give a Generated field a value: z0 puts it back as it had it, as it does a system field.
func TestAHookCannotSetAGeneratedField(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Counted{}}, append(allowAllSeed([]Interface{Counted{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/counteds", `{"name":"x"}`); c != 201 || strings.Contains(b, `"n"`) {
		t.Errorf("create: %d %s, want 201 with no n", c, b)
	}
}
