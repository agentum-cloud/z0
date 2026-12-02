// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
)

type Claim struct{ Schema }

func (Claim) Fields() []Field {
	return []Field{String("title").MaxLen(50), File("receipt").Optional().MaxSize(1 << 10).Accept("image/png")}
}

func (Claim) Policy() Rule { return allowAll }

// spyStorage is a Storage that counts the files put into it.
type spyStorage struct {
	Storage
	puts atomic.Int32
}

func (s *spyStorage) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	s.puts.Add(1)
	return s.Storage.Put(ctx, id, r)
}

// TestWithStorageKeepsTheBytesInTheStorageGiven: an upload by a person lands in the Storage of WithStorage, not in the default.
func TestWithStorageKeepsTheBytesInTheStorageGiven(t *testing.T) {
	spy := &spyStorage{Storage: memstore.NewFiles()}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud}, nil
	}
	f := newAuth(t, v, []Interface{Claim{}}, WithStorage(spy))
	req := httptest.NewRequest("POST", "/claims/receipt/upload", strings.NewReader("\x89PNG\r\n\x1a\n"))
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer t")
	req.Header.Set("Content-Type", "image/png")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != http.StatusCreated || spy.puts.Load() != 1 {
		t.Fatalf("upload: %d %s, puts %d", w.Code, w.Body, spy.puts.Load())
	}
}

// TestDDLHasTheFileTablesOnlyWithAFileField: z0_files and z0_file_chunks are asked for by a File field and by nothing else.
func TestDDLHasTheFileTablesOnlyWithAFileField(t *testing.T) {
	for _, tc := range []struct {
		name    string
		schemas []Interface
		want    bool
	}{{"without", []Interface{Order{}}, false}, {"with", []Interface{Claim{}}, true}} {
		code, out, e := do(t, envOf("Z0_STORE", "memory"), tc.schemas, "ddl")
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
