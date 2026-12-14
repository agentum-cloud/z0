// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package txonly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestTxonly: a write, a Begin or a BeginTx that is not SERIALIZABLE, and a Query that is not a plain SELECT, on a pool or a connection,
// are reported; a plain read, a call on a transaction, a transaction at SERIALIZABLE, a function of the table of exceptions and a test
// file are not.
//
//testhygiene:serial writes allowedFuncs, package state other tests share
func TestTxonly(t *testing.T) {
	allowedFuncs["p.allowedRunner"] = "test: it begins the transaction itself"
	allowedFuncs["p.store.allowedMethod"] = "test: a method of a type"
	t.Cleanup(func() { delete(allowedFuncs, "p.allowedRunner"); delete(allowedFuncs, "p.store.allowedMethod") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "p")
}

// TestTxonlyReads: with the flag -reads a plain read is reported too.
func TestTxonlyReads(t *testing.T) {
	t.Parallel()
	if err := Analyzer.Flags.Set("reads", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Analyzer.Flags.Set("reads", "false") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "r")
}

// TestAllowedPackage: a package of allowedPkgs is not looked at.
//
//testhygiene:serial writes allowedPkgs, package state other tests share
func TestAllowedPackage(t *testing.T) {
	allowedPkgs["allowed"] = "test: a package that is not the library"
	t.Cleanup(func() { delete(allowedPkgs, "allowed") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "allowed")
}

// TestStaleException: an entry of allowedFuncs that names no function of its package (the function was renamed or deleted) is reported
// at the package clause; one that names a function that exists is not.
//
//testhygiene:serial writes allowedFuncs, package state other tests share
func TestStaleException(t *testing.T) {
	for _, k := range []string{"stale.gone", "stale.store.gone", "stale.nothere.m", "stale.present", "stale.store.here"} {
		allowedFuncs[k] = "test"
		t.Cleanup(func() { delete(allowedFuncs, k) })
	}
	analysistest.Run(t, analysistest.TestData(), Analyzer, "stale")
}

// TestExceptionsNameExistingPackages: every package of the two tables of z0's own is a directory of the repository (a read of the file
// system: the analyzer only sees the packages it is run on, so a package that was moved cannot be found by it).
func TestExceptionsNameExistingPackages(t *testing.T) {
	t.Parallel()
	check := func(table, key, pkg string) {
		dir, ok := strings.CutPrefix(pkg, z0Module+"/")
		if !ok {
			return // an entry of a test
		}
		if st, err := os.Stat(filepath.Join("..", "..", "..", filepath.FromSlash(dir))); err != nil || !st.IsDir() {
			t.Errorf("%s: %q names a package that is not a directory of the repository", table, key)
		}
	}
	for k := range allowedFuncs {
		pkg, _ := splitKey(k)
		check("allowedFuncs", k, pkg)
	}
	for k := range allowedPkgs {
		check("allowedPkgs", k, k)
	}
}
