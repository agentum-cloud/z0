// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// rcSites are the places of the code that run a transaction at READ COMMITTED (isolation is chosen per case), each with the
// test that fences it: the anomaly the choice rules out is named beside the site, and the test fails if a SERIALIZABLE transaction comes to read
// what the site writes, or the site runs at another level. A site is "<file>: <function>" ("(package)" for a package-level declaration). A new
// site fails TestEveryReadCommittedSiteIsListed until it is named here with its fence: txonly does not see the level inside
// Run's options, so this list is the one machine check of where z0 leaves SERIALIZABLE.
var rcSites = map[string]string{
	"owners_database.go: holdOwners":                  "TestProtectedOwnersHeldThroughCommit",        // ordered locks during the declaration
	"internal/postgres/store.go: Run":                 "TestRunLevelsAreTheOptions",                  // the one runner: the level is the option's
	"internal/postgres/store.go: ReadCommitted":       "TestNoSerializableTransactionReadsTheOutbox", // the outbox's claim, end and purge, the registry's prune
	"internal/postgres/outbox.go: Beat":               "TestTheHeartbeatIsTheDatabaseClock",          // the instance registry (the outbox's)
	"internal/postgres/outbox.go: Leave":              "TestARestartWithAnotherHandlerSet",
	"internal/postgres/outbox_admin.go: OutboxSteps":  "TestTheOutboxStatementsRunAtReadCommitted", // an operator's requeue and discard of one row
	"internal/postgres/filerows.go: readCommitted":    "TestNoSerializableReadOfTheFilesMatchesAFreshRow",
	"internal/postgres/filerows.go: NewFile":          "TestTheUploadStatementsRunAtReadCommitted",
	"internal/postgres/filerows.go: StoreFile":        "TestAStoreFileBlockedByADoomWritesNothing",
	"internal/postgres/filerows.go: DropFile":         "TestTheUploadStatementsRunAtReadCommitted",
	"internal/postgres/files.go: Put":                 "TestAChunkBlockedByADoomWritesNothing",
	"internal/postgres/files.go: Delete":              "TestADoomWaitsForAChunkAndTheWipeDeletesIt",
	"internal/outbox/outbox.go: claim":                "TestTwoBatchClaimsAtOnceTakeDisjointRows",    // a batch claim: SKIP LOCKED rows, one id each, the fence (level: TestTheRunnerUsesReadCommittedAlone)
	"internal/outbox/outbox.go: run":                  "TestAStaleEndOfALostClaimChangesNothing",     // the end of a row: one UPDATE under the claim's own id (level: TestTheRunnerUsesReadCommittedAlone)
	"internal/outbox/outbox.go: purge":                "TestNoSerializableTransactionReadsTheOutbox", // delivered rows (final) and the registry's prune (level: TestTheRunnerUsesReadCommittedAlone)
	"contrib/identity/identity.go: readCommitted":     "TestTheLogoutTheTouchAndTheRequestRunAtReadCommitted",
	"contrib/identity/logout.go: signOut":             "TestALogoutRacingAnEndOfTheSessionEndsItOnce",
	"contrib/identity/authorize.go: storeRequest":     "TestAuthRequestIsReadByDigestOrByThePruneOnly",
	"contrib/identity/authorize.go: consentSubmit":    "TestAuthRequestIsReadByDigestOrByThePruneOnly",      // the consume of a refused consent: one conditional UPDATE by digest (level: TestTheLogoutTheTouchAndTheRequestRunAtReadCommitted)
	"contrib/identity/request_error.go: answerStored": "TestAuthRequestIsReadByDigestOrByThePruneOnly",      // the consume of a stored error: one conditional UPDATE by digest (level: TestTheLogoutTheTouchAndTheRequestRunAtReadCommitted)
	"contrib/identity/pagelogin.go: useBrowser":       "TestATouchBlockedByAnEndWritesNothing",              // the touch of a browser session
	"contrib/identity/passkey.go: passkeyOptions":     "TestThePasskeyOptionsInsertRunsAtReadCommitted",     // the blind challenge insert: no false pivot for another user's write (Passkey.opts_commutes)
	"contrib/identity/session.go: pruneCodes":         "TestThePruneOfCodesRunsAtReadCommitted",             // the prune's delete of expired codes
	"contrib/identity/session.go: prune":              "TestPasskeyChallengeIsReadByDigestOrByThePruneOnly", // the passkey challenges' prune, one chunk per transaction: a pruned row is one no ceremony could spend (Passkey.prune_invisible_run; level: TestThePasskeyChallengePruneRunsAtReadCommitted)
	"contrib/identity/throttle.go: (package)":         "TestNoSerializableTransactionReadsTheAttempts",      // attemptTx: the three writes of attempt
}

