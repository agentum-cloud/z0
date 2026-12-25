// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// failDelete is a Storage whose Delete fails while on is set.
type failDelete struct {
	model.Storage
	on atomic.Bool
}

func (f *failDelete) Delete(ctx context.Context, id string) error {
	if f.on.Load() {
		return errors.New("the storage is down")
	}
	return f.Storage.Delete(ctx, id)
}

// RunFileSweep runs the tests of the sweep: it dooms before it deletes, deletes only what it doomed, never touches a held file even
// when a claim races it, and measures the age of a released file from its release.
func RunFileSweep(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := model.Link([]model.Resource{{Name: "receipt", Plural: "receipts", Fields: []model.Field{
		{Name: "scan", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/png"}, Optional: true},
	}}})
	store := mk(t, rs)
	rows := store.(model.FileStore)
	st := &failDelete{Storage: rows.DefaultStorage()}
	// A request's write is run again for two seconds (postgres.RetryBudget); the suite runs beside every other test of the gate on one
	// PostgreSQL, where a write that PostgreSQL cannot serialize may need longer: it has the minute the start of an app has.
	ctx := postgres.WithBudget(t.Context(), time.Minute)
	const day = 24 * time.Hour
	const maxSize = 1 << 10
	png := []byte("\x89PNG\r\n\x1a\n0123456789")

	// file makes a file of age ago: stored, or pending, with its bytes
	file := func(t *testing.T, age time.Duration, state string) string {
		t.Helper()
		id := model.NewID()
		if err := rows.NewFile(ctx, model.FileRow{ID: id, Name: "f", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now().Add(-age)}); err != nil {
			t.Fatal(err)
		}
		size, sum, err := st.Put(ctx, id, bytes.NewReader(png))
		if err != nil {
			t.Fatal(err)
		}
		if state == model.FileStored {
			if err := rows.StoreFile(ctx, id, size, sum); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	var owners sync.Map // file id -> its record id
	// claimOf says whether the claim won. A claim that lost the race is no error (ClaimFile answers false); a write PostgreSQL could not
	// serialize in the budget is, and it is told: it must not pass as a lost claim (t.Error, for a goroutine of the test calls it too).
	claimOf := func(t *testing.T, id string) bool {
		rec := model.NewID()
		err := store.Do(ctx, func(tx model.Tx) error {
			got, err := tx.(model.FileTx).ClaimFile(id, "ann", "receipt", rec, "scan", []string{"image/png"}, maxSize)
			if got {
				owners.Store(id, rec)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
		_, held := owners.Load(id)
		return err == nil && held
	}
	releaseOf := func(t *testing.T, id string, at time.Time) {
		t.Helper()
		rec, _ := owners.Load(id)
		err := store.Do(ctx, func(tx model.Tx) error {
			return tx.(model.FileTx).ReleaseFile(id, "receipt", rec.(string), "scan", at)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// bytes says the storage still has the bytes of id
	bytesOf := func(t *testing.T, id string) bool {
		t.Helper()
		rc, err := st.Open(ctx, id)
		if err == nil {
			_ = rc.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	// there says the row is live (stored: a doomed row is served to nobody) and its bytes are there
	there := func(t *testing.T, id string) bool {
		t.Helper()
		var meta map[string]model.FileMeta
		if err := store.Do(ctx, func(tx model.Tx) (err error) { meta, err = tx.(model.FileTx).FileMeta([]string{id}); return err }); err != nil {
			t.Fatal(err)
		}
		if _, ok := meta[id]; ok && !bytesOf(t, id) {
			t.Fatalf("file %s is live and has no bytes", id)
		}
		_, ok := meta[id]
		return ok
	}
	sweep := func(t *testing.T, maxSize int64) int {
		t.Helper()
		n, err := model.SweepFiles(ctx, rows, st, time.Now(), maxSize)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("UnclaimedStoredIsDeletedAfterTheTTL", func(t *testing.T) { // the row and the chunks go; a younger one stays
		old, young := file(t, day+time.Hour, model.FileStored), file(t, day-time.Hour, model.FileStored)
		sweep(t, maxSize)
		if there(t, old) || bytesOf(t, old) {
			t.Error("a stored file nobody claimed for over 24 hours is still there")
		}
		if !there(t, young) {
			t.Error("a stored file of 23 hours was swept")
		}
	})
	t.Run("ClaimedIsNeverTouched", func(t *testing.T) { // of any age
		id := file(t, 1000*day, model.FileStored)
		if !claimOf(t, id) {
			t.Fatal("the claim failed")
		}
		sweep(t, maxSize)
		if !there(t, id) {
			t.Error("a held file was swept")
		}
		if ids, err := rows.DoomFiles(ctx, time.Now(), time.Now(), 1000); err != nil || contains(ids, id) {
			t.Errorf("the doom returned a held file: %v %v", ids, err)
		}
		if !there(t, id) {
			t.Error("a held file was doomed")
		}
	})
	t.Run("ReleasedAgeStartsAtTheRelease", func(t *testing.T) { // created long before, released 1 hour ago or 25 hours ago
		fresh, aged := file(t, 1000*day, model.FileStored), file(t, 1000*day, model.FileStored)
		for _, id := range []string{fresh, aged} {
			if !claimOf(t, id) {
				t.Fatal("the claim failed")
			}
		}
		releaseOf(t, fresh, time.Now().Add(-time.Hour))
		releaseOf(t, aged, time.Now().Add(-25*time.Hour))
		sweep(t, maxSize)
		if !there(t, fresh) {
			t.Error("a file released an hour ago was swept: its age came from created_at")
		}
		if there(t, aged) || bytesOf(t, aged) {
			t.Error("a file released 25 hours ago is still there")
		}
	})
	t.Run("PendingTTLFollowsMaxSize", func(t *testing.T) { // 24 hours; for a field of 4 GiB at 16 KiB/s, 72 hours and one more
		short, young, long := file(t, day+time.Hour, model.FilePending), file(t, day-time.Hour, model.FilePending), file(t, 30*day, model.FilePending)
		sweep(t, maxSize)
		if err := rows.StoreFile(ctx, short, 1, "x"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a pending upload of 25 hours survived a 24 hour limit: %v", err)
		}
		if err := rows.StoreFile(ctx, young, 18, "x"); err != nil {
			t.Errorf("a pending upload of 23 hours was swept: %v", err)
		}
		if err := rows.StoreFile(ctx, long, 1, "x"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a pending upload of 30 days survived: %v", err)
		}
		youngBig, oldBig := file(t, 30*time.Hour, model.FilePending), file(t, 80*time.Hour, model.FilePending)
		sweep(t, 4<<30)
		if err := rows.StoreFile(ctx, youngBig, 18, "x"); err != nil {
			t.Errorf("a pending upload of 30 hours was swept under a limit of 73: %v", err)
		}
		if err := rows.StoreFile(ctx, oldBig, 1, "x"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a pending upload of 80 hours survived a limit of 73: %v", err)
		}
	})
	t.Run("DoomedIsNotClaimable", func(t *testing.T) {
		id := file(t, 2*day, model.FileStored)
		ids, err := rows.DoomFiles(ctx, time.Now().Add(-day), time.Now().Add(-day), 1000)
		if err != nil || !contains(ids, id) {
			t.Fatalf("the doom missed an old file: %v %v", ids, err)
		}
		if claimOf(t, id) {
			t.Error("a doomed file was claimed")
		}
		if there(t, id) {
			t.Error("a doomed file is served")
		}
		sweep(t, maxSize)
	})
	t.Run("DeleteOnlyWhatTheDoomReturned", func(t *testing.T) { // a row that is not doomed is not deleted by id
		id := file(t, 2*day, model.FileStored)
		gone, err := rows.DeleteDoomed(ctx, []string{id})
		if err != nil || len(gone) != 0 || !there(t, id) {
			t.Fatalf("DeleteDoomed took an undoomed row: %v %v", gone, err)
		}
		sweep(t, maxSize)
	})
	t.Run("StorageDeleteErrorLeavesTheRow", func(t *testing.T) {
		id := file(t, 2*day, model.FileStored)
		st.on.Store(true)
		n, err := model.SweepFiles(ctx, rows, st, time.Now(), maxSize)
		st.on.Store(false)
		if err == nil || n != 0 {
			t.Fatalf("a failing Delete: %d, %v", n, err)
		}
		if !contains(mustDoom(t, rows), id) { // the row is left (doomed), so the next doom returns it again
			t.Error("the row of the failed delete is gone")
		}
		if n := sweep(t, maxSize); n != 1 || bytesOf(t, id) {
			t.Errorf("the next run deleted %d rows and the bytes are %v", n, bytesOf(t, id))
		}
	})
	t.Run("TwoSweepsDeleteEachRowOnce", func(t *testing.T) {
		for range 20 {
			file(t, 2*day, model.FileStored)
		}
		var wg sync.WaitGroup
		var total atomic.Int32
		for range 2 {
			wg.Go(func() {
				n, err := model.SweepFiles(ctx, rows, st, time.Now(), maxSize)
				if err != nil {
					t.Error(err)
				}
				total.Add(int32(n)) // #nosec G115 -- n counts at most the 20 rows of this test
			})
		}
		wg.Wait()
		if total.Load() != 20 {
			t.Errorf("two sweeps deleted %d rows of 20", total.Load())
		}
	})
	t.Run("OneRunDoomsAtMostSweepLimit", func(t *testing.T) {
		for range model.SweepLimit + 1 {
			id := model.NewID()
			if err := rows.NewFile(ctx, model.FileRow{ID: id, Name: "f", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now().Add(-2 * day)}); err != nil {
				t.Fatal(err)
			}
		}
		if n, m := sweep(t, maxSize), sweep(t, maxSize); n != model.SweepLimit || m != 1 { // pending rows of 48 hours
			t.Errorf("the runs deleted %d and %d rows", n, m)
		}
	})
	t.Run("ClaimAgainstSweepNeverLosesBytes", func(t *testing.T) { // 200 races on one file each
		var claimed, swept int
		for range 200 {
			id := file(t, 2*day, model.FileStored)
			var ok bool
			var wg sync.WaitGroup
			wg.Go(func() { ok = claimOf(t, id) })
			wg.Go(func() {
				if _, err := model.SweepFiles(ctx, rows, st, time.Now(), maxSize); err != nil {
					t.Error(err) // not Fatal: this is not the test's goroutine
				}
			})
			wg.Wait()
			if ok {
				claimed++
				if !there(t, id) {
					t.Fatalf("file %s is held and has no bytes", id)
				}
				owners.Delete(id)
				continue
			}
			swept++
			if there(t, id) || bytesOf(t, id) { // a lost claim means the sweep doomed it, and its bytes are gone with it
				t.Fatalf("file %s lost its claim and is still there", id)
			}
		}
		t.Logf("200 races: %d claims won, %d sweeps won", claimed, swept)
	})
}

func contains(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// mustDoom returns what a doom with a cut of the 24 hours finds, doomed rows included.
func mustDoom(t *testing.T, rows model.FileStore) []string {
	t.Helper()
	ids, err := rows.DoomFiles(context.Background(), time.Now().Add(-24*time.Hour), time.Now().Add(-24*time.Hour), model.SweepLimit)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}
