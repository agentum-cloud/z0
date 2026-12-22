// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// docs/stability.md promises that an Experimental row is promoted or deleted within two minor releases. The test reads the tags of
// git history, finds for every Experimental row the first tag at which the row was Experimental (a row that no tag has is as old as
// the version in the making), and fails when the version in the making is two minors or more after it, unless the row is listed in
// clockExceptions with its reason and the release that must close it. An exception that is not needed, or that is due, fails too.
//
// ponytail: a row that was Experimental, promoted and Experimental again counts from its first tag; a row renamed counts as new.

// clockException is a row whose clock was reset by the owner: Reason says why, Close is the release (major*1000+minor) at which it
// must be promoted or deleted, so the row is excused while the version in the making is before it.
type clockException struct {
	Reason string
	Close  int
}

// The resets of 9.16 (v0.5.0): each row changed in the making of v0.5.0 (the CHANGELOG line its row names) and closes at v0.7.0.
var clockExceptions = map[string]clockException{
	"`Z0_TOKEN`": {"a verifier's run claims are dropped (18.3); the token follows the principal", 7},
	"WithAuth Verifier Principal PrincipalFrom ErrInvalidToken": {"WithActor drops the old token's principal; the run claims are dropped (18.3)", 7},
	"InsufficientScope":                     {"offline_access and openid are a plain 403; one 403 names every scope lacking", 7},
	"Event members":                         {"the move became Action (18.2r) and the JSON is CloudEvents", 7},
	"Control presence":                      {"the Rule it asked is gone: the permission table decides", 7},
	"Generated, the method of FieldBuilder": {"GeneratedAs and Check (18.61) changed what a table may read of it", 7},
	"ReaderFrom":                            {"it is also the Reader of Handler.Match, which takes a context now", 7},
	"Request.At":                            {"the Rule that read it is gone; unsure what the table and the Hook keep", 7},
	"Request.ID, Event.RequestID, WithRequestIDHeader": {"the Event's JSON is CloudEvents; unsure: one id per batch has no test", 7},
	"Request.Outer":                      {"the Writer of a delete's Hook writes, with the delete as Outer", 7},
	"Request.Writers, Author":            {"Allowed judges the stored writers, not the given ones", 7},
	"Secret, the method of FieldBuilder": {"sealed at rest under the key encryption key (18.8-S)", 7},
	"The bounds of a scope's tree":       {"the scope of a Rule is gone; the bounds hold on a table's conditions", 7},
	"The retry budget of a write":        {"a first try past the budget is 503 timeout (W5-R)", 7},
	"Writer, WriterFrom, ErrNoWriter":    {"the Writer of a delete's Hook writes (it answered ErrNoWriter)", 7},
	"`database_refused`":                 {"a RAISE of class Z0 keeps its code (18.8-P1b)", 7},
	"`z0_writers`":                       {"Allowed reads the stored set; no stored-bytes test pins it yet", 7},
}

var (
	tagVersion       = regexp.MustCompile(`^v(\d+)\.(\d+)\.\d+$`)
	changelogVersion = regexp.MustCompile(`(?m)^## v(\d+)\.(\d+)\.\d+`)
	resetNote        = regexp.MustCompile(`clock reset at 0\.\d+\.0: `)
)

// experimentalRows returns the first cell of every Experimental row of a stability.md.
func experimentalRows(doc string) []string {
	var rows []string
	for _, row := range strings.Split(doc, "\n") {
		if cells := strings.Split(strings.Trim(row, "| "), " | "); strings.HasPrefix(row, "| ") && len(cells) == 4 && cells[1] == "Experimental" {
			rows = append(rows, cells[0])
		}
	}
	return rows
}

// oldRows lists the problems of the clock: docs is stability.md at each tag (by version key major*1000+minor, oldest taken when two
// tags share one), now the current doc, current the version in the making.
func oldRows(docs map[int]string, now string, current int, exceptions map[string]clockException) []string {
	first := map[string]int{}
	for _, v := range slices.Sorted(maps.Keys(docs)) {
		for _, r := range experimentalRows(docs[v]) {
			if _, ok := first[r]; !ok {
				// a row that was not Experimental at v0.1.0 starts its clock at v0.3.0 (docs/stability.md, line 5)
				first[r] = v
				if v != 1 {
					first[r] = max(v, 3)
				}
			}
		}
	}
	var out []string
	live := map[string]bool{}
	for _, r := range experimentalRows(now) {
		live[r] = true
		v, ok := first[r]
		if !ok {
			v = current
		}
		ex, excused := exceptions[r]
		switch {
		case current < v+2:
			if excused {
				out = append(out, "exception not needed: "+r)
			}
		case !excused:
			out = append(out, "Experimental since "+strconv.Itoa(v)+", two minors or more: "+r)
		case current >= ex.Close:
			out = append(out, "exception is due ("+ex.Reason+"): "+r)
		}
	}
	for r := range exceptions {
		if !live[r] {
			out = append(out, "exception for a row that is not Experimental: "+r)
		}
	}
	slices.Sort(out)
	return out
}

