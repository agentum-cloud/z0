// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestSayWhoNamesTheAdminsOfTheDocument: the line that says who may change the policy is read from the document it is given (the version in
// force at every start, not the seed file), names its admins, and warns when the meta rows name none.
func TestSayWhoNamesTheAdminsOfTheDocument(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	_, withWho := expandDoc(t, prov("person-only", map[string]any{"admins": names("bob", "ann")}))
	_, anyone := expandDoc(t, prov("person-only", map[string]any{"anyone": true}))
	sayWho(withWho, "the policy in force")
	if got := buf.String(); !strings.Contains(got, "the policy in force; the policy can be changed by: ann, bob") || !strings.Contains(got, "level=INFO") {
		t.Errorf("admins: %q", got)
	}
	buf.Reset()
	sayWho(anyone, "the policy in force")
	if got := buf.String(); !strings.Contains(got, "EVERY person") || !strings.Contains(got, "level=WARN") {
		t.Errorf("no who: %q", got)
	}
	buf.Reset()
	sayWho([]byte(`not json`), "x")
	if buf.Len() != 0 {
		t.Errorf("an unreadable document said %q", buf.String())
	}
}
