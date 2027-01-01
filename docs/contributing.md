# Checking a change

How to propose a change is [CONTRIBUTING.md](../CONTRIBUTING.md). This page says what each check does.

`bin/check` is the gate: formatting, vet, golangci-lint, deadcode, the licences, the race tests of every module and the security scanners. It prints the name of each step and its seconds, and the total at the end. One part of it at a time:

| Command | What it does |
|---|---|
| `bin/check --compile` | whether everything still compiles: run it after every commit |
| `bin/check --pkg <dir>` | one package (gofmt, vet, golangci-lint, the race test) in the module that holds it: run it before asking for the gate |
| `bin/check --preflight` | the cheap tests alone |
| `bin/check --static` | the gate without its tests |
| `bin/check --tests <job>...` | the tests of the jobs named: `root`, a module, or `rest`; `root:1` and `root:2` are the halves of one |
| `bin/check --docs` | what a change of documents alone can break |
| `bin/check --web` | the browser package alone |
| `bin/check --web-e2e` | a real app in a browser |

CI runs the gate in the parts `--static`, `--tests` and `--web-e2e`, each on a machine of its own.
The tests of the root and of each module run two at a time (`Z0_FAST_JOBS=n` sets n, `Z0_FAST_JOBS=1` runs them one after the other).

## The preflight

It runs right after the vet and lint, before any step that costs minutes, in a few seconds and with no PostgreSQL:

- nine cheap tests: the layer rule, the one home of what is live, the stability pin, the Go API golden, the OpenAPI golden, the three DDL goldens and identity's SQL file in the migrations of `examples/identity`;
- then `z0vet` over every module of the tree (each `go.mod`).

A red preflight stops the gate before the race tests start. A renamed test fails it too, because each of the eight must pass.

## `z0vet`

It is the vet tool of this repository (`internal/z0vet`, a module of its own, so that z0's `go.mod` does not take `golang.org/x/tools`): analyzers that every module is checked with, as `go vet -vettool`, in seconds and with no PostgreSQL. All of them fail the gate.

To run one analyzer alone, build it with `go build ./cmd/z0vet` in `internal/z0vet` and run `go vet -vettool=<binary> -txonly ./...`.

- **`layers`** is the layer rule of `TestLayers` (the same table, `internal/layerrule`) with the position of the import.
  It also keeps a module of `contrib/` to the root package, `storagetest` and its own packages, with one pair that may (`contrib/identity` uses `contrib/mail`, whose messages it writes; the table is in the analyzer).
- **`txonly`** reports a write, a `Begin` or a `BeginTx` on a pool or a connection that is not in a transaction of z0's own (the internal transaction runner, which chooses the level of its case).
  - A plain constant `SELECT` is allowed (`-txonly.reads` reports those too), and the doc of the analyzer lists what it does not see.
  - A function that must run outside the internal transaction runner is in the table of `internal/z0vet/txonly`, with its reason.
- **`parshared`** reports two tests that call `t.Parallel` and write one package-level `sync.Map` or map under the same constant key: they run at the same time and read each other's value. Give each test a key of its own.
- **`panicvalue`** reports the value of a `recover()` reaching a log, an error, a row or any call but as its type. Record `fmt.Sprintf("%T", p)` and a fixed message, because the value may hold a token or the app's data.
- **`shape`** keeps three rules of the tree:
  - a package below `internal/rest`, `internal/mcp` or `internal/explorer` reads records through the engine, never with `model.Tx`'s `Get` or `List` (they skip the scope of the policy);
  - a `time.Now` is written only at the places of the table of the analyzer, each with its reason (a request takes its instant from `model.AtFrom`);
  - the SQLSTATE of a retry (`40001`, `40P01`) is written only in `internal/postgres`, and everything else runs a write by the internal transaction runner.
- **`testhygiene`** reports three things in a test:
  - a `t.Setenv`, which stops a test from being parallel;
  - a `time.Sleep` of a second or more. A use the code under test needs by design carries `//testhygiene:ok <reason>`;
  - a top-level test that does not call `t.Parallel()`: `go test` runs such tests first, one at a time.
    A test that shares the state of the process (the `slog` default, the environment, a package variable other tests read) says why in its doc comment, `//testhygiene:serial <reason>`.
- **`clock`** reports an instant of Go's clock (`time.Now`, `z0.At`, a `Request`'s `At`, or a value made of one) written into a column that the package's SQL (its constants and its `migrations/*.sql`) compares with the database's clock.
  Two clocks order that column by their skew. Let the database stamp it, or mark a use by design `//z0vet:clock <reason>`.