func TestAnExperimentalRowIsSettledWithinTwoMinors(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	out, err := exec.Command("git", "tag", "-l", "v*").Output()
	if err != nil || len(strings.Fields(string(out))) == 0 {
		t.Skip("no git history with tags (a shallow clone or an export): the age of the rows cannot be known")
	}
	docs := map[int]string{}
	for _, tag := range slices.Sorted(slices.Values(strings.Fields(string(out)))) {
		m := tagVersion.FindStringSubmatch(tag)
		if m == nil {
			continue
		}
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		doc, err := exec.Command("git", "show", tag+":docs/stability.md").Output()
		if err != nil {
			continue // a tag from before the file
		}
		if k := major*1000 + minor; docs[k] == "" {
			docs[k] = string(doc)
		}
	}
	m := changelogVersion.FindStringSubmatch(read(t, "CHANGELOG.md"))
	if m == nil {
		t.Fatal("CHANGELOG.md has no version heading")
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	now := read(t, "docs/stability.md")
	if n := strings.Count(now, "| Experimental |"); n == 0 || len(experimentalRows(now)) != n {
		t.Fatalf("found %d Experimental rows of %d: a row the test cannot parse", len(experimentalRows(now)), n)
	}
	for _, p := range oldRows(docs, now, major*1000+minor, clockExceptions) {
		t.Error(p)
	}
	for name := range clockExceptions {
		if !strings.Contains(now, "| "+name+" | Experimental | ") || !resetNote.MatchString(rowOf(now, name)) {
			t.Errorf("the row of an exception must say \"clock reset at 0.N.0: <reason>\": %s", name)
		}
	}
}

// rowOf returns the line of docs/stability.md whose first cell is name.
func rowOf(doc, name string) string {
	for _, row := range strings.Split(doc, "\n") {
		if strings.HasPrefix(row, "| "+name+" | ") {
			return row
		}
	}
	return ""
}

// TestTheExceptionsAreTheOnesTheOwnerSet pins the release of every exception: moving one is a decision, so it is made here and in the
// decision record, never by the edit of a number.
func TestTheExceptionsAreTheOnesTheOwnerSet(t *testing.T) {
	t.Parallel()
	want := map[string]int{
		"`Z0_TOKEN`": 7,
		"WithAuth Verifier Principal PrincipalFrom ErrInvalidToken": 7,
		"InsufficientScope":                     7,
		"Event members":                         7,
		"Control presence":                      7,
		"Generated, the method of FieldBuilder": 7,
		"ReaderFrom":                            7,
		"Request.At":                            7,
		"Request.ID, Event.RequestID, WithRequestIDHeader": 7,
		"Request.Outer":                      7,
		"Request.Writers, Author":            7,
		"Secret, the method of FieldBuilder": 7,
		"The bounds of a scope's tree":       7,
		"The retry budget of a write":        7,
		"Writer, WriterFrom, ErrNoWriter":    7,
		"`database_refused`":                 7,
		"`z0_writers`":                       7,
	}
	got := map[string]int{}
	for r, ex := range clockExceptions {
		got[r] = ex.Close
	}
	if !maps.Equal(got, want) {
		t.Errorf("the exceptions changed: %v, want %v", got, want)
	}
}

// TestTheClockOfTheRowsIsKept is the mutation of the test above on made-up history: a row dropped from the exceptions fails, a row
// promoted since passes, a row of the version in the making is young.
func TestTheClockOfTheRowsIsKept(t *testing.T) {
	t.Parallel()
	row := func(name, tier string) string { return "| " + name + " | " + tier + " | TestX | a note |\n" }
	old := row("Old", "Experimental") + row("Gone", "Experimental")
	docs := map[int]string{1: old, 2: old}
	now := row("Old", "Experimental") + row("Gone", "Promised") + row("Young", "Experimental")
	ex := map[string]clockException{"Old": {"reset", 5}}
	if got := oldRows(docs, now, 3, ex); len(got) != 0 {
		t.Errorf("an excused old row, a promoted row and a young row must pass: %v", got)
	}
	if got := oldRows(docs, now, 3, nil); len(got) != 1 || !strings.HasSuffix(got[0], "Old") {
		t.Errorf("an old row with no exception must fail: %v", got)
	}
	if got := oldRows(docs, now, 5, ex); len(got) != 1 || !strings.HasPrefix(got[0], "exception is due") {
		t.Errorf("an exception must expire at its release: %v", got)
	}
	if got := oldRows(docs, now, 3, map[string]clockException{"Old": {"reset", 5}, "Gone": {"x", 5}}); len(got) != 1 {
		t.Errorf("an exception for a promoted row must fail: %v", got)
	}
	// a row that was Experimental at v0.2.0 but not at v0.1.0 starts at v0.3.0: it is young at v0.4.0 and old at v0.5.0
	late := map[int]string{1: row("Old", "Experimental"), 2: row("Old", "Experimental") + row("Late", "Experimental")}
	lateNow := row("Old", "Experimental") + row("Late", "Experimental")
	if got := oldRows(late, lateNow, 4, map[string]clockException{"Old": {"reset", 9}}); len(got) != 0 {
		t.Errorf("a row added at v0.2.0 is young at v0.4.0: %v", got)
	}
	if got := oldRows(late, lateNow, 5, map[string]clockException{"Old": {"reset", 9}}); len(got) != 1 || !strings.HasSuffix(got[0], "Late") {
		t.Errorf("a row added at v0.2.0 is old at v0.5.0: %v", got)
	}
}
