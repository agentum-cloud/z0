// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestAKeptAnswerOfTheFirstReleaseIsStillRead: testdata/kept holds bytes written by v0.1.0 (the Value of a KeyRecord): a later
// version must still read them, and a version it does not know is refused, not replayed. A fixture is never regenerated; a new
// encoding adds a file.
func TestAKeptAnswerOfTheFirstReleaseIsStillRead(t *testing.T) {
	const id = "0f8c3a52-6a53-4d0e-9b43-1d2f0a7e5c11"
	for file, want := range map[string]struct {
		code     int
		location string
		member   string // a member of the record, as the client saw it
		value    any
	}{
		"v1-201.json":   {201, "/orders/" + id, "number", "A-1"},
		"v1-200.json":   {200, "", "number", "A-2"},
		"v1-batch.json": {200, "", "results", nil},
	} {
		b, err := os.ReadFile("testdata/kept/" + file)
		if err != nil {
			t.Fatal(err)
		}
		res, err := decodeKept(b)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if res.code != want.code || res.location != want.location || res.embedded != nil {
			t.Errorf("%s: status %d location %q, want %d %q", file, res.code, res.location, want.code, want.location)
		}
		if want.value != nil && res.rec[want.member] != want.value {
			t.Errorf("%s: %s is %v, want %v", file, want.member, res.rec[want.member], want.value)
		}
		if file == "v1-201.json" && (res.rec["id"] != id || res.rec["version"] != json.Number("1") || res.rec["total"] != json.Number("12")) {
			t.Errorf("%s: record %v", file, res.rec)
		}
		if file == "v1-batch.json" {
			rs, _ := res.rec["results"].([]any)
			if first, _ := rs[0].(map[string]any); len(rs) != 2 || first["op"] != "create" || first["status"] != json.Number("201") {
				t.Errorf("%s: results %v", file, rs)
			}
		}
		if again := encodeKept(res); !strings.HasPrefix(string(again), `{"v":1,`) { // what this version writes is the version it reads
			t.Errorf("%s: written again as %s", file, again)
		}
	}
	b, err := os.ReadFile("testdata/kept/v2-unknown.json")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := decodeKept(b); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("a version no release writes: %v, %v; it must be refused", res, err)
	}
}
