// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// An audit-mode deny row on a decision move never refuses and is said in the log, as on the ordinary path, so an operator who trials a row on
// settings.confirm sees what enforcing it would do before it locks anyone out.
func TestEngineAnAuditRowOnADecisionMoveIsLoggedAndNeverRefuses(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsOne,
		`{"key":"watch","title":"Watch","when":{"action":{"in":["confirm"]}},"effect":"deny","mode":"audit"}`,
		`{"key":"quiet","title":"Quiet","when":{"action":{"in":["reject"]},"kind":{"eq":"agent"}},"effect":"deny","mode":"audit"}`))
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	p := a.propose("ann")
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("a confirm past an audit row: %d", c)
	}
	var line string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "audit rows would deny") && strings.Contains(l, "move=confirm") {
			line = l
		}
	}
	if !strings.Contains(line, "rows=[watch]") || !strings.Contains(line, "resource=setting") {
		t.Fatalf("no log of the audit row on the confirm:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "rows=[quiet]") {
		t.Errorf("a row that does not hold on this move is logged:\n%s", buf.String())
	}
}
