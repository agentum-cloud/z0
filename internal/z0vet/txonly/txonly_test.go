// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package txonly

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestTxonly: a write, a Begin or a BeginTx that is not SERIALIZABLE, and a Query that is not a plain SELECT, on a pool or a connection,
// are reported; a plain read, a call on a transaction, a transaction at SERIALIZABLE, a function of the table of exceptions and a test
// file are not.
func TestTxonly(t *testing.T) {
	allowedFuncs["p.allowedRunner"] = "test: it begins the transaction itself"
	allowedFuncs["p.store.allowedMethod"] = "test: a method of a type"
	t.Cleanup(func() { delete(allowedFuncs, "p.allowedRunner"); delete(allowedFuncs, "p.store.allowedMethod") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "p")
}

// TestTxonlyReads: with the flag -reads a plain read is reported too.
func TestTxonlyReads(t *testing.T) {
	if err := Analyzer.Flags.Set("reads", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Analyzer.Flags.Set("reads", "false") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "r")
}

// TestAllowedPackage: a package of allowedPkgs is not looked at.
func TestAllowedPackage(t *testing.T) {
	allowedPkgs["allowed"] = "test: a package that is not the library"
	t.Cleanup(func() { delete(allowedPkgs, "allowed") })
	analysistest.Run(t, analysistest.TestData(), Analyzer, "allowed")
}
