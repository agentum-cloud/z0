// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// versioned wraps h so that a write that names no version names the current one:
// the tests that are not about If-Match need not carry it. A request that sets
// the If-Match header itself, even to "", is passed on as it is, and so is a
// batch with that header; a batch operation with an if_match of its own too.
// internal/postgres/suite_api_test.go has a smaller one (no batch; `versioned` is unexported in a test file): change the two together.
func versioned(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, own := req.Header["If-Match"]; !own {
			switch p := req.URL.Path; {
			case req.Method == "POST" && p == "/batch":
				req = withBatchVersions(h, req)
			case req.Method == "PUT" || req.Method == "PATCH" || req.Method == "DELETE":
				req.Header.Set("If-Match", currentETag(h, p))
			case req.Method == "POST" && strings.HasSuffix(p, "/restore"):
				req.Header.Set("If-Match", currentETag(h, strings.TrimSuffix(p, "/restore")))
			}
		}
		h.ServeHTTP(w, req)
	})
}

// currentVersion is the version of the record at path, deleted or not; 1 when
// there is none, so that a write to a record that is not there still reaches 404.
func currentVersion(h http.Handler, path string) int64 {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != 200 { // a deleted record: look for it among the deleted ones
		i := strings.LastIndex(path, "/")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path[:i]+"?include_deleted=true&limit=200", nil))
		var p struct{ Items []map[string]any }
		_ = json.Unmarshal(w.Body.Bytes(), &p)
		for _, it := range p.Items {
			if it["id"] == path[i+1:] {
				v, _ := it["version"].(float64)
				return int64(v)
			}
		}
		return 1
	}
	var rec map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &rec)
	v, _ := rec["version"].(float64)
	return int64(v)
}

func currentETag(h http.Handler, path string) string {
	return fmt.Sprintf(`"%d"`, currentVersion(h, path))
}

// withBatchVersions gives each operation of a batch that has no if_match the
// version its record has when the operation comes up: the operations before it
// that change the same record have raised it.
func withBatchVersions(h http.Handler, req *http.Request) *http.Request {
	raw, _ := io.ReadAll(req.Body)
	out := raw // what is not a batch is left as it is: the handler refuses it
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var b map[string]any
	if list, ok := func() ([]any, bool) { _ = dec.Decode(&b); l, ok := b["operations"].([]any); return l, ok }(); ok {
		next, changed := map[string]int64{}, false
		for _, item := range list {
			op, _ := item.(map[string]any)
			id, _ := op["id"].(string)
			if op == nil || op["op"] == "create" || id == "" {
				continue
			}
			if _, has := next[id]; !has {
				res, _ := op["resource"].(string)
				next[id] = currentVersion(h, "/"+res+"/"+id)
			}
			if n, has := op["if_match"].(json.Number); has {
				v, _ := n.Int64()
				next[id] = v
			} else {
				op["if_match"], changed = next[id], true
			}
			next[id]++
		}
		if changed { // a body sent as it was is checked as it was (duplicate names, bad UTF-8)
			out, _ = json.Marshal(b)
		}
	}
	clone := req.Clone(req.Context())
	clone.Body, clone.ContentLength = io.NopCloser(bytes.NewReader(out)), int64(len(out))
	return clone
}
