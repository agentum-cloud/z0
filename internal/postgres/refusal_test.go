// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgconn"
)

const pinText = "s3cr3t-PIN-42"

// refusalStore is a store over a table `acct` (n, a Secret pin) with the rules of an app: a CHECK, a trigger that refuses 7 in its own
// words, a trigger that raises another class and puts the row in the Detail, and one that fails with 40001 the first time it sees 5.
func refusalStore(t *testing.T) *postgres.Store {
	t.Helper()
	rs := model.Link([]model.Resource{{Name: "acct", Plural: "accts", Fields: []model.Field{
		{Name: "n", Type: model.Int}, {Name: "pin", Type: model.String, Secret: true}}}})
	pgtest.Own(t) // the rules below change the schema
	pool := newDB(t, rs)
	for _, s := range []string{
		`ALTER TABLE accts ADD CONSTRAINT n_positive CHECK (n > 0)`,
		`CREATE SEQUENCE tries`,
		`CREATE SEQUENCE commit_tries`,
		`CREATE FUNCTION rules() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		   IF NEW.n = 7 THEN RAISE EXCEPTION 'seven is closed' USING DETAIL = NEW.pin, HINT = NEW.pin; END IF;
		   IF NEW.n = 8 THEN RAISE EXCEPTION 'eight is broken' USING ERRCODE = 'XX000', DETAIL = NEW.pin; END IF;
		   IF NEW.n = 10 THEN RAISE EXCEPTION 'overlap' USING ERRCODE = '23P01', DETAIL = NEW.pin; END IF;
		   IF NEW.n = 11 THEN RAISE EXCEPTION 'no name' USING ERRCODE = '23514'; END IF;
		   IF NEW.n = 13 THEN RAISE EXCEPTION 'a rule of a plugin' USING ERRCODE = 'Z0X01', DETAIL = NEW.pin; END IF;
		   IF NEW.n = 5 AND nextval('tries') = 1 THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF;
		   RETURN NEW; END $$`,
		`CREATE TRIGGER rules BEFORE INSERT OR UPDATE ON accts FOR EACH ROW EXECUTE FUNCTION rules()`,
		`CREATE FUNCTION balanced() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		   IF NEW.n = 9 THEN RAISE EXCEPTION 'the ledger does not balance' USING DETAIL = NEW.pin; END IF;
		   IF NEW.n = 12 AND nextval('commit_tries') = 1 THEN RAISE EXCEPTION 'serialize at commit' USING ERRCODE = '40001'; END IF;
		   RETURN NEW; END $$`,
		`CREATE CONSTRAINT TRIGGER balanced AFTER INSERT ON accts DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION balanced()`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	store.Keys = sealKeys
	return store
}

func insertAcct(t *testing.T, store *postgres.Store, i, n int) (calls int, err error) {
	t.Helper()
	rec := model.StampCreate(model.Record{"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "n": json.Number(strconv.Itoa(n)), "pin": pinText}, model.Stamp{})
	err = store.Do(t.Context(), func(tx model.Tx) error { calls++; return tx.Insert("acct", rec) })
	return calls, err
}

// A CHECK (23514) and a RAISE EXCEPTION (P0001) are a DatabaseRefusal that says the name of the constraint or the author's text and
// nothing of the row (PostgreSQL's Detail of a 23514 holds every column, a Secret too), and that still unwraps to the database's error.
func TestADatabaseRefusalSaysTheRuleAndNeverTheRow(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	for i, c := range []struct {
		n    int
		msg  string
		code string
	}{{-1, "n_positive", "23514"}, {7, "seven is closed", "P0001"}} {
		_, err := insertAcct(t, store, i, c.n)
		dr, ok := errors.AsType[*model.DatabaseRefusal](err)
		if !ok || dr.Msg != c.msg {
			t.Fatalf("n=%d: %v, want a DatabaseRefusal %q", c.n, err, c.msg)
		}
		pe, ok := errors.AsType[*pgconn.PgError](err)
		if !ok || pe.Code != c.code {
			t.Fatalf("n=%d: the refusal does not unwrap to the PgError %s: %v", c.n, c.code, err)
		}
		if pe.Detail == "" || strings.Contains(pe.Detail, pinText) { // the pin is sealed at rest: the row PostgreSQL quotes holds its seal
			t.Errorf("n=%d: the Detail %q of PostgreSQL holds no row, or the pin in clear", c.n, pe.Detail)
		}
		if strings.Contains(dr.Error()+dr.Msg, pinText) || strings.Contains(dr.Error()+dr.Msg, pe.Detail) {
			t.Errorf("n=%d: the refusal holds the row: %q", c.n, dr.Error())
		}
	}
}

// A RAISE of a plugin's rule with an SQLSTATE of the class Z0 (Plugin.SQL, ruling 4 of 18.8-P1b) is a DatabaseRefusal that keeps its code,
// which the plugin reads, and its message, never its Detail; Refusal maps it on the error of a transaction the plugin ran itself (Serializable),
// and leaves an error of contention as it is.
func TestAZ0ClassRaiseIsARefusalWithItsCode(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	_, err := insertAcct(t, store, 1, 13)
	dr, ok := errors.AsType[*model.DatabaseRefusal](err)
	if !ok || dr.Code != "Z0X01" || dr.Msg != "a rule of a plugin" || strings.Contains(dr.Error(), pinText) {
		t.Fatalf("a Z0 raise: %v, want a DatabaseRefusal of code Z0X01", err)
	}
	if _, ok := errors.AsType[*model.DatabaseRefusal](postgres.Refusal(&pgconn.PgError{Code: "Z0X02", Message: "m"})); !ok {
		t.Error("Refusal does not map a Z0 error of a plugin's own transaction")
	}
	if err := postgres.Refusal(model.ErrContention); !errors.Is(err, model.ErrContention) {
		t.Errorf("Refusal changed contention: %v", err)
	}
	if _, ok := errors.AsType[*model.DatabaseRefusal](postgres.Refusal(&pgconn.PgError{Code: "XX000"})); ok {
		t.Error("Refusal maps another class")
	}
}

// Every other class stays the database's own error: no DatabaseRefusal, so the API answers 500.
func TestAnotherClassOfErrorIsNotARefusal(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	_, err := insertAcct(t, store, 1, 8) // XX000 raised by the trigger
	if _, ok := errors.AsType[*model.DatabaseRefusal](err); ok || err == nil {
		t.Errorf("XX000: %v, want the plain error", err)
	}
	rec := model.StampCreate(model.Record{"id": "00000000-0000-4000-8000-000000000002", "n": json.Number("1"), "pin": nil}, model.Stamp{})
	err = store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("acct", rec) }) // 23502, a NOT NULL
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23502" {
		t.Fatalf("a NULL pin: %v, want 23502", err)
	}
	if _, ok := errors.AsType[*model.DatabaseRefusal](err); ok {
		t.Errorf("23502 is a refusal: %v", err)
	}
}

