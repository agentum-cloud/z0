# Checking a change

`bin/check` is the gate: formatting, vet, golangci-lint, deadcode, the licences, the race tests of every module and the
security scanners. It prints the name of each step and its seconds, and the total at the end. `bin/check --fast [<base>]` vets and
lints only what the change can reach, runs only the tests it can reach and never runs the scanners; those tests run two at a time
(`Z0_FAST_JOBS=n` sets n, `Z0_FAST_JOBS=1` runs them one after the other; the full `bin/check` always runs one after the other, as it has
not been measured at two jobs). It is a loop for a change in progress and never a substitute for `bin/check`. `bin/check --pkg <dir>` checks one
package (gofmt, vet, golangci-lint, the race test) in the module that holds it: run it before asking for the gate.
Every mode runs a preflight right after the vet and lint, before any step that costs minutes: seven cheap tests (the layer rule, the
stability pin, the Go API golden, the OpenAPI golden and the three DDL goldens), a few seconds and no PostgreSQL.
A red preflight stops the gate before the race tests start; a renamed test fails it too, because exactly seven must pass.
`bin/check --preflight` runs only that step, and `z0vet` over the root module.
`z0vet` is the vet tool of this repository (`internal/z0vet`, a module of its own, so that z0's `go.mod` does not take `golang.org/x/tools`):
analyzers that every module is checked with, as `go vet -vettool`, in seconds and with no PostgreSQL. `layers` is the layer rule of
`TestLayers` (the same table, `internal/layerrule`) with the position of the import. `testglobal` reports a package variable that a test
assigns and the code of the package reads: the value belongs to the app (an option, a field of what runs) or to the test (a
parameter). A `sync/atomic` type or a comment `guarded by <mutex>` only stops the race and keeps the tests coupled through one package
global; `testglobal:serial` and why is for a variable that only the goroutine of the test reads. `txonly` reports a write, a `Begin` or a `BeginTx` that is not SERIALIZABLE on a pool or a connection (a plain
constant `SELECT` is allowed, `-txonly.reads` reports those too; the doc of the analyzer lists what it does not see); a function that must run outside `z0.Serializable` is in the table of
`internal/z0vet/txonly`, with its reason. `parshared` reports two tests that call `t.Parallel` and write one package-level `sync.Map` or map
under the same constant key (they run at the same time and read each other's value): give each test a key of its own. `panicvalue` reports the value of a `recover()` reaching a log, an error, a row or any call but as
its type: record `fmt.Sprintf("%T", p)` and a fixed message, because the value may hold a token or the app's data. `shape` keeps three rules of
the tree: a package below `internal/rest`, `internal/mcp` or `internal/explorer` reads records through the engine, never with `model.Tx`'s
`Get` or `List` (they skip the scope of the policy); a `time.Now` is written only at the places of the table of the analyzer, each with its reason
(a request takes its instant from `model.AtFrom`); the SQLSTATE of a retry (`40001`, `40P01`) is written only in `internal/postgres`, and everything
else runs a write by `z0.Serializable`. `layers` also keeps a module of `contrib/` to the root package, `storagetest`, `lifecycle` and its own
packages. `testhygiene` reports a `t.Setenv` (which stops a test from being
parallel) and a `time.Sleep` of a second or more in a test; a use the code under test needs by design carries `//testhygiene:ok <reason>`.
All seven fail the gate. Build it with `go build ./cmd/z0vet` in `internal/z0vet`
and run `go vet -vettool=<binary> -testglobal ./...` to run one analyzer alone.
`bin/check --static [<base>]` is the whole static part of `--fast` and stops before the heavy tests: the same plan, then gofmt, vet and
golangci-lint of the planned packages, the preflight, deadcode, the licences, generate, the migrations copy, vet and lint of the planned
modules, and a test compile (`go test -run '^$'`) of the planned packages and modules. It needs no PostgreSQL and no queue, so a lint,
format, golden, stability pin, migration or compile failure shows in a minute or two instead of after the tests of `--fast`; run it after
every commit. It prints that no test ran but the preflight and never replaces `--fast` or `bin/check`.
`bin/check --compile` answers one question, whether everything still compiles: gofmt, then `go build`, `go vet` and a test compile
(`go test -run '^$'`, which builds every test and runs none) in the root module and in every nested module. It runs no test, no linter and no
PostgreSQL, so it is quick, and it catches a changed signature that breaks a caller in another module. Run it after a story's own tests and
before `bin/check --fast`; it never replaces either.
`bin/check --web` is the gate of the browser package `contrib/ui/web` and nothing else: no Go, no PostgreSQL, no queue, about half a minute.
It runs `pnpm run web` (the TypeScript check, oxlint, ESLint with the local `z0` rules, dependency-cruiser, knip, jscpd and the Vitest
tests), then builds the app twice into two temporary folders and compares them byte for byte (the build must be reproducible), compares the
build with the committed `contrib/ui/dist` and checks `contrib/ui/dist.hash` (a source change needs `pnpm run build` and a commit of both), then
checks that every production dependency is under MIT, ISC, Apache-2.0, BSD-2-Clause, BSD-3-Clause or 0BSD. The full `bin/check` runs it
as a step (after the licences) when `contrib/ui/web/node_modules` exists. A machine that never ran `pnpm install --frozen-lockfile` in that
folder skips it and the gate prints `web: skipped (no contrib/ui/web/node_modules)`. The merge gate (`tools/pregate` of the hub harness)
installs the lockfile and sets `Z0_WEB=1`, which makes a missing `node_modules` a failure, not a skip. `--fast` and `--static` never run it.

## The scanners

`bin/scan` runs `gosec` and `govulncheck` in every module of the tree (every `go.mod`). It is a step of the full `bin/check` (not of `--fast`).

- A scanner that did not really scan fails the gate. gosec must scan exactly the non-test `.go` files that `go list` knows for the
  module, with no Go error; a skipped file, a file it could not load and a module scanned as empty all fail. Each run
  starts from a fresh report, and a missing report or a gosec exit status other than 0 or 1 fails. A non-test `.go` file that a build
  constraint (`//go:build linux`, `ignore`, a `_windows.go` name) leaves out on this machine fails too, because no scanner would read
  it: remove the constraint, or name the file in `allow_unscanned` at the top of `bin/scan` with its reason (none today). govulncheck must end
  with one of its two clean verdicts; a load error or a missing network fails.
- A finding that is not a defect carries `#nosec Gxxx -- reason` on its line, the reason one true sentence. No rule and no directory
  is excluded. Test files are not scanned (gosec's `-tests=false`): they hold fixtures that look like credentials.
- `bin/scan --test` checks those verdicts on fake scanner output and runs no scanner; `bin/check` runs it first.

Install the two tools once per machine, at the versions pinned at the top of `bin/scan`:

```sh
go install github.com/securego/gosec/v2/cmd/gosec@v2.30.0
go install golang.org/x/vuln/cmd/govulncheck@v1.9.0
```

Install them again whenever the Go of the machine changes its minor version: a gosec built by an older Go cannot read newer syntax and
skips the file. `bin/scan` tells you which tool is missing or stale and prints the command to run.

## Fuzz targets

A parser has a `FuzzXxx` target, in a `fuzz_test.go` (or `*_fuzz_test.go`) beside it, with its seed inputs in
`testdata/fuzz/FuzzXxx/` of the package. Each target asserts an invariant (a document that parses writes JSON that parses to the same
JSON; a mutated token never verifies as another payload; a validator answers the same twice), not only that nothing panics.
`go test` and `bin/check` run the seeds as ordinary tests; they fuzz nothing.

To fuzz one target for a minute, from the module that holds it (one target at a time, `-run '^$'` skips the other tests):

```sh
cd internal/condition
go test -run '^$' -fuzz '^FuzzParseNode$' -fuzztime 1m
```

Targets: `FuzzParseNode`, `FuzzParseAtom` and `FuzzParseDuration` (`internal/condition`), `FuzzPointerRoundTrip` and
`FuzzResolvePointer` (`internal/model`), `FuzzPublicFault` (the root package), `FuzzVerifyMutated`,
`FuzzVerifyForged` and `FuzzParseJWKS` (`contrib/identity/internal/jose`).

When the fuzzer finds a failure it writes the input to `testdata/fuzz/FuzzXxx/<hash>` and prints it. Fix the code (or the invariant,
if it was wrong), keep that file as a seed, and run `go test` again: the input is now a regression test. Inputs the fuzzer found that
did not fail stay in the Go build cache, not in the tree.
