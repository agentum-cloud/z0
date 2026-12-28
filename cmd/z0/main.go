// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0 makes an application on the [z0 library] and keeps the list of its resources.
//
//	go run github.com/agentum-cloud/z0/cmd/z0@latest init shop
//	cd shop
//	docker compose up
//
// Your application has commands of its own (serve, ddl, migrate and more): they are those of [z0.Run], described in [operating].
//
// # z0 init [name] [--module PATH] [--owner ADDRESS]
//
// Makes the directory name with a whole application in it: people sign in by mail, have screens at /app, and there is one resource with an action. Nobody
// may use that until the owner chooses who may, on the screen: it is data in the application, and in no file. It needs the network once, for the modules. It asks nothing, and makes nothing when the directory is not empty.
//
//   - main.go lists the modules, one on a line; deploy.go reads what differs from one machine to another.
//   - z0/schema/invoice.go is one resource, to change or to copy.
//   - z0/migrations holds the SQL of the tables, which PostgreSQL reads when it is new.
//   - compose.yaml runs it on your own machine with a database and an inbox; the Dockerfile is for a server too.
//   - .env holds the keys of this machine, made for it. README.md says how it runs, and AGENTS.md tells a coding agent where the guide of z0 is.
//   - .agents/skills/z0-business-app/SKILL.md and .claude/skills/z0-business-app/SKILL.md, the same file twice, are the skill of a coding agent.
//
// --module is the path of the Go module (example.com/name by default). --owner is the address of the person who owns the rules: owner@example.test by
// default, whose mail only the inbox gets. With no name the application is made in the current directory, which may have a go.mod.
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
// It also brings each of the two files of the skill that lies beside the go.mod of that package to its own version, and says so. It makes none that is not
// there: delete the skill, and it stays away. A file without the line that says so is yours, and stays as it is. Words of your own go into AGENTS.md, which
// z0 does not write again.
//
// With -check it looks at schemas_gen.go alone, writes nothing and exits with 1 when the file is out of date. Run it in CI: a resource that is not
// in the list is not served.
//
// # Exit codes
//
//   - 0: done
//   - 1: an error, or a list that is out of date
//   - 2: the command line is wrong, or the directory cannot take a new application
//
// [z0 library]: https://pkg.go.dev/github.com/agentum-cloud/z0
// [z0.Run]: https://pkg.go.dev/github.com/agentum-cloud/z0#Run
// [operating]: https://github.com/agentum-cloud/z0/blob/main/docs/operating.md
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/agentum-cloud/z0/internal/generate"
)

const usage = `usage: z0 init [name] [--module PATH] [--owner ADDRESS]   make the directory name with a whole application: docker compose up runs it
                                    (no name: in this directory)
       z0 generate [-check] [dir]   write schemas_gen.go, the list of the schema types of the package in dir (default .);
                                    dir/... lists every module package under dir and adds Seed, one WithSeed per <module>/seed/*.json`

// say prints one line; a failed write to a terminal has no better remedy.
func say(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // an init that is stopped leaves nothing behind
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "generate" && args[0] != "init") {
		say(stderr, usage)
		return 2
	}
	if args[0] == "init" {
		return runInit(ctx, args[1:], stdout, stderr, release)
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
	changed := false
	if err == nil {
		changed, err = generate.Generate(dir)
	}
	if err != nil {
		say(stderr, "z0:", err)
		return 1
	}
	if changed {
		say(stdout, "schemas_gen.go:", n, "schemas")
	} else {
		say(stdout, "schemas_gen.go: up to date")
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		keepSkill(dir, info.Main.Version, stdout, stderr)
	}
	return 0
}

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer, get func() ([][]string, error)) int {
	s := starter{out: stdout, get: get}
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	fs.StringVar(&s.module, "module", "", "")
	fs.StringVar(&s.owner, "owner", "", "")
	err := fs.Parse(args)
	if err == nil && fs.NArg() > 0 { // the flags may stand behind the name too
		s.dir = fs.Arg(0)
		err = fs.Parse(fs.Args()[1:])
	}
	if err != nil || fs.NArg() > 0 {
		say(stderr, usage)
		return 2
	}
	err = s.create(ctx)
	var r refusal
	switch {
	case err == nil:
		return 0
	case errors.As(err, &r):
		say(stderr, "z0 init:", err)
		return 2
	default:
		say(stderr, "z0 init:", err)
		return 1
	}
}
