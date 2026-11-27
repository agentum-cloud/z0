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

const usage = "usage: z0 generate [-check] [dir]   write z0_gen.go, the list of the schema types of the package in dir (default .)\n"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "generate" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "write nothing; exit 1 when z0_gen.go is out of date")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	if *check {
		stale, err := generate.Stale(dir)
		if err != nil {
			fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		if stale {
			fmt.Fprintln(stderr, "z0_gen.go is out of date: run go generate")
			return 1
		}
		fmt.Fprintln(stdout, "z0_gen.go: up to date")
		return 0
	}
	_, n, err := generate.Plan(dir)
	if err == nil {
		var changed bool
		if changed, err = generate.Generate(dir); err == nil && !changed {
			fmt.Fprintln(stdout, "z0_gen.go: up to date")
			return 0
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	fmt.Fprintf(stdout, "z0_gen.go: %d schemas\n", n)
	return 0
}
