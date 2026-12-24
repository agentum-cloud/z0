// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0 starts an application on the [z0 library] and keeps the list of its resources.
//
// Add it to a module of yours, and run it by go tool:
//
//	go get -tool github.com/agentum-cloud/z0/cmd/z0
//	go tool z0 init
//
// Your application has commands of its own (serve, ddl, migrate and more): they are those of [z0.Run], described in [operating].
//
// # z0 init [dir]
//
// Writes a first application into dir (the current directory by default), which must have a go.mod. It overwrites nothing: it stops when dir already
// has a main.go, dev.go, AGENTS.md, policy or z0.
//
//   - main.go runs the application.
//   - z0/schema/invoice.go is one resource, to change or to copy.
//   - policy/seed.json is the first rule: a person reaches the invoices they created, and no others.
//   - dev.go is a sign-in for a trial on your own machine, with no password. Delete it before you serve anyone.
//   - AGENTS.md tells a coding agent where the guide of z0 is.
//   - z0/migrations is where the migrations go.
//
// What to run next is the [quick start].
//
// # z0 generate [-check] [dir]
//
// Writes schemas_gen.go, the list of every type of the package in dir that embeds z0.Schema. The program gives it to z0.Run. The directive in main.go
// calls it, so go generate ./... is enough after you add a resource:
//
//	//go:generate go tool z0 generate ./z0/schema
//
// With dir/... it lists every package under dir, one for each part of a larger application, and adds Seed, one z0.WithSeed for each file
// <part>/seed/*.json:
//
//	//go:generate go tool z0 generate ./z0/app/...
//
//	func main() { z0.Run(app.All, app.Seed...) }
//
// With -check it writes nothing and exits with 1 when the file is out of date. Run it in CI: a resource that is not in the list is not served.
//
// # Exit codes
//
//   - 0: done
//   - 1: an error, or a list that is out of date
//   - 2: the command line is wrong, or dir cannot take a new application
//
// [z0 library]: https://pkg.go.dev/github.com/agentum-cloud/z0
// [z0.Run]: https://pkg.go.dev/github.com/agentum-cloud/z0#Run
// [operating]: https://github.com/agentum-cloud/z0/blob/main/docs/operating.md
// [quick start]: https://github.com/agentum-cloud/z0#try-it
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
