// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// Store.On is the transaction of a write, as Do's is (W6-SA): a SERIALIZABLE transaction the caller opened is read through it, so the outbox,
// which no SERIALIZABLE transaction may read, is refused there (ErrOutboxRead), and it writes (EnqueueAll is no ErrReadOnly). A Tx with write
// false would read the outbox into the caller's SIRead locks and refuse every write.
func TestOnIsTheTransactionOfAWrite(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	ctx := t.Context()
	raw, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Rollback(ctx) }()
	tx := a.st.On(ctx, raw)
	if _, _, err := tx.Get("outbox_message", dead[0]); !errors.Is(err, postgres.ErrOutboxRead) {
		t.Errorf("a get of outbox_message through On: %v, want ErrOutboxRead", err)
	}
	if _, err := tx.List("outbox_message", newest()); !errors.Is(err, postgres.ErrOutboxRead) {
		t.Errorf("a list of outbox_message through On: %v, want ErrOutboxRead", err)
	}
	m := model.Message{Handler: "h", Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: base}}
	if err := tx.EnqueueAll([]model.Message{m}); err != nil {
		t.Errorf("a write through On: %v", err)
	}
}
