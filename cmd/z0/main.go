// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0 is the tool of the z0 library. `z0 init -owner ID [-meta T] [dir]` writes a first application (main.go, one example schema, z0/migrations,
// policy/seed.json) into a directory that has a go.mod and neither main.go, z0 nor policy; `z0 generate [dir]` writes schemas_gen.go, the list of the schema types of the package in
// dir (default "."); `z0 generate -check [dir]` writes nothing and exits 1 when the file is out of date, for CI. Exit codes: 0 ok,
// 1 error, 2 usage.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/agentum-cloud/z0/internal/generate"
)

const usage = `usage: z0 init -owner ID [-owner ID ...] [-anyone] [-meta T] [dir]   write main.go, an example schema, z0/migrations and policy/seed.json into dir (default .); T names the meta rows (person-only, four-eyes, policy-admin)
       z0 generate [-check] [dir]   write schemas_gen.go, the list of the schema types of the package in dir (default .)`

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

// stringList is a flag that may be given more than once.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	meta := fs.String("meta", "person-only", "the meta rows of the seed: "+strings.Join(metaTemplates, ", "))
	var owners stringList
	fs.Var(&owners, "owner", "the actor id of an admin who may change the policy; repeat it for more admins (default: the one id of Z0_OWNER)")
	anyone := fs.Bool("anyone", false, "let EVERY person who signs in change the policy (the start line names it)")
	if fs.Parse(args) != nil || fs.NArg() > 1 {
		say(stderr, usage)
		return 2
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	if len(owners) == 0 && os.Getenv("Z0_OWNER") != "" {
		owners = stringList{os.Getenv("Z0_OWNER")}
	}
	err := initApp(dir, *meta, owners, *anyone, stdout)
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
