// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An Posting is a line of a ledger; its rules are in the database (docs/schema.md, "Rules in the database").
type Posting struct{ Schema }

func (Posting) Fields() []Field {
	return []Field{Int("account"), Int("period"), Int("amount"), String("pin").Secret()}
}

// refusalServer serves Posting over PostgreSQL with the SQL block of the doc, plus rules that only the test has: a CHECK on the table itself
// (its Detail is the row, the Secret too), a trigger that puts the Secret in the DETAIL and HINT of its RAISE, and one that raises another class.
func refusalServer(t *testing.T) (url string, logs *logBuffer) {
	t.Helper()
	doc, err := os.ReadFile("docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```sql\n(CREATE SCHEMA ledger;.*?)```").FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/schema.md has no sql block starting CREATE SCHEMA ledger;")
	}
	rs, err := resources([]Interface{Posting{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, ddl, string(m[1]), `
ALTER TABLE postings ADD CONSTRAINT amount_small CHECK (amount < 1000000);
CREATE FUNCTION postings_extra() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.amount = 777 THEN RAISE EXCEPTION 'seven is refused' USING DETAIL = NEW.pin, HINT = NEW.pin; END IF;
  IF NEW.amount = 666 THEN RAISE EXCEPTION 'broken' USING ERRCODE = 'XX000', DETAIL = NEW.pin; END IF;
  IF NEW.amount = 888 THEN PERFORM ('9999999999999999999' || NEW.account)::bigint; END IF;
  RETURN NEW; END $$;
CREATE TRIGGER postings_extra BEFORE INSERT OR UPDATE ON postings FOR EACH ROW EXECUTE FUNCTION postings_extra();
CREATE FUNCTION postings_balanced() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.amount = 555 THEN RAISE EXCEPTION 'the ledger does not balance' USING DETAIL = NEW.pin; END IF;
  RETURN NEW; END $$;
CREATE CONSTRAINT TRIGGER postings_balanced AFTER INSERT ON postings DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION postings_balanced();`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	store.Keys = testKeys // the pin is sealed: a DETAIL that quotes NEW.pin quotes its seal
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	logs = &logBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ts.URL, logs
}

func rawSend(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
		req.Header.Set("If-Match", `"1"`)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func posting(account, period, amount int) string {
	return fmt.Sprintf(`{"account":%d,"period":%d,"amount":%d,"pin":%q}`, account, period, amount, pin)
}

// A rule of the database that refuses a write (a RAISE EXCEPTION of a trigger, a CHECK) is a 422 database_refused whose detail is the
// author's message or the constraint's name, in REST, in /batch and in MCP; neither the answer nor the log holds the row (a Secret of
// it), and any other class of error is a 500 with its text in the log only.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestADatabaseRefusalIsA422(t *testing.T) {
	url, logs := refusalServer(t)
	refused := func(what string, code int, body, detail string) {
		t.Helper()
		var p struct{ Code, Detail string }
		if err := json.Unmarshal([]byte(body), &p); err != nil || code != 422 || p.Code != "database_refused" || p.Detail != detail {
			t.Errorf("%s: %d %s, want 422 database_refused %q", what, code, body, detail)
		}
	}
	c, b := rawSend(t, "POST", url+"/postings", posting(1, 202512, 5))
	refused("a closed period", c, b, "the period is closed")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, -5))
	refused("a balance below 0", c, b, "balance_not_negative")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 2000000))
	refused("a CHECK on the table, its Detail is the row", c, b, "amount_small")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 777))
	refused("a message with a Detail and a Hint", c, b, "seven is refused")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 888)) // PostgreSQL's words quote the text: '99999999999999999991'
	if refused("a cast of a text out of range", c, b, "a number is out of range of its column"); strings.Contains(b, "9999") {
		t.Errorf("the answer to a cast out of range echoes the text: %s", b)
	}

	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 555))
	refused("a deferred constraint trigger, at COMMIT", c, b, "the ledger does not balance")
	c, b = rawSend(t, "POST", url+"/postings", posting(2, 202601, 10))
	if c != 201 {
		t.Fatalf("a good entry: %d %s", c, b)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(b), &rec)
	c, b = rawSend(t, "PATCH", url+"/postings/"+rec.ID, `{"amount":777}`)
	refused("a patch", c, b, "seven is refused")
	c, b = rawSend(t, "PATCH", url+"/postings/"+rec.ID, `{"amount":2000000}`)
	refused("a patch against the CHECK", c, b, "amount_small")

	// another class: 500, the text in the log only
	c, b = rawSend(t, "POST", url+"/postings", posting(3, 202601, 666))
	if c != 500 || !strings.Contains(b, `"internal_error"`) || strings.Contains(b, "broken") {
		t.Errorf("another class: %d %s, want 500 internal_error without the message", c, b)
	}
	if !strings.Contains(logs.String(), "broken") {
		t.Errorf("the message of a 500 is not in the log: %s", logs)
	}

	// /batch: the failing operation fails the batch, with its index, and the first one is not written
	c, b = rawSend(t, "POST", url+"/batch", `{"operations":[{"resource":"postings","op":"create","body":`+posting(4, 202601, 10)+`},{"resource":"postings","op":"create","body":`+posting(4, 202512, 10)+`}]}`)
	var bp struct {
		Code, Detail string
		Errors       []struct {
			Code, Detail string
			Index        int
		}
	}
	if err := json.Unmarshal([]byte(b), &bp); err != nil || c != 422 || bp.Code != "database_refused" || bp.Detail != "the period is closed" ||
		len(bp.Errors) != 1 || bp.Errors[0].Index != 1 || bp.Errors[0].Code != "database_refused" {
		t.Errorf("batch: %d %s, want 422 database_refused at index 1", c, b)
	}

	// a refusal at COMMIT names no operation: the same 422, with no index
	c, b = rawSend(t, "POST", url+"/batch", `{"operations":[{"resource":"postings","op":"create","body":`+posting(6, 202601, 555)+`}]}`)
	if refused("batch at commit", c, b, "the ledger does not balance"); strings.Contains(b, `"index"`) {
		t.Errorf("a refusal at COMMIT names an operation: %s", b)
	}

	// MCP
	cs := mcpSession(t, url+"/mcp")
	text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/postings"), "control": "create",
		"input": map[string]any{"account": 5, "period": 202512, "amount": 1, "pin": pin}})
	if !strings.Contains(text, `"status":422`) || !strings.Contains(text, "database_refused") || !strings.Contains(text, "the period is closed") {
		t.Errorf("mcp: %s, want 422 database_refused", text)
	}

	if out := logs.String(); strings.Contains(out, pin) || strings.Contains(out, "Failing row") {
		t.Errorf("the log holds the row: %s", out)
	}
	if strings.Contains(b, pin) || strings.Contains(text, pin) {
		t.Error("an answer holds the Secret")
	}
	if c, b := rawSend(t, "GET", url+"/postings", ""); c != 200 || strings.Count(b, `"account"`) != 1 {
		t.Errorf("the postings after the refusals: %d %s, want the one good entry", c, b)
	}
}