- **`claims`** keeps a verifier's `Principal` behind the admission:
  - only `authConfig.call` calls a `Verifier`, and only `admit` calls it;
  - `$request.token` (a `model.Token` with `Claims`) is built in `into` alone;
  - a `Principal`'s `Claims` are set by the admission and the engine's own functions alone;
  - every `Principal` given to `into` comes from `admit` (or `stdio`) or is the engine's own (`asPrincipal`).

## Whether it compiles

`bin/check --compile` runs gofmt, then `go build`, `go vet` and a test compile (`go test -run '^$'`, which builds every test and runs none) in the root module and in every nested module. It runs no test, no linter and no PostgreSQL, so it is quick.

It catches a changed signature that breaks a caller in another module, and it never replaces the tests or `bin/check`.
Every tracked example is built by it, and a build tag (`//go:build x`) must be in the gate's `-tags`, or no step compiles that file.

## The browser package

`bin/check --web` is the gate of `contrib/ui/web` and nothing else: no Go, no PostgreSQL, no queue, about half a minute.

1. `pnpm run web`: the TypeScript check, oxlint, ESLint with the local `z0` rules, dependency-cruiser, knip, jscpd and the Vitest tests.
2. It builds the app twice into two temporary folders and compares them byte for byte: the build must be reproducible.
3. It compares the build with the committed `contrib/ui/dist` and checks `contrib/ui/dist.hash`: a source change needs `pnpm run build` and a commit of both.
4. It checks that every production dependency is under MIT, ISC, Apache-2.0, BSD-2-Clause, BSD-3-Clause or 0BSD.
5. `pnpm run consumer` packs the two npm packages, installs them in an empty folder outside the repository, and compiles and builds there the page of `examples/ui-page`.
   The build is looked at and thrown away; with `--write` it goes to `examples/ui-page/web/dist`, where git keeps a placeholder alone, so that Go builds, vets and tests the example with no Node.
   The lockfile of the folder is made of the workspace's, so no registry is asked.

**Where it runs.** The full `bin/check` runs it as a step (after the licences) when `contrib/ui/web/node_modules` exists.

- A machine that never ran `pnpm install --frozen-lockfile` in that folder skips it, and the gate prints `web: skipped (no contrib/ui/web/node_modules)`. The tests of `examples/frontend-server` run a program on Node with the packages of that folder, and are skipped where it is not installed.
- CI installs the lockfile and sets `Z0_WEB=1`, which makes a missing `node_modules` a failure, not a skip.
- CI also runs `pnpm run headless` in that folder: it installs the archive of `@agentum-cloud/z0-sdk` in a folder outside the repository and runs the program of its README.
  It asks the npm registry, so `bin/check` leaves it out; run it after a change of the SDK.

## The app in a browser

`bin/check --web-e2e` opens a real app in a browser: the resources of `examples/orders` with the pages of `contrib/ui`, over TLS, on the PostgreSQL of the tests.

- **The browsers.** Playwright uses it in Chromium and then in WebKit, each with an app of its own (`bin/check --web-e2e webkit` is one of them alone).
- **The people.** Four people of different rights (`contrib/ui/web/e2e`). What a test changes, it has made as one of them, whose records the others do not read.
- **What every screen must have, light and dark:** no violation of its `Content-Security-Policy`, no error in the console, nothing that axe finds, no sideways scroll at 320 pixels or at 200 % zoom, no control under 24 pixels or over another.
- Every link and button that a screen draws is found and clicked, and one that does nothing fails; and the keyboard opens and closes what the mouse does.

Then the other examples are used:

1. `examples/orders` as its README starts it, by Alice, Bob and Alice's AI.
2. `examples/identity`, where people sign in: with a password, a code, a passkey (Chromium has an authenticator made of software), over an old session and after one was ended elsewhere.
   In Chromium the same application is then served at a new address and its old one, and the passkeys of either sign in at both.
3. `examples/erp`, where two owners read, ask for, approve and put in force a change of a rule.
4. `examples/ui-page`, a page of an application's own, which is built first from the packed packages.
5. A shop on its first day, whose owner chooses who may use what, on a desk and on a phone (`TestARuleIsChosenInABrowser` of `contrib/ui`).
   In another one she changes the lines of a rule and their conditions by the keyboard, has it count and add up, and the others may then what they say (`TestALineIsChangedInABrowser`).
   What the pages offer for a line is also asked of the service, for every resource of the shop, of `examples/orders` and of the ERP, without a browser (`TestWhatIsOfferedForALineIsSaved`).
