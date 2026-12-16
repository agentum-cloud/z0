// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// batches counts the batches a connection sends.
type batches struct{ n atomic.Int32 }

func (b *batches) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	b.n.Add(1)
	return ctx
}
func (*batches) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (*batches) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData)     {}
func (*batches) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*batches) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

func noteApp(t *testing.T) (*pgxpool.Pool, []model.Resource) {
	t.Helper()
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}}}})
	return newDB(t, rs), rs
}

// Announce rides the next write in the same batch, for that write only: the setting is cleared in the same batch, after the statement, so a
// write with none of its own (and a raw statement after it) finds none, and a new announcement is sent again. A row trigger records what it
// finds at the end of each statement. The setting ends with the transaction. In a read Announce does nothing.
func TestAnnounceRidesTheNextWriteInOneBatch(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // each test of the file adds a trigger
	direct, rs := noteApp(t)
	for _, q := range []string{
		`CREATE TABLE seen (n serial PRIMARY KEY, v text)`,
		`CREATE FUNCTION see() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO seen (v) VALUES (coalesce(current_setting('z0.write', true), '')); RETURN NULL; END $$`,
		`CREATE TRIGGER see AFTER INSERT OR UPDATE ON notes FOR EACH ROW EXECUTE FUNCTION see()`,
	} {
		if _, err := direct.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var seen batches
	s, err := postgres.New(t.Context(), poolOf(t, direct, "", func(c *pgxpool.Config) { c.ConnConfig.Tracer = &seen }), rs)
	if err != nil {
		t.Fatal(err)
	}
	const readWrite = `SELECT current_setting('z0.write', true)`
	var held string // what the transaction holds after the announced write
	var counts [5]int32
	var id2, id3 string
	err = s.DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) error {
		n1 := model.NewRecord(model.Record{"title": "a"}, model.Stamp{})
		n2 := model.NewRecord(model.Record{"title": "b"}, model.Stamp{})
		n3 := model.NewRecord(model.Record{"title": "c"}, model.Stamp{})
		id2, id3 = n2["id"].(string), n3["id"].(string)
		if err := tx.Insert("note", n1); err != nil { // no announcement: no batch
			return err
		}
		counts[0] = seen.n.Load()
		tx.Announce("note", id2, model.OpCreate, "", []string{"title"}, []string{"pin"})
		if err := tx.Insert("note", n2); err != nil {
			return err
		}
		counts[1] = seen.n.Load()
		if err := raw.QueryRow(t.Context(), readWrite).Scan(&held); err != nil {
			return err
		}
		if err := tx.Insert("note", n3); err != nil { // no announcement of its own: the first one is gone, not carried
			return err
		}
		counts[2] = seen.n.Load()
		if err := tx.Insert("note", model.NewRecord(model.Record{"title": "x"}, model.Stamp{})); err != nil {
			return err
		}
		counts[3] = seen.n.Load()
		tx.Announce("note", id3, model.OpPatch, "rename", nil, nil)
		n3["title"] = "e"
		if err := tx.Update("note", n3); err != nil {
			return err
		}
		counts[4] = seen.n.Load()
		_, err := raw.Exec(t.Context(), `UPDATE notes SET title = 'raw' WHERE id = $1`, id3) // a raw statement after the announced write
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	rows, err := direct.Query(t.Context(), `SELECT v FROM seen ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	rows.Close()
	want := []string{"", `{"resource":"note","id":"` + id2 + `","op":"create","action":"","hidden":["title"],"secrets":["pin"]}`, "", "",
		`{"resource":"note","id":"` + id3 + `","op":"patch","action":"rename","hidden":[],"secrets":[]}`, ""}
	if counts != [5]int32{0, 1, 1, 1, 2} || held != "" || !slices.Equal(got, want) {
		t.Errorf("batches after each write %v, held %q, what each write's trigger found %q", counts, held, got)
	}
	// it ends with the transaction
	var after string
	if err := s.DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error {
		return raw.QueryRow(t.Context(), readWrite).Scan(&after)
	}); err != nil || after != "" {
		t.Errorf("the next transaction reads %q, %v", after, err)
	}
	// a read sends nothing and writes nothing
	before := seen.n.Load()
	err = s.View(t.Context(), func(tx model.Tx) error {
		tx.Announce("note", "x", model.OpCreate, "", nil, nil)
		return tx.Insert("note", model.NewRecord(model.Record{"title": "z"}, model.Stamp{}))
	})
	if err != model.ErrReadOnly || seen.n.Load() != before {
		t.Errorf("a write in a read: %v, %d batches more", err, seen.n.Load()-before)
	}
}

// A serialization failure raised inside the batch (the write's statement fails, the setting rode ahead of it) is run again, as the
// failure of any other statement is, even when fn does nothing with the error: keepLatest watches the results of a batch.
func TestASerializationFailureInsideTheBatchIsRunAgain(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	direct, rs := noteApp(t)
	for _, q := range []string{
		`CREATE SEQUENCE once_seq`,
		`CREATE FUNCTION once_fails() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('once_seq') = 1 THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER once_fails BEFORE INSERT ON notes FOR EACH ROW EXECUTE FUNCTION once_fails()`,
	} {
		if _, err := direct.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := postgres.New(t.Context(), direct, rs)
	if err != nil {
		t.Fatal(err)
	}
	n := model.NewRecord(model.Record{"title": "a"}, model.Stamp{})
	runs := 0
	err = s.Do(t.Context(), func(tx model.Tx) error {
		runs++
		tx.Announce("note", n["id"].(string), model.OpCreate, "", nil, nil)
		_ = tx.Insert("note", n) // the error is swallowed: only the watch of the batch can see it
		return nil
	})
	var count int
	if e := direct.QueryRow(t.Context(), `SELECT count(*) FROM notes`).Scan(&count); e != nil || err != nil || runs != 2 || count != 1 {
		t.Errorf("err %v after %d runs, %d records (%v); want nil after 2 and 1", err, runs, count, e)
	}
}

// A serialization failure that PostgreSQL raises AFTER the statement's first row (an AFTER trigger of a create-if-absent, which runs at the
// end of the statement, when the row of the CTE has been read) comes from the rows of the batch, not from its first answer: it is run again
// even when fn swallows the error, so keepLatest watches the rows of a batch, each Next and the close.
func TestASerializationFailureAfterTheFirstRowOfTheBatchIsRunAgain(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Unique: true}}}})
	direct := newDB(t, rs)
	for _, q := range []string{
		`CREATE SEQUENCE after_seq`,
		`CREATE FUNCTION after_fails() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('after_seq') = 1 THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN NULL; END $$`,
		`CREATE TRIGGER after_fails AFTER INSERT ON notes FOR EACH ROW EXECUTE FUNCTION after_fails()`,
	} {
		if _, err := direct.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := postgres.New(t.Context(), direct, rs)
	if err != nil {
		t.Fatal(err)
	}
	key := rs[0].UniqueIndexes()[0]
	n := model.NewRecord(model.Record{"title": "a"}, model.Stamp{})
	runs := 0
	err = s.Do(t.Context(), func(tx model.Tx) error {
		runs++
		tx.Announce("note", n["id"].(string), model.OpCreate, "", nil, nil)
		_, _, _ = tx.InsertIfAbsent("note", n, key) // the error is swallowed: only the watch of the batch's rows can see it
		return nil
	})
	var count int
	if e := direct.QueryRow(t.Context(), `SELECT count(*) FROM notes`).Scan(&count); e != nil || err != nil || runs != 2 || count != 1 {
		t.Errorf("err %v after %d runs, %d records (%v); want nil after 2 and 1", err, runs, count, e)
	}
}

// G4 F6 (c): keepLatest watches a statement of the transaction itself, not only a batch: a 40001 that fn swallows after a QueryRow's Scan, or
// after the Next and Close of the rows of a Query, is run again. (A batch notes its own results too, so these are the paths that no batch covers.)
func TestASerializationFailureOfARowOrRowsIsRunAgain(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	direct, rs := noteApp(t)
	for _, q := range []string{
		`CREATE SEQUENCE row_seq`, `CREATE SEQUENCE rows_seq`,
		`CREATE FUNCTION row_fails() RETURNS int LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('row_seq') = 1 THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN 1; END $$`,
		`CREATE FUNCTION rows_fails() RETURNS SETOF int LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('rows_seq') = 1 THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN NEXT 1; END $$`,
	} {
		if _, err := direct.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := postgres.New(t.Context(), direct, rs)
	if err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(raw pgx.Tx){
		"a row": func(raw pgx.Tx) {
			var n int
			_ = raw.QueryRow(t.Context(), `SELECT row_fails()`).Scan(&n) // swallowed
		},
		"rows": func(raw pgx.Tx) {
			rows, err := raw.Query(t.Context(), `SELECT rows_fails()`)
			if err != nil {
				return // noted by Query itself: the case is then not about Next and Close
			}
			for rows.Next() { // swallowed: the error is Err()'s
			}
			rows.Close()
		},
	} {
		runs := 0
		err := s.DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error {
			runs++
			run(raw)
			return nil
		})
		if err != nil || runs != 2 {
			t.Errorf("%s: err %v after %d runs, want nil after 2", name, err, runs)
		}
	}
}
