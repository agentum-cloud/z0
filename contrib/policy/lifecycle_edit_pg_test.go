// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"strings"
	"testing"
)

// A write to a version that is no longer a draft changes nothing but what a check makes: a title, a reason, tags or a status in the same
// body as a re-check is refused, whoever may check, and nothing changes.
func TestLifecycleAWriteToACheckedVersionChangesNothingButTheCheck(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	for _, body := range []string{
		`{"title":"other"}`, `{"reason":"other"}`, `{"description":"other"}`, `{"tags":["x"]}`, `{"tags":"bad"}`,
		`{"status":"active"}`, `{"status":"active","title":"x"}`, `{"status":"discarded","title":"x"}`, `{"title":"x","report":{"digest":"x"}}`,
	} {
		for _, tok := range []string{"ann", "bob"} { // the writer and another person the rows let decide
			_, _, etag := l.get("ann", "/policy_versions/"+v)
			code, out := l.do(tok, "PATCH", "/policy_versions/"+v, body, "If-Match", etag)
			if code/100 != 4 {
				t.Fatalf("%s PATCH %s: %d %s", tok, body, code, out)
			}
			if body == `{"tags":"bad"}` && !strings.Contains(out, "tags: a list of strings") { // the tags are read for a version of every status
				t.Fatalf("tags of a checked version are not read: %s", out)
			}
		}
	}
	var title, status string
	if err := l.db.QueryRow(t.Context(), `SELECT title, status FROM policy_versions WHERE id = $1`, v).Scan(&title, &status); err != nil || title != "v" || status != StatusChecked {
		t.Fatalf("a refused write changed the version: %q %q %v", title, status, err)
	}
	_, _, etag := l.get("ann", "/policy_versions/"+v)
	if code, out := l.do("bob", "PATCH", "/policy_versions/"+v, `{}`, "If-Match", etag); code != 200 { // the re-check itself stays open
		t.Fatalf("re-check: %d %s", code, out)
	}
}
