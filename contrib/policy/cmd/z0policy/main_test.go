// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/policy"
)

const spec = `{"templates":[{"name":"z0/owner-only","version":1,"parameters":{"resources":["invoices"]}},{"name":"z0/person-only","version":1,"parameters":{"admins":["ann"]}}]}`

// TestInitExpandPrintsTheBytesOfExpand: the offline command prints exactly what policy.Expand returns, from a file and from standard input,
// and the same again when it is given a whole document (only its provenance is read).
func TestInitExpandPrintsTheBytesOfExpand(t *testing.T) {
	want, err := policy.Expand([]policy.Provenance{
		{Name: "z0/owner-only", Version: 1, Parameters: map[string]any{"resources": []any{"invoices"}}},
		{Name: "z0/person-only", Version: 1, Parameters: map[string]any{"admins": []any{"ann"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(file, []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"file": {"expand", file}, "stdin": {"expand", "-"}} {
		var out, errs bytes.Buffer
		if code := run(args, strings.NewReader(spec), &out, &errs); code != 0 || !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("%s: exit %d, %q", name, code, errs.String())
		}
	}
	var again bytes.Buffer
	if code := run([]string{"expand", "-"}, bytes.NewReader(want), &again, os.Stderr); code != 0 || !bytes.Equal(again.Bytes(), want) {
		t.Fatalf("a document expands to itself: exit %d", code)
	}
}

// TestInitExpandRefusesWhatExpandRefuses: two meta templates, an unknown template, bad JSON and a wrong command write nothing to stdout.
func TestInitExpandRefusesWhatExpandRefuses(t *testing.T) {
	for in, code := range map[string]int{
		`{"templates":[{"name":"z0/person-only","version":1},{"name":"z0/four-eyes","version":1}]}`: 1,
		`{"templates":[{"name":"z0/nope","version":1}]}`:                                            1,
		`{"templates":[]}`: 1,
		`not json`:         1,
	} {
		var out bytes.Buffer
		if got := run([]string{"expand", "-"}, strings.NewReader(in), &out, &bytes.Buffer{}); got != code || out.Len() != 0 {
			t.Errorf("%s: exit %d, stdout %q", in, got, out.String())
		}
	}
	if code := run([]string{"expand"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); code != 2 {
		t.Errorf("no file: exit %d", code)
	}
}

// TestInitMigrationsPrintsTheSQLOfTheModule: every file of policy.Migrations, in order, nothing else.
func TestInitMigrationsPrintsTheSQLOfTheModule(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"migrations"}, nil, &out, os.Stderr); code != 0 {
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
