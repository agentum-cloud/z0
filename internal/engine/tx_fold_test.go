// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// wrapped is a Tx that wraps another one, as the engine's own wrappers do (it overrides nothing).
type wrapped struct{ model.Tx }

func userStore(t *testing.T) (model.Store, []model.Resource) {
	rs := model.Link([]model.Resource{{Name: "user", Plural: "users", Fields: []model.Field{{Name: "email", Type: model.String, Unique: true, MaxLength: 40}}}})
	return testdb.NewStore(t, rs...), rs
}

// A Tx that wraps another one still reaches InsertIfAbsent: it is a method of model.Tx, not an optional interface a type assertion
// finds only on the PostgreSQL type.
func TestAWrappedTxReachesInsertIfAbsent(t *testing.T) {
	t.Parallel()
	st, rs := userStore(t)
	err := st.Do(t.Context(), func(real model.Tx) error {
		tx := wrapped{real}
		key, err := uniqueKeyOf(rs[0], "")
		if err != nil {
			return err
		}
		a := &absentRun{key: key}
		rec := model.NewRecord(model.Record{"email": "a@x"}, model.Stamp{})
		if err := commitAbsent(t.Context(), tx, rs[0], rec, model.Stamp{}, a); err != nil {
			t.Errorf("commitAbsent through a wrapper: %v", err)
		}
		if !a.made {
			t.Errorf("the record was not made through a wrapper")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Through a wrapper GetForShare still takes the row lock (a write of another transaction waits for the end of this one), and ClaimFile
// still claims the file: both are CALLED here and their effect is asserted.
func TestAWrappedTxGetsForShareAndClaimsAFile(t *testing.T) {
	t.Parallel()
	st, _ := userStore(t)
	ctx := t.Context()
	seed := model.NewRecord(model.Record{"email": "a@x"}, model.Stamp{})
	id := seed["id"].(string)
	if err := st.Do(ctx, func(tx model.Tx) error { return tx.Insert("user", seed) }); err != nil {
		t.Fatal(err)
	}
	files := st.(model.FileStore)
	file := model.NewID()
	if err := files.NewFile(ctx, model.FileRow{ID: file, Name: "a.png", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := files.DefaultStorage().Put(ctx, file, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if err := files.StoreFile(ctx, file, 3, "sum"); err != nil {
		t.Fatal(err)
	}
	locked, release, held := make(chan struct{}, 8), make(chan struct{}), make(chan error, 1)
	go func() {
		held <- st.Do(ctx, func(real model.Tx) error {
			tx := wrapped{real}
			got, ok, err := tx.GetForShare("user", id)
			if err != nil || !ok || got["email"] != "a@x" {
				t.Errorf("GetForShare through a wrapper: %v %v %v", got, ok, err)
			}
			claimed, err := tx.ClaimFile(file, "ann", "user", id, "photo", []string{"image/png"}, 10)
			if err != nil || !claimed {
				t.Errorf("ClaimFile through a wrapper: %v %v", claimed, err)
			}
			select {
			case locked <- struct{}{}:
			default:
			}
			<-release // the share lock is held until here
			return nil
		})
	}()
	<-locked
	other := make(chan error, 1)
	go func() {
		upd := maps.Clone(seed)
		upd["email"] = "b@x"
		other <- st.Do(ctx, func(tx model.Tx) error { return tx.Update("user", upd) })
	}()
	select {
	case err := <-other:
		t.Errorf("a write of the row finished while a wrapped GetForShare held it: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-other:
		if err != nil {
			t.Errorf("the write after the lock ended: %v", err)
		}
	case <-time.After(pgtest.Patience):
		t.Error("the write never finished after the lock ended")
	}
}
