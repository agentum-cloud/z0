// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	z0mcp "github.com/agentum-cloud/z0/internal/mcp"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- files ----

type Claim struct{ Schema }

func (Claim) Fields() []Field {
	return []Field{String("title").MaxLen(50), File("receipt").Optional().MaxSize(1 << 10).Accept("image/png")}
}

// spyStorage is a Storage that counts the files put into it.
type spyStorage struct {
	Storage
	puts atomic.Int32
}

// Put keeps nothing: the test reads the count only.
func (s *spyStorage) Put(_ context.Context, _ string, r io.Reader) (int64, string, error) {
	s.puts.Add(1)
	b, err := io.ReadAll(r)
	sum := sha256.Sum256(b)
	return int64(len(b)), hex.EncodeToString(sum[:]), err
}

// TestWithStorageKeepsTheBytesInTheStorageGiven: an upload by a person lands in the Storage of WithStorage, not in the default.
func TestWithStorageKeepsTheBytesInTheStorageGiven(t *testing.T) {
	t.Parallel()
	spy := &spyStorage{}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud}, nil
	}
	var pool *pgxpool.Pool
	_, look := WithPlugin(Plugin{Name: "look", Bind: func(h Host) error { pool = h.Pool; return nil }})
	f := newAuth(t, v, []Interface{Claim{}}, plugStorage(spy), look)
	req := httptest.NewRequest("POST", "/claims/receipt/upload", strings.NewReader("\x89PNG\r\n\x1a\n"))
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer t")
	req.Header.Set("Content-Type", "image/png")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != http.StatusCreated || spy.puts.Load() != 1 {
		t.Fatalf("upload: %d %s, puts %d", w.Code, w.Body, spy.puts.Load())
	}
	var files, chunks int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM z0_files), (SELECT count(*) FROM z0_file_chunks)`).Scan(&files, &chunks); err != nil || files != 1 || chunks != 0 {
		t.Errorf("%d rows of files and %d of bytes (%v), want the one row and no byte in the database", files, chunks, err)
	}
}

// TestDDLHasTheFileTablesOnlyWithAFileField: z0_files and z0_file_chunks are asked for by a File field and by nothing else.
func TestDDLHasTheFileTablesOnlyWithAFileField(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		schemas []Interface
		want    bool
	}{{"without", []Interface{Order{}}, false}, {"with", []Interface{Claim{}}, true}} {
		code, out, e := do(t, pgEnv(t, tc.schemas), tc.schemas, "ddl")
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", tc.name, code, e)
		}
		for _, table := range []string{`CREATE TABLE "z0_files"`, `CREATE TABLE "z0_file_chunks"`} {
			if strings.Contains(out, table) != tc.want {
				t.Errorf("%s a File field: %s present is %t, want %t", tc.name, table, !tc.want, tc.want)
			}
		}
	}
}

// Brochure is a public leaflet with a picture: a visitor reads the published ones and their pictures, nothing else (brochureRows).
type Brochure struct{ Schema }

func (Brochure) Fields() []Field {
	return []Field{String("status").MaxLen(20), File("photo").Optional().MaxSize(1 << 10).Accept("image/png")}
}

// brochureRows: a visitor gets the published records; a person (an actor) does anything.
const brochureRows = `[{"key":"visitor-published","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"get"},` +
	`{"field":"status","eq":"published"}]},"then":{"effect":"allow"}},` +
	`{"key":"an-actor","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow"}}]`

// TestAVisitorDownloadsThePictureOfAPublishedRecordOnly: the file follows the get of its record: the visitor's get row opens it to a
// visitor, the rows hide a draft's picture as they hide the draft, and a visitor never uploads.
func TestAVisitorDownloadsThePictureOfAPublishedRecordOnly(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Brochure{}}, WithAnonymous())
	png := "\x89PNG\r\n\x1a\n"
	up := httptest.NewRequest("POST", "/brochures/photo/upload", strings.NewReader(png))
	up.Host = "localhost"
	up.Header.Set("Content-Type", "image/png")
	up.Header.Set("Authorization", bearerOf("rest")[1])
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, up)
	var file struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &file); w.Code != 201 || err != nil {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	ids := map[string]string{}
	for _, status := range []string{"published", "draft"} {
		if status == "draft" { // a second file for the second record
			up2 := httptest.NewRequest("POST", "/brochures/photo/upload", strings.NewReader(png))
			up2.Host = "localhost"
			up2.Header.Set("Content-Type", "image/png")
			up2.Header.Set("Authorization", bearerOf("rest")[1])
			w2 := httptest.NewRecorder()
			f.app.ServeHTTP(w2, up2)
			if err := json.Unmarshal(w2.Body.Bytes(), &file); w2.Code != 201 || err != nil {
				t.Fatalf("upload: %d %s", w2.Code, w2.Body)
			}
		}
		c := f.send(t, "/brochures", `{"status":"`+status+`","photo":"`+file.ID+`"}`, bearerOf("rest")...)
		var rec struct{ ID string }
		if err := json.Unmarshal(c.Body.Bytes(), &rec); c.Code != 201 || err != nil {
			t.Fatalf("create %s: %d %s", status, c.Code, c.Body)
		}
		ids[status] = rec.ID
	}
	if w := f.do("GET", "/brochures/"+ids["published"]+"/photo/download"); w.Code != 200 || w.Body.String() != png {
		t.Errorf("visitor download of a published picture: %d %q", w.Code, w.Body)
	}
	if w := f.do("GET", "/brochures/"+ids["published"]+"/photo/open"); w.Code != 200 || w.Header().Get("Content-Disposition") != "inline; filename=file" {
		t.Errorf("visitor open: %d %v", w.Code, w.Header())
	}
	if w := f.do("GET", "/brochures/"+ids["draft"]+"/photo/download"); w.Code != 404 {
		t.Errorf("visitor download of a draft's picture: %d, want 404", w.Code)
	}
	if w := f.do("GET", "/brochures/"+ids["draft"]+"/photo/download", bearerOf("rest")...); w.Code != 200 {
		t.Errorf("a person's download of a draft's picture: %d", w.Code)
	}
	if w := f.do("POST", "/brochures/photo/upload"); w.Code != 401 {
		t.Errorf("visitor upload: %d, want 401", w.Code)
	}
}

