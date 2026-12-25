// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/rest"
)

// TestTheRowOfAnUploadIsWhatTheRouteAnswers: the answer of an upload is valid against the OutputSchema of its row, it has no JSON input,
// and each code the route answers is among the Errors of the row and in the table of the problems.
func TestTheRowOfAnUploadIsWhatTheRouteAnswers(t *testing.T) {
	t.Parallel()
	op := nodeOps(t, Claim{})["upload_claim_receipt"]
	if op.ID == "" || op.InputSchema != nil || len(op.Fields) != 0 {
		t.Fatalf("the row of the upload: %+v", op)
	}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud}, nil
	}
	ts := httptest.NewServer(newAuth(t, v, []Interface{Claim{}}).app)
	t.Cleanup(ts.Close)
	png := "\x89PNG\r\n\x1a\n"
	table := map[string]bool{}
	for _, p := range rest.ProblemTable() {
		table[p.Code] = true
	}
	for _, c := range []struct {
		name, ctype, body string
		status            int
		code              string
	}{
		{"stored", "image/png", png, 201, ""},
		{"wrong type", "text/plain", "x", 415, "unsupported_media"},
		{"too large", "image/png", png + strings.Repeat("x", 2<<10), 413, "body_too_large"},
	} {
		status, _, body := hdo(t, "POST", ts.URL+"/claims/receipt/upload", c.body, "Content-Type", c.ctype, "Authorization", "Bearer t")
		if status != c.status {
			t.Fatalf("%s: %d %s", c.name, status, body)
		}
		if c.code == "" {
			if !validates(t, op.OutputSchema, body) {
				t.Errorf("the answer %s is not valid against the output schema", body)
			}
			continue
		}
		var p struct{ Code string }
		if err := json.Unmarshal([]byte(body), &p); err != nil || p.Code != c.code {
			t.Fatalf("%s: code %q (%v) in %s", c.name, p.Code, err, body)
		}
		if !slices.Contains(op.Errors, c.code) || !table[c.code] {
			t.Errorf("%s: %s is in the Errors of the row %t and in the table %t", c.name, c.code, slices.Contains(op.Errors, c.code), table[c.code])
		}
	}
}