6. What `z0 init` makes, in Chromium: the owner's first sign-in by the code of the inbox, an invoice, an invitation, and a second person who is refused.

`TestAStrangerStartsAnApplication` of `cmd/z0` runs the three commands of [start.md](start.md) from the archives of the modules, with Docker. `bin/check` asks for it (`Z0_TEST_DOCKER=1`).

It takes about nine minutes once the servers of `compose.yaml` run and the browsers are installed:

```sh
cd contrib/ui/web && pnpm install --frozen-lockfile && pnpm exec playwright install chromium webkit
```

Where they are missing the step says so and is skipped, unless `Z0_WEB=1`. The full `bin/check` runs it after the tests, and CI runs each browser on a machine of its own.

- `Z0_TEST_TIMEOUT` is the time each of its `go test` has, as for the other tests (40 minutes; CI gives 90).
- **Playwright's WebKit is not Safari**: look at a release there too. Firefox is not in the gate: with it installed, `Z0_WEB_E2E=1 Z0_WEB_FIREFOX=1 go test -run TestTheSignInInABrowser .` in `examples/identity` signs in there.

**Look at the pictures after a change of what is drawn: no test sees that a page is ugly.** `sh scripts/pictures.sh <folder>`, in the same folder, takes a picture of each screen at 390, 768 and 1440 pixels, light and dark.

| After the folder | The pictures |
|---|---|
| `identity` | each page of the sign-in |
| `erp` | the rules and the approvals |
| `ui-page` | a page of an application's own (after `pnpm run consumer --write`) |
| `choose` | the first rules of an application, chosen by its owner |

`sh scripts/pictures.sh ../../../docs/screens readme` makes the pictures of the README and of `docs/ui.md` anew, after a change of what they show; it needs `cwebp`.

A release of the two npm packages, `@agentum-cloud/z0-sdk` and `@agentum-cloud/z0-ui`, goes to npm by `.github/workflows/publish-sdk.yml`, run by hand on the tag of the release (`gh workflow run publish-sdk.yml --ref v0.7.0`).

1. Before the tag, both have the version of the release in their `package.json`, and `pnpm run build` writes `contrib/ui/dist` again.
2. The workflow stages the two archives.
3. A maintainer approves each on npmjs.com with a second factor, **the client first**: the interface depends on it at the same version, and cannot be installed before it is there.

When one was sent and the other failed, run it again with `-f packages=z0-ui` (or `z0-sdk`): npm takes a version once.

**A name comes to npm by hand**, because only a package that is there has settings. For the first release of one, a maintainer sends the archive that `pnpm pack` makes at the tag with `npm publish <archive> --access public`, and the other goes by the workflow.
From then on npm trusts the workflow by a trusted publisher in the settings of each package: this repository, the file `publish-sdk.yml`, the environment `npm`, and staging only.
Make it on the day of the first release that uses it: npm drops one that has published nothing within two days.

The tests of the root package are one file for each subject (`policy_test.go`, `flow_wait_test.go`), because GitHub shows every file of the root above the
README. A new test goes into the file of its subject, under the `// ---- name ----` line of what it tests, or under a new one (`git blame -C` shows the history of a part);
TestTheRootHasOneTestFileForEachSubject counts the files.

## The tools

`bin/check` needs the Go of `go.mod`, Docker for the servers of `compose.yaml`, and two programs, at the versions CI installs
(`.github/workflows/check.yml`); the scanners below are two more, and Node with pnpm only for the browser package:

```sh
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
go install golang.org/x/tools/cmd/deadcode@v0.52.0
```

## The scanners

`bin/scan` runs `gosec` and `govulncheck` in every module of the tree (every `go.mod`). It is a step of `bin/check`.

- **A scanner that did not really scan fails the gate.** Each run starts from a fresh report, and a missing report or a gosec exit status other than 0 or 1 fails.
  - gosec must scan exactly the non-test `.go` files that `go list` knows for the module, with no Go error. A skipped file, a file it could not load and a module scanned as empty all fail.
  - A non-test `.go` file that a build constraint (`//go:build linux`, `ignore`, a `_windows.go` name) leaves out on this machine fails too, because no scanner would read it.
    Remove the constraint, or name the file in `allow_unscanned` at the top of `bin/scan` with its reason (none today).
  - govulncheck must end with one of its two clean verdicts; a load error or a missing network fails.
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
