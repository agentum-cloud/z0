// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

// The bundle's default token set is what the theme writer produces for the default theme: after the header comment, the file is exactly
// theme.CSS. A change to default.json or to the writer without `go generate` fails here, so the bundle never carries a stale or hand-written copy.
func TestTheBundleDefaultTokensAreWhatTheWriterProduces(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("web/src/theme.default.css")
	if err != nil {
		t.Fatal(err)
	}
	want := theme.CSS(theme.Merge(theme.Theme{}, theme.Theme{}, theme.Default()))
	got := string(raw)
	if !strings.HasSuffix(got, want) {
		t.Fatalf("web/src/theme.default.css is not what theme.CSS writes for the default theme: run `go generate` in contrib/ui and commit it")
	}
	head := strings.TrimSuffix(got, want)
	if !strings.HasPrefix(head, "/* Copyright") || strings.Count(head, "/*") != strings.Count(head, "*/") {
		t.Errorf("what comes before the generated rules is not the header comments:\n%s", head)
	}
	if rest := head[strings.LastIndex(head, "*/")+2:]; strings.TrimSpace(rest) != "" {
		t.Errorf("a rule sits before the generated ones: %q", rest)
	}
}
