// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// RunFileClaim runs the tests of the claim: the record that names a file claims it in its own write, one owner at a time, one answer
// for every refusal, and a release frees the file without deleting a byte.
func RunFileClaim(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	receipt := model.Resource{Name: "receipt", Plural: "receipts", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "scan", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/png"}, Optional: true},
		{Name: "copy", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/png", "image/gif"}, Optional: true},
		{Name: "photo", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/jpeg"}, Optional: true},
		{Name: "tiny", Type: model.File, MaxSize: 10, Accept: []string{"image/png"}, Optional: true},
	}, Hook: func(_ context.Context, _ model.Request, rec map[string]any) error {
		if rec["title"] == "refuse" {
			return errors.New("the hook refuses")
		}
		return nil
	}}
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "receipt_id", Type: model.Ref, Target: "receipt"}}}
	rs := model.Link([]model.Resource{receipt, folder})
	store := mk(t, rs)
	rows := store.(model.FileStore)
	h, err := rest.Handler(rs, store, rest.WithFiles(rows.DefaultStorage(), rows))
	if err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\n0123456789")
	upload := func(actor string) string { // a stored file of actor
		req := httptest.NewRequest("POST", "/receipts/scan/upload", bytes.NewReader(png))
		req.Header.Set("Content-Type", "image/png")
		w := httptest.NewRecorder()
		as(h, actor).ServeHTTP(w, req)
		r := reply{}
		_ = jsonv2.Unmarshal(w.Body.Bytes(), &r.rec)
		if w.Code != 201 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
		return r.rec["id"].(string)
	}
	create := func(actor, body string) reply { return call(as(h, actor), "POST", "/receipts", body) }
	named := func(id string) string { return fmt.Sprintf(`{"title":"t","scan":%q}`, id) }
	// held says the file is owned: no other record claims it
	held := func(t *testing.T, id string) {
		t.Helper()
		if r := create("ann", named(id)); r.code != 400 {
			t.Errorf("file %s is claimable: %d %s", id, r.code, r.body)
		}
	}
	// free says the file is claimable again by its uploader, and claims it
	free := func(t *testing.T, id string) reply {
		t.Helper()
		r := create("ann", named(id))
		if r.code != 201 {
			t.Errorf("file %s is not claimable: %d %s", id, r.code, r.body)
		}
		return r
	}
	etag := func(v any) string { return fmt.Sprintf(`"%d"`, int(v.(float64))) } // the version of a record answered
	idOf := func(r reply) string { id, _ := r.rec["id"].(string); return id }

	t.Run("CreateClaims", func(t *testing.T) { // the claim of a file by its uploader; one owner: a second record cannot claim it
		id := upload("ann")
		if r := create("ann", named(id)); r.code != 201 {
			t.Fatalf("%d %s", r.code, r.body)
		}
		held(t, id)
	})
	t.Run("OneAnswerForEveryRefusal", func(t *testing.T) { // another's file, a held one, a pending one and an absent one: the same 400 at /scan
		other, heldFile, absent := upload("bob"), upload("ann"), model.NewID()
		create("ann", named(heldFile))
		pending := model.NewID()
		if err := rows.NewFile(t.Context(), model.FileRow{ID: pending, Name: "p", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		var want string
		for what, id := range map[string]string{"another's": other, "held": heldFile, "pending": pending, "absent": absent} {
			r := create("ann", named(id))
			errs, _ := r.rec["errors"].([]any)
			if r.code != 400 || r.rec["code"] != "invalid_record" || len(errs) != 1 {
				t.Fatalf("%s: %d %s", what, r.code, r.body)
			}
			e := errs[0].(map[string]any)
			if e["field"] != "/scan" || e["code"] != "file_unavailable" {
				t.Errorf("%s: the fault is %v", what, e)
			}
			if want == "" {
				want = r.body
			} else if r.body != want {
				t.Errorf("%s answers another body: %s, not %s", what, r.body, want)
			}
		}
	})
	t.Run("DoomedFileAnswersTheOneRefusal", func(t *testing.T) { // the sweep doomed it: the claim is the same 400, and nothing is held
		id := upload("ann")
		cut := time.Now().Add(time.Second)
		if ids, err := rows.DoomFiles(t.Context(), cut, cut, 1000); err != nil || !slices.Contains(ids, id) {
			t.Fatalf("the doom missed the file: %v %v", ids, err)
		}
		r := create("ann", named(id))
		errs, _ := r.rec["errors"].([]any)
		if r.code != 400 || len(errs) != 1 || errs[0].(map[string]any)["code"] != "file_unavailable" {
			t.Errorf("a doomed file: %d %s", r.code, r.body)
		}
	})
	t.Run("SixteenCreatesOneWins", func(t *testing.T) {
		id := upload("ann")
		var wg sync.WaitGroup
		codes := make([]int, 16)
		for i := range codes {
			wg.Go(func() { codes[i] = create("ann", named(id)).code })
		}
		wg.Wait()
		wins := 0
		for _, c := range codes {
			if c == 201 {
				wins++
			} else if c != 400 {
				t.Errorf("a loser answered %d", c)
			}
		}
		if wins != 1 {
			t.Errorf("%d claims of one file won: %v", wins, codes)
		}
	})
	t.Run("PatchReplaceAndNullRelease", func(t *testing.T) {
		a, b := upload("ann"), upload("ann")
		rec := free(t, a)
		path := "/receipts/" + idOf(rec)
		p := call(as(h, "ann"), "PATCH", path, fmt.Sprintf(`{"scan":%q}`, b), "Content-Type", "application/merge-patch+json", "If-Match", etag(rec.rec["version"]))
		if p.code != 200 {
			t.Fatalf("patch to another file: %d %s", p.code, p.body)
		}
		held(t, b)
		bytesOf := func(what string, rec reply) { // a release keeps the bytes: the file is read back whole under its own checksum
			t.Helper()
			d := call(as(h, "ann"), "GET", "/receipts/"+idOf(rec)+"/scan/download", "")
			sum := sha256.Sum256(png)
			if d.code != 200 || d.body != string(png) || d.hdr.Get("ETag") != `"`+hex.EncodeToString(sum[:])+`"` {
				t.Errorf("%s: the released file reads back %d %q %v", what, d.code, d.body, d.hdr.Get("ETag"))
			}
		}
		bytesOf("replaced by the patch", free(t, a)) // a was released by the patch
		if r := call(as(h, "ann"), "PATCH", path, `{"scan":null}`, "Content-Type", "application/merge-patch+json", "If-Match", etag(p.rec["version"])); r.code != 200 {
			t.Fatalf("patch to null: %d %s", r.code, r.body)
		}
		bytesOf("cleared by the null", free(t, b)) // b was released by the null
	})
	t.Run("TheClaimingFieldKeepsItsOwnLimits", func(t *testing.T) { // a file is claimed only by a field that takes its type and its size
		id := upload("ann") // a 18 byte image/png, made for scan
		for _, tc := range []struct {
			field string
			ok    bool
		}{{"photo", false}, {"tiny", false}, {"copy", true}} {
			field, ok := tc.field, tc.ok
			r := create("ann", fmt.Sprintf(`{"title":"t",%q:%q}`, field, id))
			if ok != (r.code == 201) || !ok && r.code != 400 {
				t.Fatalf("a claim by %s answered %d %s", field, r.code, r.body)
			}
			if errs, _ := r.rec["errors"].([]any); !ok && (len(errs) != 1 || errs[0].(map[string]any)["code"] != "file_unavailable") {
				t.Errorf("%s: %s", field, r.body)
			}
			if !ok {
				if r := create("ann", named(id)); r.code != 201 { // still unclaimed: its own field takes it
					t.Fatalf("after the refusal by %s the file is not free: %d %s", field, r.code, r.body)
				} else if d := call(as(h, "ann"), "DELETE", "/receipts/"+idOf(r), "", "If-Match", etag(r.rec["version"])); d.code != 204 {
					t.Fatal(d.body)
				} // a soft delete keeps the claim: use a new file for the next field
				id = upload("ann")
			}
		}
		held(t, id) // the copy field holds it: a second record is refused
	})
	t.Run("TheAnswerShowsTheMetadata", func(t *testing.T) { // a File field is {id, name, size, content_type, sha256} in every answer; a record with no file has no member
		id := upload("ann")
		sum := sha256.Sum256(png)
		want := map[string]any{"id": id, "size": float64(len(png)), "content_type": "image/png", "sha256": hex.EncodeToString(sum[:])}
		check := func(what string, rec map[string]any) {
			t.Helper()
			got, _ := rec["scan"].(map[string]any)
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s: scan.%s is %v, not %v (%v)", what, k, got[k], v, rec["scan"])
				}
			}
			if _, has := got["name"]; !has || len(got) != 5 {
				t.Errorf("%s: scan holds %v", what, got)
			}
		}
		r := create("ann", named(id))
		check("create", r.rec)
		if rec := call(as(h, "ann"), "GET", "/receipts/"+idOf(r), ""); rec.code != 200 {
			t.Fatal(rec.body)
		} else {
			check("get", rec.rec)
		}
		if rec := call(as(h, "ann"), "GET", "/receipts/"+idOf(r), "", "Accept", "application/vnd.z0+json"); rec.code != 200 {
			t.Fatal(rec.body)
		} else {
			check("hypermedia get", rec.rec)
		}
		page := call(as(h, "ann"), "GET", "/receipts?limit=100", "")
		found := false
		for _, it := range page.rec["items"].([]any) {
			if m := it.(map[string]any); m["id"] == idOf(r) {
				found = true
				check("list", m)
			}
		}
		if !found {
			t.Error("the record is not in the list")
		}
		if p := call(as(h, "ann"), "PATCH", "/receipts/"+idOf(r), `{"title":"u"}`, "If-Match", etag(r.rec["version"])); p.code != 200 {
			t.Fatal(p.body)
		} else {
			check("patch", p.rec)
		}
		plain := create("ann", `{"title":"none"}`)
		if _, has := plain.rec["scan"]; plain.code != 201 || has {
			t.Errorf("a record with no file has the member: %d %s", plain.code, plain.body)
		}
		got := call(as(h, "ann"), "GET", "/receipts/"+idOf(plain), "")
		if _, has := got.rec["scan"]; got.code != 200 || has {
			t.Errorf("the get of a record with no file has the member: %d %s", got.code, got.body)
		}
	})
	t.Run("AnEmbeddedTargetAndABatchResultShowTheMetadata", func(t *testing.T) {
		id := upload("ann")
		r := create("ann", named(id))
		f := call(as(h, "ann"), "POST", "/folders", fmt.Sprintf(`{"receipt_id":%q}`, idOf(r)))
		if f.code != 201 {
			t.Fatalf("folder: %d %s", f.code, f.body)
		}
		isMeta := func(what string, v any) {
			t.Helper()
			m, _ := v.(map[string]any)
			if m["id"] != id || m["content_type"] != "image/png" || m["sha256"] == nil || m["size"] != float64(len(png)) {
				t.Errorf("%s shows %v, not the metadata of file %s", what, v, id)
			}
		}
		g := call(as(h, "ann"), "GET", "/folders/"+idOf(f)+"?expand=receipt", "", "Accept", "application/vnd.z0+json")
		emb, _ := g.rec["_embedded"].(map[string]any)
		target, _ := emb["receipt"].(map[string]any)
		isMeta("an embedded target of a get", target["scan"])
		page := call(as(h, "ann"), "GET", "/folders?expand=receipt&limit=100", "", "Accept", "application/vnd.z0+json")
		items, _ := page.rec["_items"].([]any)
		if len(items) == 0 {
			t.Fatalf("the list is empty: %d %s", page.code, page.body)
		}
		for _, it := range items {
			emb, _ := it.(map[string]any)["_embedded"].(map[string]any)
			target, _ := emb["receipt"].(map[string]any)
			isMeta("an embedded target of a list", target["scan"])
		}
		id2 := upload("ann")
		b := call(as(h, "ann"), "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"receipts","op":"create","body":{"title":"b","scan":%q}},{"resource":"receipts","op":"patch","id":%q,"if_match":1,"body":{"title":"p"}}]}`, id2, idOf(r)))
		results, _ := b.rec["results"].([]any)
		if b.code != 200 || len(results) != 2 {
			t.Fatalf("batch: %d %s", b.code, b.body)
		}
		for i, want := range []string{id2, id} {
			rec, _ := results[i].(map[string]any)["record"].(map[string]any)
			m, _ := rec["scan"].(map[string]any)
			if m["id"] != want || m["content_type"] != "image/png" || m["sha256"] == nil {
				t.Errorf("result %d of a batch shows %v, not the metadata of file %s", i, rec["scan"], want)
			}
		}
	})
	t.Run("RefusedWriteClaimsNothing", func(t *testing.T) {
		id := upload("ann")
		if r := create("ann", fmt.Sprintf(`{"title":"refuse","scan":%q}`, id)); r.code == 201 {
			t.Fatalf("the hook did not refuse: %s", r.body)
		}
		free(t, id)
	})
	t.Run("BatchOfTwoNamingOneFileFailsWhole", func(t *testing.T) {
		id := upload("ann")
		op := fmt.Sprintf(`{"resource":"receipts","op":"create","body":{"title":"b","scan":%q}}`, id)
		if r := call(as(h, "ann"), "POST", "/batch", `{"operations":[`+op+`,`+op+`]}`); r.code != 400 {
			t.Fatalf("%d %s", r.code, r.body)
		}
		free(t, id) // the first of the two did not keep its claim
	})
	t.Run("SoftDeleteKeepsTheClaimRestoreBringsItBack", func(t *testing.T) {
		id := upload("ann")
		rec := free(t, id)
		path := "/receipts/" + idOf(rec)
		if r := call(as(h, "ann"), "DELETE", path, "", "If-Match", etag(rec.rec["version"])); r.code != 204 {
			t.Fatalf("delete: %d %s", r.code, r.body)
		}
		held(t, id)
		if r := call(as(h, "ann"), "POST", path+"/restore", "", "If-Match", `"2"`); r.code != 200 {
			t.Fatalf("restore: %d %s", r.code, r.body)
		}
		held(t, id)
	})
}
