// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// privateWords are the plain forms of a pointer to the maintainers' planning, which a reader of this repository cannot open: a story by its number, a
// round table, its code RTnn, the hub (the private workspace), its files and tools, a handoff. A comment says the reason itself.
var privateWords = regexp.MustCompile(`\b[Ss]tor(?:y|ies) [A-Z]*\d|(?i:\bround[- ]?tables?\b)|\bRT\d|\b[Tt]he hub\b|z0[-]dev-hub|\bdeferred\.md\b|\bgate-pg\b|\bpg-clean-testdbs\b|\bthe handoff\b`)

// privateWordsStay are the tracked files that may hold one, each with its reason.
var privateWordsStay = map[string]string{
	"internal/repo/public_words_test.go": "this file holds the forms it looks for",
}

// TestNoPrivateWords: no tracked text file points at the maintainers' planning. It knows the plain forms alone: the review of a change reads
// for the others (a finding's code, a person, a date of a decision).
func TestNoPrivateWords(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("no git index here: %v", err)
	}
	for _, name := range bytes.Split(bytes.TrimRight(out, "\x00"), []byte{0}) {
		if privateWordsStay[string(name)] != "" {
			continue
		}
		text, err := os.ReadFile(filepath.Join("../..", string(name)))
		if err != nil || bytes.IndexByte(text, 0) >= 0 {
			continue // deleted in the tree, or no text
		}
		for i, line := range bytes.Split(text, []byte("\n")) {
			if w := privateWords.Find(line); w != nil {
				t.Errorf("%s:%d: %q points at a document that is not in this repository: say the reason itself", name, i+1, w)
			}
		}
	}
}

func TestPrivateWordsAreFound(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"(story 7.2b)": true, "Stories 7 and 8": true, "story W1-X": true, "round table 12": true, "a round-table": true, "RT12: a version": true,
		"the hub's tools": true, "z0-dev-hub/docs": true, "docs/deferred.md": true, "tools/gate-pg.compose.yaml": true, "(see the handoff)": true,
		"the order story": false, "Docker Hub": false, "rt1, rt2 := tokens()": false, "ART5": false, "a deferred constraint": false,
	} {
		if got := privateWords.MatchString(text); got != want {
			t.Errorf("%q: found %v, want %v", text, got, want)
		}
	}
}
