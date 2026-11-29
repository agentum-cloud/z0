// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nonTestSources returns path -> text of every non-test .go file under internal/.
func nonTestSources(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(p)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// "Live" (not soft-deleted) is decided by IsLive and LiveSQL and nowhere else.
func TestLiveHasOneHome(t *testing.T) {
	for p, src := range nonTestSources(t) {
		if p == "../model/storekit.go" || strings.HasPrefix(p, "../storetest/") { // storetest is the oracle that checks the Stores
			continue
		}
		for _, lit := range []string{`["deleted_at"]`, "deleted_at IS NULL", "deleted_at\" IS NULL"} {
			if strings.Contains(src, lit) {
				t.Errorf("%s decides what is live with %s: use IsLive or LiveSQL", p, lit)
			}
		}
	}
}

// A UUID is written as text by UUIDText only, and read by UUIDBytes: any case in, lower case out.
func TestUUIDHasOneHome(t *testing.T) {
	const up = "0A1B2C3D-4E5F-4A6B-8C7D-9E0F1A2B3C4D"
	b, ok := UUIDBytes(up)
	if !ok || UUIDText(b) != strings.ToLower(up) {
		t.Errorf("UUIDText(UUIDBytes(%q)) = %q, %v", up, UUIDText(b), ok)
	}
	for p, src := range nonTestSources(t) {
		if strings.HasPrefix(p, "../storetest/") {
			continue
		}
		for _, lit := range []string{`%x-%x-%x-%x-%x`, "pgtype.UUID"} {
			if strings.Contains(src, lit) {
				t.Errorf("%s writes or reads a UUID itself (%s): use UUIDText and UUIDBytes", p, lit)
			}
		}
	}
}
