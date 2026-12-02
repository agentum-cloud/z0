// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A release clears the owner and stamps released_at, keeps the bytes, and a claim clears the stamp (the rows of z0_files, as in PostgreSQL).
func TestAReleaseStampsTheFileAndKeepsItsBytes(t *testing.T) {
	s := New(model.Resource{Name: "Known"}).(*memStore)
	ctx := t.Context()
	id := model.NewID()
	if err := s.NewFile(ctx, model.FileRow{ID: id, Name: "a.png", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DefaultStorage().Put(ctx, id, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if err := s.StoreFile(ctx, id, 3, "sum"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	do := func(f func(model.FileTx) error) {
		t.Helper()
		if err := s.Do(ctx, func(tx model.Tx) error { return f(tx.(model.FileTx)) }); err != nil {
			t.Fatal(err)
		}
	}
	do(func(tx model.FileTx) error {
		ok, err := tx.ClaimFile(id, "ann", "receipt", "r1", "scan", []string{"image/png"}, 10)
		if !ok {
			t.Fatal("the claim failed")
		}
		return err
	})
	row := func() fileRow { return *s.fileRows().rows[id] }
	if r := row(); r.owner == nil || !r.released.IsZero() {
		t.Fatalf("after a claim: %+v", r)
	}
	do(func(tx model.FileTx) error { return tx.ReleaseFile(id, "receipt", "r2", "scan", at) }) // another record's release changes nothing
	if r := row(); r.owner == nil {
		t.Fatal("a release by one that does not hold the file freed it")
	}
	do(func(tx model.FileTx) error { return tx.ReleaseFile(id, "receipt", "r1", "scan", at) })
	if r := row(); r.owner != nil || !r.released.Equal(at) || r.state != model.FileStored {
		t.Fatalf("after a release: %+v", r)
	}
	if body, err := s.DefaultStorage().Open(ctx, id); err != nil {
		t.Fatalf("a release lost the bytes: %v", err)
	} else {
		_ = body.Close()
	}
	do(func(tx model.FileTx) error {
		ok, err := tx.ClaimFile(id, "ann", "receipt", "r3", "scan", []string{"image/png"}, 10)
		if !ok {
			t.Fatal("a released file is not claimable")
		}
		return err
	})
	if r := row(); !r.released.IsZero() {
		t.Fatal("a claim leaves released_at set")
	}
}
