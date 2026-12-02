// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// A claim writes the owner of the row of z0_files, a release clears it and sets released_at, and neither touches a byte.
func TestAClaimAndAReleaseWriteTheRowOfTheFile(t *testing.T) {
	db := newDB(t, storetest.Resources())
	s := newStoreOver(t, db)
	ctx := t.Context()
	files := s.(model.FileStore)
	id, r1 := model.NewID(), model.NewID()
	if err := files.NewFile(ctx, model.FileRow{ID: id, Name: "a.png", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := files.DefaultStorage().Put(ctx, id, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if err := files.StoreFile(ctx, id, 3, "sum"); err != nil {
		t.Fatal(err)
	}
	bytesKept := func(what string) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM z0_file_chunks WHERE file_id = $1`, id).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s: %d chunks of the file, err %v", what, n, err)
		}
	}
	owner := func() (res, rid, field *string, released *time.Time) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT owner_resource, owner_id, owner_field, released_at FROM z0_files WHERE id = $1`, id).Scan(&res, &rid, &field, &released); err != nil {
			t.Fatal(err)
		}
		return
	}
	claim := func(actor string) (ok bool) {
		t.Helper()
		if err := s.Do(ctx, func(tx model.Tx) (err error) {
			ok, err = tx.(model.FileTx).ClaimFile(id, actor, "receipt", r1, "scan", []string{"image/png"}, 10)
			return
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if res, rid, field, rel := owner(); res != nil || rid != nil || field != nil || rel != nil {
		t.Fatal("a stored file has an owner or a release time")
	}
	if !claim("ann") || claim("ann") {
		t.Fatal("the first claim wins and the second does not")
	}
	if res, rid, field, rel := owner(); res == nil || *res != "receipt" || *rid != r1 || *field != "scan" || rel != nil {
		t.Fatalf("after a claim: %v %v %v %v", res, rid, field, rel)
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	release := func(resource, rid, field string) {
		t.Helper()
		if err := s.Do(ctx, func(tx model.Tx) error { return tx.(model.FileTx).ReleaseFile(id, resource, rid, field, at) }); err != nil {
			t.Fatal(err)
		}
	}
	release("receipt", model.NewID(), "scan") // another record's release changes nothing
	release("receipt", r1, "copy")            // nor does another field's
	if res, _, _, rel := owner(); res == nil || rel != nil {
		t.Fatal("a release by one that does not hold the file freed it")
	}
	release("receipt", r1, "scan")
	if res, rid, field, rel := owner(); res != nil || rid != nil || field != nil || rel == nil || !rel.Equal(at) {
		t.Fatalf("after a release: %v %v %v %v", res, rid, field, rel)
	}
	bytesKept("after a release")
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM z0_files WHERE id = $1`, id).Scan(&state); err != nil || state != model.FileStored {
		t.Fatalf("a release changed the state: %q %v", state, err)
	}
	if !claim("ann") { // claimable again; the claim clears released_at
		t.Fatal("a released file is not claimable")
	}
	if _, _, _, rel := owner(); rel != nil {
		t.Fatal("a claim leaves released_at set")
	}
}
