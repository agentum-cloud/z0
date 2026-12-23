// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/rest"
)

// The Host and Origin check answers before the router, so the table of problem codes is compared with it here: the code and the status
// the server answers are the row's.
func TestTheProblemTableHasTheHostAndOriginRows(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	table := map[string]rest.Problem{}
	for _, p := range rest.ProblemTable() {
		table[p.Code] = p
	}
	for _, c := range []struct{ code, host, origin string }{
		{"invalid_host", "evil.example", ""},
		{"invalid_origin", "localhost", "https://evil.example"},
	} {
		r := httptest.NewRequest("POST", "/memos", strings.NewReader("{}"))
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		var p struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &p)
		if row, ok := table[c.code]; !ok || p.Code != c.code || w.Code != row.Status {
			t.Errorf("%s: the server answered %d %q, the row is %+v", c.code, w.Code, p.Code, row)
		}
	}
}
