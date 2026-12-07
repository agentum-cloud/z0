// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package s3storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

type Doc struct{ z0.Schema }

func (Doc) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(50), z0.File("receipt").Optional().MaxSize(1 << 20).Accept("image/png")}
}

// docSeed is the permission table of doc: one row that allows everything.
var docSeed = []byte(`[{"name":"doc","resource":"doc","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
	`"default":{"effect":"deny"},"rows":[{"key":"all","then":{"effect":"allow"}}]}}]`)

// newPG makes a database of its own with the tables of Doc and returns the pool of the app of the test (z0.WithPool).
func newPG(t *testing.T) *pgxpool.Pool {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("storage_s3_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(ctx) }()
	schema, err := os.ReadFile("testdata/schema.sql") // what "z0 ddl" prints for Doc
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the app closes, which leaves the pool open
	return pool
}

func appFilesInTheBucket(t *testing.T) {
	s, name, c := newStorage(t)
	pool := newPG(t)
	app, err := z0.New([]z0.Interface{Doc{}}, z0.WithPool(pool), z0.WithStorage(s), z0.WithSeed(docSeed))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	do := func(method, path, ctype, body string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), "ann")))
		return w
	}
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("0123456789", 100)
	w := do("POST", "/docs/receipt/upload", "image/png", png, "Content-Disposition", `attachment; filename="r.png"`)
	var up struct{ ID, Sha256 string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &up) != nil || up.ID == "" {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	if ks := keys(t, c, name); !slices.Equal(ks, []string{up.ID}) {
		t.Fatalf("the bucket holds %v, want the id %s", ks, up.ID)
	}
	w = do("POST", "/docs", "application/json", `{"title":"a","receipt":"`+up.ID+`"}`)
	var doc struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
		t.Fatalf("claim: %d %s", w.Code, w.Body)
	}
	if w = do("POST", "/docs", "application/json", `{"title":"b","receipt":"`+up.ID+`"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a second claim of one file: %d %s", w.Code, w.Body)
	}
	w = do("GET", "/docs/"+doc.ID+"/receipt/download", "", "")
	if got, _ := io.ReadAll(w.Body); w.Code != http.StatusOK || string(got) != png {
		t.Fatalf("download: %d, %d bytes", w.Code, len(got))
	}
	w = do("GET", "/docs/"+doc.ID+"/receipt/download", "", "", "Range", "bytes=10-19")
	if got, _ := io.ReadAll(w.Body); w.Code != http.StatusPartialContent || !bytes.Equal(got, []byte(png[10:20])) {
		t.Fatalf("range: %d %q", w.Code, got)
	}
	// releasing the file by clearing the field: nobody reads it any more; its bytes stay in the bucket for the sweep
	w = do("PATCH", "/docs/"+doc.ID, "application/json", `{"receipt":null}`, "If-Match", w0Tag(t, do("GET", "/docs/"+doc.ID, "", "")))
	if w.Code != http.StatusOK {
		t.Fatalf("release: %d %s", w.Code, w.Body)
	}
	if w = do("GET", "/docs/"+doc.ID+"/receipt/download", "", ""); w.Code == http.StatusOK {
		t.Fatalf("a released file is still served: %d", w.Code)
	}
	if ks := keys(t, c, name); len(ks) != 1 {
		t.Fatalf("the bytes of a released file wait for the sweep: %v", ks)
	}
	// the sweep is not driven here: the app runs it hourly on a period of its own, which a module outside the core cannot shorten.
	// Its one call on the storage, Delete, is in the contract suite (TestContract), and the sweep is tested over PostgreSQL in the core.
}

func w0Tag(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("ETag") == "" {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	return w.Header().Get("ETag")
}
