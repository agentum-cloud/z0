// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// RunFileServe runs the tests of the download and the open of a File field: the bytes come only to who can read the record, under the
// stored type, with the headers that keep a browser from running them.
func RunFileServe(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "owner", Type: model.String, MaxLength: 20, Filter: true},
		{Name: "scan", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/png", "application/pdf", "image/svg+xml"}, Optional: true},
	}, Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Actor == "" {
			return model.Deny(), nil
		}
		return model.Allow(model.CondEq("owner", req.Actor)), nil
	}}
	rs := model.Link([]model.Resource{doc})
	store := mk(t, rs)
	rows := store.(model.FileStore)
	h, err := rest.Handler(rs, store, rest.WithFiles(rows.DefaultStorage(), rows))
	if err != nil {
		t.Fatal(err)
	}
	ann, bob := as(h, "ann"), as(h, "bob")
	body := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("0123456789"), 10)...)
	sum := sha256.Sum256(body)
	hexSum := hex.EncodeToString(sum[:])
	// stored makes a record of ann that holds a file of the given type and name, and answers the record id and the file id
	stored := func(t *testing.T, ct, name string) (string, string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/docs/scan/upload", bytes.NewReader(body))
		req.Header.Set("Content-Type", ct)
		req.Header.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
		w := httptest.NewRecorder()
		ann.ServeHTTP(w, req)
		if w.Code != 201 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
		up := map[string]any{}
		_ = jsonv2.Unmarshal(w.Body.Bytes(), &up)
		fid := up["id"].(string)
		r := mustCreate(t, ann, "docs", fmt.Sprintf(`{"owner":"ann","scan":%q}`, fid))
		return r.rec["id"].(string), fid
	}
	get := func(who http.Handler, method, path string, hdr ...string) reply {
		return call(who, method, path, "", hdr...)
	}
	want := func(t *testing.T, r reply, code int) {
		t.Helper()
		if r.code != code {
			t.Fatalf("%d, want %d: %s", r.code, code, r.body)
		}
	}

	headers := func(t *testing.T, r reply, disposition string) { // of every answer that sends the bytes, and of its HEAD
		t.Helper()
		for k, v := range map[string]string{
			"Content-Type": "image/png", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "sandbox; default-src 'none'",
			"Cache-Control": "private", "ETag": `"` + hexSum + `"`, "Content-Disposition": disposition,
		} {
			if got := r.hdr.Get(k); got != v {
				t.Errorf("%s is %q, want %q", k, got, v)
			}
		}
		if !strings.Contains(strings.Join(r.hdr.Values("Vary"), ","), "Authorization") {
			t.Errorf("Vary is %q", r.hdr.Get("Vary"))
		}
	}
	t.Run("OwnerDownloads", func(t *testing.T) {
		id, _ := stored(t, "image/png", "scan one.png")
		r := get(ann, "GET", "/docs/"+id+"/scan/download")
		want(t, r, 200)
		if r.body != string(body) {
			t.Errorf("the bytes differ: %d bytes", len(r.body))
		}
		headers(t, r, `attachment; filename="scan one.png"`)
	})
	t.Run("HiddenIsAbsent", func(t *testing.T) { // a reader the rule hides the record from gets the answer of a record that is not there
		id, _ := stored(t, "image/png", "a.png")
		hidden, absent := get(bob, "GET", "/docs/"+id+"/scan/download"), get(bob, "GET", "/docs/"+model.NewID()+"/scan/download")
		want(t, hidden, 404)
		if hidden.body != absent.body || absent.code != 404 {
			t.Errorf("hidden %d %s is not absent %d %s", hidden.code, hidden.body, absent.code, absent.body)
		}
		if r := get(bob, "GET", "/docs/"+id+"/scan/open"); r.code != 404 || r.body != absent.body {
			t.Errorf("open of a hidden record: %d %s", r.code, r.body)
		}
	})
	t.Run("DeletedRecordIsAbsent", func(t *testing.T) {
		id, _ := stored(t, "image/png", "a.png")
		cur := get(ann, "GET", "/docs/"+id)
		want(t, call(ann, "DELETE", "/docs/"+id, "", "If-Match", cur.hdr.Get("ETag")), 204)
		want(t, get(ann, "GET", "/docs/"+id+"/scan/download"), 404)
	})
	t.Run("NoFileIsAbsent", func(t *testing.T) {
		r := mustCreate(t, ann, "docs", `{"owner":"ann"}`)
		want(t, get(ann, "GET", "/docs/"+r.rec["id"].(string)+"/scan/download"), 404)
	})
	t.Run("MissingBlobIsAbsent", func(t *testing.T) {
		id, fid := stored(t, "image/png", "a.png")
		if err := rows.DefaultStorage().Delete(t.Context(), fid); err != nil {
			t.Fatal(err)
		}
		want(t, get(ann, "GET", "/docs/"+id+"/scan/download"), 404)
	})
	t.Run("RangeAndRevalidation", func(t *testing.T) {
		id, _ := stored(t, "image/png", "a.png")
		path := "/docs/" + id + "/scan/download"
		r := get(ann, "GET", path, "Range", "bytes=0-7")
		want(t, r, 206)
		if r.body != "\x89PNG\r\n\x1a\n" || r.hdr.Get("Content-Range") != fmt.Sprintf("bytes 0-7/%d", len(body)) {
			t.Errorf("range: %q %q", r.body, r.hdr.Get("Content-Range"))
		}
		if r.hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Error("a partial answer lacks nosniff")
		}
		r = get(ann, "GET", path, "If-None-Match", `"`+hexSum+`"`)
		want(t, r, 304)
		if r.hdr.Get("ETag") == "" {
			t.Error("a 304 has no ETag")
		}
		want(t, get(ann, "GET", path, "Range", "bytes=9999-"), 416)
	})
	t.Run("Head", func(t *testing.T) {
		id, _ := stored(t, "image/png", "a.png")
		r := get(ann, "HEAD", "/docs/"+id+"/scan/download")
		want(t, r, 200)
		if r.body != "" || r.hdr.Get("Content-Length") != fmt.Sprint(len(body)) {
			t.Errorf("head: %q %v", r.body, r.hdr)
		}
		headers(t, r, "attachment; filename=a.png")
		if r := get(bob, "HEAD", "/docs/"+id+"/scan/download"); r.code != 404 {
			t.Errorf("head of a hidden record: %d", r.code)
		}
	})
	t.Run("OpenShowsOnlyARaster", func(t *testing.T) {
		png, _ := stored(t, "image/png", "a.png")
		r := get(ann, "GET", "/docs/"+png+"/scan/open")
		want(t, r, 200)
		if r.hdr.Get("Content-Disposition") != `inline; filename=a.png` || r.hdr.Get("Content-Type") != "image/png" {
			t.Errorf("open: %v", r.hdr)
		}
		for _, ct := range []string{"application/pdf", "image/svg+xml"} {
			id, _ := stored(t, ct, "a.bin")
			if r := get(ann, "GET", "/docs/"+id+"/scan/open"); r.code != 406 {
				t.Errorf("open of %s: %d %s", ct, r.code, r.body)
			}
			if r := get(ann, "GET", "/docs/"+id+"/scan/download"); r.code != 200 || r.hdr.Get("Content-Type") != ct || r.hdr.Get("Content-Security-Policy") == "" {
				t.Errorf("download of %s: %d %v", ct, r.code, r.hdr)
			}
		}
	})
	t.Run("TheStoredTypeNotTheName", func(t *testing.T) { // a file named x.html, stored as image/png, is served as image/png, never sniffed
		id, _ := stored(t, "image/png", "x.html")
		r := get(ann, "GET", "/docs/"+id+"/scan/open")
		want(t, r, 200)
		if r.hdr.Get("Content-Type") != "image/png" || r.hdr.Get("X-Content-Type-Options") != "nosniff" || r.hdr.Get("Content-Security-Policy") == "" {
			t.Errorf("headers: %v", r.hdr)
		}
	})
	t.Run("RowsAreInTheDocument", func(t *testing.T) { // the record document names the two reads of the field as controls
		id, _ := stored(t, "image/png", "a.png")
		r := get(ann, "GET", "/docs/"+id, "Accept", "application/vnd.z0+json")
		want(t, r, 200)
		for _, name := range []string{"download_scan", "open_scan"} {
			if !bytes.Contains([]byte(r.body), []byte(`"`+name+`"`)) {
				t.Errorf("no %s control in %s", name, r.body)
			}
		}
	})
	t.Run("UploadIsInTheCollection", func(t *testing.T) {
		r := get(ann, "GET", "/docs", "Accept", "application/vnd.z0+json")
		want(t, r, 200)
		if !strings.Contains(r.body, `"upload_scan"`) {
			t.Errorf("no upload_scan control in %s", r.body)
		}
	})
	t.Run("OpenOnlyForARaster", func(t *testing.T) { // the document of a PDF offers the download and no open
		id, _ := stored(t, "application/pdf", "a.pdf")
		r := get(ann, "GET", "/docs/"+id, "Accept", "application/vnd.z0+json")
		if !strings.Contains(r.body, `"download_scan"`) || strings.Contains(r.body, `"open_scan"`) {
			t.Errorf("controls of a pdf: %s", r.body)
		}
	})
	t.Run("PutBackTheDocument", func(t *testing.T) { // a client that GETs a record and PUTs it back keeps its file; only the id of the metadata counts
		id, fid := stored(t, "image/png", "a.png")
		cur := get(ann, "GET", "/docs/"+id)
		put := func(body string) reply {
			return call(ann, "PUT", "/docs/"+id, body, "If-Match", get(ann, "GET", "/docs/"+id).hdr.Get("ETag"))
		}
		if r := put(cur.body); r.code != 200 || r.rec["scan"].(map[string]any)["id"] != fid {
			t.Fatalf("put back: %d %s", r.code, r.body)
		}
		// a malformed object is the one answer of a file that cannot be claimed
		absent := mustCreateRefused(t, ann, `{"owner":"ann","scan":"`+model.NewID()+`"}`)
		for _, bad := range []string{`{}`, `{"id":7}`, `{"id":"nope"}`, `{"name":"x"}`} {
			if r := put(`{"owner":"ann","scan":` + bad + `}`); r.code != 400 || r.body != absent {
				t.Errorf("scan %s: %d %s, want the answer %s", bad, r.code, r.body, absent)
			}
		}
		if r := call(ann, "PATCH", "/docs/"+id, `{"owner":"ann","scan":`+fmt.Sprintf(`{"id":%q}`, fid)+`}`, "If-Match", get(ann, "GET", "/docs/"+id).hdr.Get("ETag"), "Content-Type", "application/merge-patch+json"); r.code != 200 {
			t.Errorf("patch with the metadata: %d %s", r.code, r.body)
		}
	})
}

// mustCreateRefused creates and answers the body of the 400 it must get.
func mustCreateRefused(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	r := call(h, "POST", "/docs", body)
	if r.code != 400 {
		t.Fatalf("create %s: %d %s", body, r.code, r.body)
	}
	return r.body
}