// TestMCPShowsTheMetadataOfAFileAndItsControls: a model that opens a record sees the file as its metadata and the download as a control, and
// never the bare id.
func TestMCPShowsTheMetadataOfAFileAndItsControls(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Claim{}})
	up := httptest.NewRequest("POST", "/claims/receipt/upload", strings.NewReader("\x89PNG\r\n\x1a\n"))
	up.Host = "localhost"
	up.Header.Set("Content-Type", "image/png")
	up.Header.Set("Authorization", bearerOf("rest")[1])
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, up)
	var file struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &file); w.Code != 201 || err != nil {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	c := f.send(t, "/claims", `{"title":"t","receipt":"`+file.ID+`"}`, bearerOf("rest")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(c.Body.Bytes(), &rec); c.Code != 201 || err != nil {
		t.Fatalf("create: %d %s", c.Code, c.Body)
	}
	srv, err := z0mcp.New(z0mcp.InProcessURL+"/", z0mcp.InProcess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "localhost"
		r.Header.Set("Authorization", bearerOf("rest")[1])
		f.app.ServeHTTP(w, r)
	})))
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/claims/" + rec.ID}})
	if err != nil || res.IsError || len(res.Content) == 0 {
		t.Fatalf("open: %v %+v", err, res)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	for _, want := range []string{`"content_type":"image/png"`, `"sha256"`, `"size":8`, `download_receipt`, `open_receipt`} {
		if !strings.Contains(text, want) {
			t.Errorf("the model does not see %s in %s", want, text)
		}
	}
}

// ---- files_sweep ----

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

// ---- files_sweep_close ----

type doomOne struct{ model.FileStore }

func (doomOne) DoomFiles(context.Context, time.Time, time.Time, int) ([]string, error) {
	return []string{"x"}, nil
}

func (doomOne) DeleteDoomed(_ context.Context, ids []string) ([]string, error) { return ids, nil }

// stuckStorage's Delete ignores its context and blocks until release is closed.
type stuckStorage struct {
	model.Storage
	in, release chan struct{}
}

func (s stuckStorage) Delete(context.Context, string) error {
	s.in <- struct{}{}
	<-s.release
	return nil
}

// TestCloseDoesNotWaitForeverForASweepStuckInDelete: a Storage whose Delete ignores its context holds the sweep; Close waits
// handlerGrace for it, warns and returns.
func TestCloseDoesNotWaitForeverForASweepStuckInDelete(t *testing.T) {
	t.Parallel()
	tuneOf(t).handlerGrace.Set(100 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).handlerGrace.Set(0) })
	ctx, cancel := context.WithCancel(t.Context())
	purged := make(chan struct{})
	close(purged)
	st := stuckStorage{in: make(chan struct{}, 1), release: make(chan struct{})}
	t.Cleanup(func() { close(st.release) })
	a := &App{stopPurge: cancel, purged: purged, swept: make(chan struct{}), stopSettings: func() {}, stopOutbox: func() {}, closeStore: func() {}, tune: tuneOf(t)}
	go func() {
		defer close(a.swept)
		sweepFiles(ctx, doomOne{}, st, 0, time.Millisecond, io.Discard)
	}()
	<-st.in // the sweep is inside Delete
	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("Close did not return while the sweep was stuck in Delete")
	}
}
