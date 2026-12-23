// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// A 40001 raised by the INSERT of an outbox row is retried like one of any other statement of the write: the write commits once, with one
// row per message, and the error never reaches the caller. The trigger fails the first INSERT only (a sequence is not rolled back).
func TestASerializationFailureAtTheOutboxInsertIsRetried(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	db := newDB(t, Resources())
	if _, err := db.Exec(t.Context(), `CREATE SEQUENCE outbox_fail_once;
		CREATE FUNCTION outbox_fail_once_fn() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('outbox_fail_once') = 1 THEN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER outbox_fail_once BEFORE INSERT ON z0_outbox FOR EACH ROW EXECUTE FUNCTION outbox_fail_once_fn()`); err != nil {
		t.Fatal(err)
	}
	s := newStoreOver(t, db)
	runs := 0
	err := s.Do(t.Context(), func(tx model.Tx) error {
		runs++
		for _, h := range []string{"h", "g"} {
			m := model.Message{Handler: h, Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: time.Now()}}
			if err := tx.EnqueueAll([]model.Message{m}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || runs != 2 {
		t.Fatalf("%d runs, err %v; want 2 runs (the first fails at its INSERT) and no error", runs, err)
	}
	var n int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d rows, %v; want 2, one per handler, written once", n, err)
	}
}