// rcMarks are the ways a site asks for READ COMMITTED: the option of the internal transaction runner, a module's or the store's runner, RunOptions.ReadCommitted
// set, pgx's level named.
var rcCalls = []string{"ReadCommittedTx", "readCommitted", "ReadCommitted"}

// rcIn is the READ COMMITTED marks inside n: a call of a runner, a literal ReadCommitted: true, the selector pgx.ReadCommitted.
func rcIn(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(x ast.Node) bool {
		switch e := x.(type) {
		case *ast.CallExpr:
			switch f := e.Fun.(type) {
			case *ast.SelectorExpr:
				found = found || slices.Contains(rcCalls, f.Sel.Name)
			case *ast.Ident:
				found = found || f.Name == "ReadCommittedTx" || f.Name == "readCommittedTx"
			}
		case *ast.KeyValueExpr:
			if k, ok := e.Key.(*ast.Ident); ok && k.Name == "ReadCommitted" {
				if v, ok := e.Value.(*ast.Ident); ok && v.Name == "true" {
					found = true
				}
			}
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok && x.Name == "pgx" && e.Sel.Name == "ReadCommitted" {
				found = true
			}
		}
		return !found
	})
	return found
}

// rcSitesOf walks the Go sources of the tree that are not tests and answers every site with a READ COMMITTED mark, and the names of every test.
func rcSitesOf(t *testing.T, root string) (sites []string, tests map[string]bool) {
	t.Helper()
	tests = map[string]bool{}
	testFunc := regexp.MustCompile(`(?m)^func (Test\w+)\(`)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "_archive" || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, "_test.go") {
			for _, m := range testFunc.FindAllStringSubmatch(string(src), -1) {
				tests[m[1]] = true
			}
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+"/"))
		if strings.HasPrefix(rel, "internal/z0vet/") { // the analyzers name the levels as text they look for, and run nothing
			return nil
		}
		for _, decl := range f.Decls {
			where := "(package)"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				where = fd.Name.Name
			}
			if rcIn(decl) {
				sites = append(sites, rel+": "+where)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(sites)
	return slices.Compact(sites), tests
}

// Every READ COMMITTED site of the code is listed in rcSites with its fence test, and every entry names a site that exists and a test that does.
func TestEveryReadCommittedSiteIsListed(t *testing.T) {
	t.Parallel()
	sites, tests := rcSitesOf(t, "../..")
	var bad []string
	for _, s := range sites {
		if _, ok := rcSites[s]; !ok {
			bad = append(bad, s+": runs at READ COMMITTED and is not in rcSites of internal/repo: name the anomaly it rules out beside it, write its fence test, and list it")
		}
	}
	for s, fence := range rcSites {
		if !slices.Contains(sites, s) {
			bad = append(bad, "rcSites names "+s+", which runs nothing at READ COMMITTED: drop the entry")
		}
		if !tests[fence] {
			bad = append(bad, "rcSites names the fence "+fence+" of "+s+", which is no test of the tree")
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Error("\n" + strings.Join(bad, "\n"))
	}
}

// The walk finds each form of the mark: the option, a runner's call, the literal option and pgx's level; a SERIALIZABLE site has none.
func TestTheReadCommittedMarksAreFound(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{
		"package a\nfunc f() { _ = runTransaction(ctx, p, fn, readCommittedTx()) }":                       true,
		"package a\nfunc f() { _ = m.readCommitted(ctx, fn) }":                                            true,
		"package a\nfunc f() { _ = s.Store.ReadCommitted(ctx, fn) }":                                      true,
		"package a\nfunc f() { _ = s.runWith(ctx, RunOptions{ReadCommitted: true}, fn) }":                 true,
		"package a\nvar o = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}":                                   true,
		"package a\nfunc f() { _ = z0.Serializable(ctx, p, fn); _ = RunOptions{ReadCommitted: false} }":   false,
		"package a\nfunc f() { _ = s.runWith(ctx, RunOptions{ReadOnly: true}, fn); _ = o.ReadCommitted }": false,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "a.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := slices.ContainsFunc(f.Decls, func(d ast.Decl) bool { return rcIn(d) })
		if got != want {
			t.Errorf("%q: found %v, want %v", src, got, want)
		}
	}
}
