// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// TestTheAppSweepsOldFilesAndCloseStopsIt: an app with a File field runs the sweep every purgeEvery and deletes a file nobody claimed
// for over a day; Close returns, so the job has stopped; an app with no File field starts none.
func TestTheAppSweepsOldFilesAndCloseStopsIt(t *testing.T) {
	t.Parallel()
	tuneOf(t).purgeEvery.Set(10 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	var pool *pgxpool.Pool
	a, err := pgNew(t, []Interface{Claim{}}, append(allowAllSeed([]Interface{Claim{}}), func(c *config) { pool = c.pool })...)
	if err != nil {
		t.Fatal(err)
	}
	rows := a.store.(model.FileStore)
	id := model.NewID()
	// a fresh file, stored, then made 48 hours old: one made old while pending could be doomed by a sweep before StoreFile
	if err := rows.NewFile(t.Context(), model.FileRow{ID: id, Name: "f", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := rows.StoreFile(t.Context(), id, 1, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE z0_files SET created_at = created_at - interval '48 hours' WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(pgtest.Patience)
	for {
		var meta map[string]model.FileMeta
		if err := a.store.Do(t.Context(), func(tx model.Tx) (err error) { meta, err = tx.(model.FileTx).FileMeta([]string{id}); return err }); err != nil {
			t.Fatal(err)
		}
		if len(meta) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sweep did not delete a file of 48 hours")
		}
		time.Sleep(10 * time.Millisecond)
	}
	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("Close did not return: the sweep is still running")
	}
	select {
	case <-a.swept:
	default:
		t.Error("the sweep's channel is open after Close")
	}
	b, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	select {
	case <-b.swept:
	default:
		t.Error("an app with no File field runs a sweep")
	}
}
