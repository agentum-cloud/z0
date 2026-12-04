// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0policy is the offline half of the policy module: `z0policy migrations` prints the SQL to apply after the tables.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/agentum-cloud/z0/contrib/policy"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "migrations" {
		return migrations(stdout, stderr)
	}
	_, _ = fmt.Fprintln(stderr, "usage: z0policy migrations")
	return 2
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
