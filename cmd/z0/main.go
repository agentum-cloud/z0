// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0 is the tool of the z0 library. `z0 init [dir]` writes a first application (main.go, one example schema, its first
// permission table, a trial login, a pointer for an AI agent, z0/migrations) into a directory that has a go.mod and none of main.go, dev.go, AGENTS.md, policy and z0; `z0 generate [dir]` writes schemas_gen.go, the list of the schema types of the package in
// dir (default "."), or for `z0 generate dir/...` the schema types of every module package under dir and `Seed`, one z0.WithSeed per
// <module>/seed/*.json file (run as z0.Run(app.All, app.Seed...)); `z0 generate -check [dir]` writes nothing and exits 1 when the file is out of date, for CI. Exit codes: 0 ok,
// 1 error, 2 usage.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/agentum-cloud/z0/internal/generate"
)

const usage = `usage: z0 init [dir]   write main.go, dev.go (a trial login), AGENTS.md (for an AI agent), policy/seed.json, an example schema and z0/migrations into dir (default .)
       z0 generate [-check] [dir]   write schemas_gen.go, the list of the schema types of the package in dir (default .);
                                    dir/... lists every module package under dir and adds Seed, one WithSeed per <module>/seed/*.json`

// say prints one line; a failed write to a terminal has no better remedy.
func say(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "generate" && args[0] != "init") {
		say(stderr, usage)
		return 2
	}
	if args[0] == "init" {
		return runInit(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {} // the flag package says what is wrong; the usage is ours, once
	check := fs.Bool("check", false, "write nothing; exit 1 when schemas_gen.go is out of date")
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
			say(stderr, "schemas_gen.go is out of date: run go generate")
			return 1
		}
		say(stdout, "schemas_gen.go: up to date")
		return 0
	}
	_, n, err := generate.Plan(dir)
	if err == nil {
		var changed bool
		if changed, err = generate.Generate(dir); err == nil && !changed {
			say(stdout, "schemas_gen.go: up to date")
			return 0
		}
	}
	if err != nil {
		say(stderr, "z0:", err)
		return 1
	}
	say(stdout, "schemas_gen.go:", n, "schemas")
	return 0
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	if fs.Parse(args) != nil || fs.NArg() > 1 {
		say(stderr, usage)
		return 2
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	err := initApp(dir, stdout)
	var r refusal
	switch {
	case err == nil:
		return 0
	case errors.As(err, &r):
		say(stderr, "z0 init:", err)
		return 2
	default:
		say(stderr, "z0:", err)
		return 1
	}
}