// A refusal does not touch the retry rule: a 40001 raised in the transaction runs it again and it commits; a refusal runs once.
func TestARetriedTransactionStillRetries(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	calls, err := insertAcct(t, store, 1, 5) // the trigger fails the first run with 40001
	if err != nil || calls != 2 {
		t.Errorf("40001 once: %d runs, %v, want 2 runs and no error", calls, err)
	}
	if calls, err := insertAcct(t, store, 2, 0); err == nil || calls != 1 { // a refusal is not run again
		t.Errorf("n=0: %d runs, %v, want one run and a refusal", calls, err)
	}
}

// A rule that refuses at COMMIT (a deferred constraint trigger: a ledger that must balance over the rows of a transaction) is the same
// refusal; a 40001 raised at COMMIT is still run again and not mapped.
func TestARefusalAtCommitIsARefusal(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	calls, err := insertAcct(t, store, 1, 9)
	if dr, ok := errors.AsType[*model.DatabaseRefusal](err); !ok || dr.Msg != "the ledger does not balance" || calls != 1 {
		t.Errorf("deferred P0001: %d runs, %v, want one run and a refusal", calls, err)
	} else if strings.Contains(dr.Error(), pinText) {
		t.Errorf("the refusal holds the row: %v", dr)
	}
	calls, err = insertAcct(t, store, 2, 12) // the first COMMIT fails with 40001, the second passes
	if err != nil || calls != 2 {
		t.Errorf("40001 at commit: %d runs, %v, want 2 runs and no error", calls, err)
	}
}

// A 23P01 that is still there on the second run is a ConflictError (the API answers 409 as for a unique index), not a refusal, and it
// still unwraps to the database's error; a 23514 with no constraint name says the message of its author.
func TestAFinal23P01IsAConflict(t *testing.T) {
	t.Parallel()
	store := refusalStore(t)
	calls, err := insertAcct(t, store, 1, 10)
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23P01" || calls != 2 {
		t.Errorf("23P01: %d runs, %v, want 2 runs and the PgError", calls, err)
	}
	if !errors.Is(err, model.ErrConflict) {
		t.Errorf("23P01 is no conflict: %v", err)
	}
	if _, ok := errors.AsType[*model.DatabaseRefusal](err); ok {
		t.Errorf("23P01 is a refusal: %v", err)
	}
	_, err = insertAcct(t, store, 2, 11)
	if dr, ok := errors.AsType[*model.DatabaseRefusal](err); !ok || dr.Msg != "no name" {
		t.Errorf("a 23514 with no constraint: %v, want a refusal with the message", err)
	}
}
