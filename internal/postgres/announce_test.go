// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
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

// Announce rides the next write in the same batch, for that write only: the next write with none of its own clears the setting (one batch),
// and those after it send nothing; a new announcement is sent again. The setting is what the trigger reads, and it ends with the
// transaction. In a read it does nothing.
func TestAnnounceRidesTheNextWriteInOneBatch(t *testing.T) {
	direct, rs := noteApp(t)
	var seen batches
	s, err := postgres.New(t.Context(), poolOf(t, direct, "", func(c *pgxpool.Config) { c.ConnConfig.Tracer = &seen }), rs)
	if err != nil {
		t.Fatal(err)
	}
	const readWrite = `SELECT current_setting('z0.write', true)`
	read := func(raw pgx.Tx) string {
		t.Helper()
		var v string
		if err := raw.QueryRow(t.Context(), readWrite).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var got [3]string
	var counts [5]int32
	var id2, id3 string
	err = s.DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) error {
		n1 := model.NewRecord(model.Record{"title": "a"}, model.Stamp{})
		n2 := model.NewRecord(model.Record{"title": "b"}, model.Stamp{})
		n3 := model.NewRecord(model.Record{"title": "c"}, model.Stamp{})
		id2, id3 = n2["id"].(string), n3["id"].(string)
		if err := tx.Insert("note", n1); err != nil { // no announcement, none sent before: no batch
			return err
		}
		counts[0] = seen.n.Load()
		tx.Announce("note", id2, model.OpCreate, "", []string{"title"})
		if err := tx.Insert("note", n2); err != nil {
			return err
		}
		got[0], counts[1] = read(raw), seen.n.Load()
		if err := tx.Insert("note", n3); err != nil { // no announcement of its own: the first one is gone, not carried
			return err
		}
		got[1], counts[2] = read(raw), seen.n.Load()
		if err := tx.Insert("note", model.NewRecord(model.Record{"title": "x"}, model.Stamp{})); err != nil { // nothing to clear any more
			return err
		}
		counts[3] = seen.n.Load()
		tx.Announce("note", id3, model.OpPatch, "rename", nil)
		n3["title"] = "e"
		if err := tx.Update("note", n3); err != nil {
			return err
		}
		got[2], counts[4] = read(raw), seen.n.Load()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [3]string{`{"resource":"note","id":"` + id2 + `","op":"create","action":"","hidden":["title"]}`, "",
		`{"resource":"note","id":"` + id3 + `","op":"patch","action":"rename","hidden":[]}`}
	if counts != [5]int32{0, 1, 2, 2, 3} || got != want {
		t.Errorf("batches after each write %v, settings %q", counts, got)
	}
	// it ends with the transaction
	var after string
	if err := s.DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error { after = read(raw); return nil }); err != nil || after != "" {
		t.Errorf("the next transaction reads %q, %v", after, err)
	}
	// a read sends nothing and writes nothing
	before := seen.n.Load()
	err = s.View(t.Context(), func(tx model.Tx) error {
		tx.Announce("note", "x", model.OpCreate, "", nil)
		return tx.Insert("note", model.NewRecord(model.Record{"title": "z"}, model.Stamp{}))
	})
	if err != model.ErrReadOnly || seen.n.Load() != before {
		t.Errorf("a write in a read: %v, %d batches more", err, seen.n.Load()-before)
	}
}

// A serialization failure raised inside the batch (the write's statement fails, the setting rode ahead of it) is run again, as the
// failure of any other statement is, even when fn does nothing with the error: keepLatest watches the results of a batch.
func TestASerializationFailureInsideTheBatchIsRunAgain(t *testing.T) {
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
		tx.Announce("note", n["id"].(string), model.OpCreate, "", nil)
		_ = tx.Insert("note", n) // the error is swallowed: only the watch of the batch can see it
		return nil
	})
	var count int
	if e := direct.QueryRow(t.Context(), `SELECT count(*) FROM notes`).Scan(&count); e != nil || err != nil || runs != 2 || count != 1 {
		t.Errorf("err %v after %d runs, %d records (%v); want nil after 2 and 1", err, runs, count, e)
	}
}
