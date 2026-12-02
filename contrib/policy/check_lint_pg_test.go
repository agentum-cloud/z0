// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func (l *lc) reportOf(id string) string {
	l.t.Helper()
	var s string
	if err := l.db.QueryRow(context.Background(), `SELECT coalesce(report::text, 'null') FROM policy_versions WHERE id = $1`, id).Scan(&s); err != nil {
		l.t.Fatal(err)
	}
	return s
}

func TestCheckLintReportIsStoredAndTheSameOnARecheckAndTheActivationNeedsNoNewCheck(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v2 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	first := l.reportOf(v2)
	var m map[string]any
	if err := json.Unmarshal([]byte(first), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"digest", "active", "trail", "catalogue", "findings", "widening", "grid", "cases", "lock_out", "budget"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("the report has no %s: %s", k, first)
		}
	}
	if m["active"] != l.head() {
		t.Fatalf("the report names the version in force: %v", m["active"])
	}
	var digest1 string
	_ = l.db.QueryRow(context.Background(), `SELECT report_digest FROM policy_versions WHERE id = $1`, v2).Scan(&digest1)
	_, _, etag := l.get("ann", "/policy_versions/"+v2)
	if code, out := l.do("ann", "PATCH", "/policy_versions/"+v2, `{}`, "If-Match", etag); code != 200 {
		t.Fatalf("recheck: %d %s", code, out)
	}
	var digest2 string
	_ = l.db.QueryRow(context.Background(), `SELECT report_digest FROM policy_versions WHERE id = $1`, v2).Scan(&digest2)
	if again := l.reportOf(v2); again != first || digest1 != digest2 {
		t.Fatalf("a second check of the same document and head is not the same report:\n%s\n%s", first, again)
	}
	if code := l.approve("ann", v2); code != 201 {
		t.Fatalf("approve: %d", code)
	}
	if code, out := l.move("ann", v2, "activate"); code != 200 {
		t.Fatalf("activate with the report unchanged: %d %s", code, out)
	}
}

func TestCheckLintARefusingFindingFailsTheCheckWithTheReportAndStoresNothing(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	masked := `{"key":"m","title":"M","when":{"kind":{"eq":"person"}},"effect":"allow"},{"key":"x","title":"X","when":{"kind":{"in":["person","agent"]}},"effect":"deny"}`
	v2 := l.propose("ann", docOf(metaOne, `[`+masked+`]`))
	code, out := l.move("ann", v2, "check")
	if code != 422 || !strings.Contains(out, `masked`) || !strings.Contains(out, `\"findings\"`) && !strings.Contains(out, `"findings"`) {
		t.Fatalf("a refusing finding is a 422 with the report: %d %s", code, out)
	}
	if got := l.reportOf(v2); got != "null" || l.status(v2) != StatusDraft {
		t.Fatalf("nothing is stored: report %s status %s", got, l.status(v2))
	}
}
