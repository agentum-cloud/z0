// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http/httptest"
	"regexp"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// spyFiles counts what an upload does to the rows of the files.
type spyFiles struct {
	model.FileStore
	model.Storage
	news, stored, drops, puts atomic.Int32
}

func (s *spyFiles) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	s.puts.Add(1)
	return s.Storage.Put(ctx, id, r)
}

func (s *spyFiles) NewFile(ctx context.Context, f model.FileRow) error {
	s.news.Add(1)
	return s.FileStore.NewFile(ctx, f)
}

func (s *spyFiles) StoreFile(ctx context.Context, id string, size int64, sum string) error {
	s.stored.Add(1)
	return s.FileStore.StoreFile(ctx, id, size, sum)
}

func (s *spyFiles) DropFile(ctx context.Context, id string) error {
	s.drops.Add(1)
	return s.FileStore.DropFile(ctx, id)
}

// RunFiles runs the tests of the upload of a File field on top of the Store that mk returns: who may upload (a visitor, an actor, a
// token's scope, the rule of the resource), what is refused before a row is written, and what is stored.
func RunFiles(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var hooked atomic.Int32
	photo := model.Resource{Name: "photo", Plural: "photos", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "image", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/jpeg", "image/png"}, Generated: true, Optional: true},
	}, Hook: func(context.Context, model.Request, map[string]any) error {
		hooked.Add(1) // an upload writes no record: the hook has nothing to judge
		return errors.New("the hook refuses")
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		switch req.Actor {
		case "denied":
			return model.Deny(), nil
		case "narrow":
			return model.Allow(model.CondEq("title", "mine")), nil
		case "panics":
			panic("the rule panics")
		case "errs":
			return model.Decision{}, errors.New("the rule errs")
		case "updates": // may update, not create: any Allow passes
			if req.Op == model.OpCreate {
				return model.Deny(), nil
			}
		case "creates": // may create, not update
			if req.Op == model.OpUpdate {
				return model.Deny(), nil
			}
		}
		return model.Allow(), nil
	}}
	rs := model.Link([]model.Resource{photo})
	store := mk(t, rs)
	rows, ok := store.(model.FileStore)
	if !ok {
		t.Fatal("the store keeps no file rows")
	}
	spy := &spyFiles{FileStore: rows, Storage: rows.DefaultStorage()}
	h, err := rest.Handler(rs, store, rest.WithFiles(spy, spy))
	if err != nil {
		t.Fatal(err)
	}
	answered := map[string]bool{} // the codes of the problems the route answered in these tests
	jpeg := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{7}, 100)...)
	up := func(actor model.Actor, scopes []string, ctype string, body []byte, hdr ...string) reply {
		req := httptest.NewRequest("POST", "/photos/image/upload", bytes.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		ctx := model.WithActor(req.Context(), actor)
		if scopes != nil {
			ctx = model.WithScopeCheck(ctx, scopes)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req.WithContext(ctx))
		r := reply{code: w.Code, hdr: w.Header(), body: w.Body.String()}
		_ = jsonv2.Unmarshal(w.Body.Bytes(), &r.rec)
		if c, ok := r.rec["code"].(string); ok && r.code >= 400 {
			answered[c] = true
		}
		return r
	}
	ann := model.Actor{ID: "ann"}
	// wrote says how many rows the uploads so far made, and that none is left pending behind a refusal
	rowsMade := func() int { return int(spy.news.Load()) }
	refused := func(t *testing.T, what string, r reply, code int, errCode string) {
		t.Helper()
		if r.code != code || (errCode != "" && r.rec["code"] != errCode) {
			t.Errorf("%s: %d %s: want %d %s", what, r.code, r.body, code, errCode)
		}
	}

	t.Run("Stored", func(t *testing.T) {
		r := up(ann, nil, "image/jpeg", jpeg, "Content-Disposition", `attachment; filename="../../etc/passwd"`)
		sum := sha256.Sum256(jpeg)
		if r.code != 201 || r.rec["name"] != "passwd" || r.rec["size"] != float64(len(jpeg)) || r.rec["sha256"] != hex.EncodeToString(sum[:]) || r.rec["content_type"] != "image/jpeg" || r.hdr.Get("Location") != "" {
			t.Fatalf("%d %s", r.code, r.body)
		}
		if spy.stored.Load() != 1 {
			t.Errorf("the row was set stored %d times", spy.stored.Load())
		}
		if id := r.rec["id"].(string); !uuidV4.MatchString(id) {
			t.Errorf("the id of a file is %q, not a UUID v4", id)
		}
		f, err := spy.Open(t.Context(), r.rec["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if got, _ := io.ReadAll(f); !bytes.Equal(got, jpeg) {
			t.Errorf("the bytes kept are %d, want %d", len(got), len(jpeg))
		}
	})
	t.Run("StoredOnlyWhilePending", func(t *testing.T) {
		id := model.NewID()
		if err := rows.StoreFile(t.Context(), id, 1, "x"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a row that is not there was stored: %v", err)
		}
		if err := rows.NewFile(t.Context(), model.FileRow{ID: id, Name: "a", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := rows.StoreFile(t.Context(), id, 1, "x"); err != nil {
			t.Fatalf("a pending row is not stored: %v", err)
		}
		if err := rows.StoreFile(t.Context(), id, 2, "y"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a stored row was stored again: %v", err)
		}
		if err := rows.DropFile(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if err := rows.StoreFile(t.Context(), id, 1, "x"); !errors.Is(err, model.ErrFileNotPending) {
			t.Errorf("a dropped row was stored: %v", err)
		}
	})
	t.Run("RefusedBeforeARow", func(t *testing.T) {
		before, puts := rowsMade(), spy.puts.Load()
		html := []byte("<!DOCTYPE html><html><script>alert(1)</script></html>")
		refused(t, "too large", up(ann, nil, "image/jpeg", bytes.Repeat([]byte{1}, 2<<10)), 413, "body_too_large")
		refused(t, "type", up(ann, nil, "text/plain", []byte("x")), 415, "unsupported_media")
		refused(t, "html as jpeg", up(ann, nil, "image/jpeg", html), 415, "unsupported_media")
		refused(t, "visitor", up(model.Actor{Anonymous: true}, nil, "image/jpeg", jpeg), 401, "unauthorized")
		refused(t, "no actor", up(model.Actor{}, nil, "image/jpeg", jpeg), 403, "forbidden")
		refused(t, "token without create or update", up(ann, []string{"photos:read"}, "image/jpeg", jpeg), 403, "insufficient_scope")
		refused(t, "rule denies", up(model.Actor{ID: "denied"}, nil, "image/jpeg", jpeg), 403, "forbidden")
		refused(t, "rule panics", up(model.Actor{ID: "panics"}, nil, "image/jpeg", jpeg), 403, "forbidden")
		refused(t, "rule errs", up(model.Actor{ID: "errs"}, nil, "image/jpeg", jpeg), 403, "forbidden")
		// the scope and the rule must agree on one operation: a token with only :create does not upload where the rule allows only an update
		refused(t, "create scope, rule allows only update", up(model.Actor{ID: "updates"}, []string{"photos:create"}, "image/jpeg", jpeg), 403, "forbidden")
		refused(t, "update scope, rule allows only create", up(model.Actor{ID: "creates"}, []string{"photos:update"}, "image/jpeg", jpeg), 403, "forbidden")
		refused(t, "scope held, rule denies", up(model.Actor{ID: "denied"}, []string{"photos:create", "photos:update"}, "image/jpeg", jpeg), 403, "forbidden")
		if rowsMade() != before || spy.puts.Load() != puts {
			t.Errorf("a refused upload wrote %d rows and %d bodies", rowsMade()-before, spy.puts.Load()-puts)
		}
	})
	t.Run("Allowed", func(t *testing.T) {
		for what, r := range map[string]reply{
			"narrowed rule":             up(model.Actor{ID: "narrow"}, nil, "image/jpeg", jpeg),
			"update scope":              up(ann, []string{"photos:update"}, "image/jpeg", jpeg),
			"create scope":              up(ann, []string{"photos:create"}, "image/jpeg", jpeg),
			"update scope, update rule": up(model.Actor{ID: "updates"}, []string{"photos:update"}, "image/jpeg", jpeg),
			"both scopes, create rule":  up(model.Actor{ID: "creates"}, []string{"photos:create", "photos:update"}, "image/jpeg", jpeg),
			"both scopes, update rule":  up(model.Actor{ID: "updates"}, []string{"photos:create", "photos:update"}, "image/jpeg", jpeg),
			"png":                       up(ann, nil, "image/png", jpeg),
			"svg-free sniff":            up(ann, nil, "image/jpeg", []byte("plain bytes")),
		} {
			if r.code != 201 {
				t.Errorf("%s: %d %s", what, r.code, r.body)
			}
		}
	})
	t.Run("CutBodyLeavesNothing", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/photos/image/upload", io.MultiReader(bytes.NewReader(append(slices.Clone(jpeg), make([]byte, 600)...)), &failing{}))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "image/jpeg")
		w := httptest.NewRecorder()
		news, drops := spy.news.Load(), spy.drops.Load()
		h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), ann)))
		answered["invalid_body"] = answered["invalid_body"] || w.Code == 400
		if w.Code != 400 || spy.news.Load() != news+1 || spy.drops.Load() != drops+1 {
			t.Errorf("a cut body: %d %s (rows %d, dropped %d)", w.Code, w.Body.String(), spy.news.Load()-news, spy.drops.Load()-drops)
		}
	})
	t.Run("ClientCannotSetAFile", func(t *testing.T) {
		if r := call(as(h, "ann"), "POST", "/photos", `{"title":"t","image":"0b7b2c3a-0000-4000-8000-000000000001"}`); r.code != 400 {
			t.Errorf("a File in the body of a create: %d %s", r.code, r.body)
		}
	})
	t.Run("TheCatalogueNamesEveryCodeTheRouteAnswered", func(t *testing.T) {
		var row model.Operation
		for _, o := range model.Catalogue(rs[0]) {
			if o.Name == "upload_image" {
				row = o
			}
		}
		if row.Name == "" {
			t.Fatal("the catalogue has no row for the upload")
		}
		for c := range answered {
			if c != "unauthorized" && !slices.Contains(row.Errors, c) { // a visitor's 401 is one of the codes every request can meet
				t.Errorf("the route answered %q, the row of the catalogue lists only %v", c, row.Errors)
			}
		}
	})
}

// failing is a body that breaks after what came before it, as a connection does.
type failing struct{}

func (*failing) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
