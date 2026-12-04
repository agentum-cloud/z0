// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

)

// TestInitMigrationsPrintsTheSQLOfTheModule: every file of policy.Migrations, in order, nothing else.
func TestInitMigrationsPrintsTheSQLOfTheModule(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"migrations"}, &out, os.Stderr); code != 0 {
		t.Fatalf("exit %d", code)
	}
	files, _ := filepath.Glob("../../migrations/*.sql")
	last := -1
	for _, f := range files {
		b, _ := os.ReadFile(f)
		i := strings.Index(out.String(), "-- "+filepath.Base(f)+"\n"+string(b))
		if i <= last {
			t.Fatalf("%s is missing or out of order", f)
		}
		last = i
	}
}
