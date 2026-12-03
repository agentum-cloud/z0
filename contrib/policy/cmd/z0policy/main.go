// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0policy is the offline half of the policy module: `z0policy migrations` prints the SQL to apply after the tables, and `z0policy expand FILE` reads a JSON file (or standard input for "-") whose
// "templates" member names the shipped templates to use, and prints the document they make, the same bytes policy.Expand returns. It opens
// no database and no network. `z0 init` and `z0 policy expand` run it through `go run`, because the z0 tool links no module of contrib/.
// The file may be a template spec ({"templates": [...]}) or a whole document: only its "templates" member is read, so expanding a
// document again shows what the shipped set makes of its provenance now.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/agentum-cloud/z0/contrib/policy"
)

const usage = "usage: z0policy expand FILE|-\n       z0policy migrations"

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "migrations" {
		return migrations(stdout, stderr)
	}
	if len(args) != 2 || args[0] != "expand" {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	in := stdin
	if args[1] != "-" {
		f, err := os.Open(args[1]) // #nosec G703 -- the file the operator names on the command line
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0policy:", err)
			return 1
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	b, err := io.ReadAll(io.LimitReader(in, policy.MaxDocument+1))
	if err != nil || len(b) > policy.MaxDocument {
		_, _ = fmt.Fprintln(stderr, "z0policy: the file cannot be read or is larger than", policy.MaxDocument, "bytes")
		return 1
	}
	var spec struct {
		Templates []policy.Provenance `json:"templates"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0policy: not JSON:", err)
		return 1
	}
	out, err := policy.Expand(spec.Templates)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0policy:", err)
		return 1
	}
	_, _ = stdout.Write(out)
	return 0
}

// migrations prints the SQL of the module (policy.Migrations) in the order to apply it, after the migration that creates the four tables:
// `go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy migrations | psql "$DATABASE_URL"`.
func migrations(stdout, stderr io.Writer) int {
	files, err := fs.Glob(policy.Migrations(), "*.sql")
	if err != nil || len(files) == 0 {
		_, _ = fmt.Fprintln(stderr, "z0policy: the module holds no SQL")
		return 1
	}
	for _, f := range files {
		b, err := fs.ReadFile(policy.Migrations(), f)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0policy:", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "-- %s\n%s\n", f, b)
	}
	return 0
}
