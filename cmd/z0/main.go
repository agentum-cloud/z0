// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0 is the tool of the z0 library. `z0 generate [dir]` writes z0_gen.go, the list of the schema types of the package in
// dir (default "."); `z0 generate -check [dir]` writes nothing and exits 1 when the file is out of date, for CI. Exit codes: 0 ok,
// 1 error, 2 usage.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/agentum-cloud/z0/internal/generate"
)

const usage = "usage: z0 generate [-check] [dir]   write z0_gen.go, the list of the schema types of the package in dir (default .)"

// say prints one line; a failed write to a terminal has no better remedy.
func say(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "generate" {
		say(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "write nothing; exit 1 when z0_gen.go is out of date")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 1 {
		say(stderr, usage)
		return 2
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	if *check {
		stale, err := generate.Stale(dir)
		if err != nil {
			say(stderr, "z0:", err)
			return 1
		}
		if stale {
			say(stderr, "z0_gen.go is out of date: run go generate")
			return 1
		}
		say(stdout, "z0_gen.go: up to date")
		return 0
	}
	_, n, err := generate.Plan(dir)
	if err == nil {
		var changed bool
		if changed, err = generate.Generate(dir); err == nil && !changed {
			say(stdout, "z0_gen.go: up to date")
			return 0
		}
	}
	if err != nil {
		say(stderr, "z0:", err)
		return 1
	}
	say(stdout, "z0_gen.go:", n, "schemas")
	return 0
}
