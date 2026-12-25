// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// docs/stability.md promises that an Experimental row is promoted or deleted within two minor releases (a name the code still has is
// deleted by the tier Not promised). The version in the making is the first of CHANGELOG.md, "Unreleased, for v0.7.0" too. The test reads the tags of git history, finds for every Experimental row the first tag at which the row was Experimental (a row that no tag has is as old as
// the version in the making), and fails when the version in the making is two minors or more after it, unless the row is listed in
// clockExceptions with its reason and the release that must close it. An exception that is not needed, or that is due, fails too.
// A row renamed keeps the clock of its name at the tag (renamed), and a row Experimental at the newest tag that has no row now is
// renamed or deleted, and every name a rename maps to is a row now, so a rename never starts a clock again unseen. A row that was Experimental, promoted and Experimental again
// counts from its first tag.

// clockException is a row whose clock was reset by the owner: Reason says why, Close is the release (major*1000+minor) at which it
// must be promoted or deleted, so the row is excused while the version in the making is before it.
type clockException struct {
	Reason string
	Close  int
}

// The resets of v0.6.0 are the rows of v0.4.0 that v0.5.0 changed; they close at v0.8.0. The resets of v0.7.0 are the rows of v0.5.0 that v0.7.0
// changes (the CHANGELOG line its row names); they close at v0.9.0.
var clockExceptions = map[string]clockException{
	"Comment of an action and of a schema":                                  {"Move became Action, whose own clock was reset", 8},
	"Operations, Operation, Effect":                                         {"Op, Result and Sets are new; EffectExternal and EffectPure are gone", 8},
	"Plugin.SettingsResource, LookupSetting, SettingInfo":                   {"SettingInfo lost Scope and HighImpact; DeclaredSettings is gone", 8},
	"Setting, Setting.Committed, AnySetting, Plugin.Settings, CheckSetting": {"Setting lost Scope and HighImpact; WithSettings is the field Settings of Plugin", 8},
	"The fault codes of a condition":                                        {"four codes are gone", 8},
	"The settings member of the OpenAPI document":                           {"a declaration lost scope and high_impact", 8},
	"`GET /catalogue.json`":                                                 {"the compact view and the link of the entry are new", 8},
	"`z0_files`, `z0_file_chunks`, `z0_file_chunks_file_id_fkey`, `z0_files_status_created_at_idx`, `z0_files_check`":                                                                                                        {"the column state is status", 8},
	"FormField (with its members Strict, Precision, Scale, Accept, MaxSize, Label, Title, List, MinItems, MaxItems), and the Operation members Label, Description, Group, Fields, Query, InputSchema, OutputSchema, Outputs": {"Query, List, MinItems and MaxItems are new", 8},

	"Route, Plugin.Routes": {"a control and a row of the catalogue say what a route that overrides an action takes, an override that is a Form is refused, and NoControl and AsksRows are new", 9},
	"Search, WithSearchFold, RefoldSearch, the `_contains` parameter and the folded column":                                  {"Search() finds any part of a text by _contains, where it found its first letters by _prefix, its index needs pg_trgm, and a fold must keep the parts of a text", 9},
	"The options and the search of a Ref filter in the search control, and the OpenAPI member x-z0-options of its parameter": {"search names the _contains parameter, where it named the prefix one", 9},
	"The action settle of a run": {"the claim that a step landed may leave outputs out, and the first table lets an owner settle", 9},
}

// renamed maps the name of a row now to its name at a tag, so that the row keeps that name's clock.
var renamed = map[string]string{
	"Any, All":                            "Any, All, Exists",
	"Action, Act, Action.Sets, Actions()": "Move, MoveTo, MoveAny, Moves()",
	"Columns":                             "ConditionFields",
	"Search, WithSearchFold, RefoldSearch, the `_contains` parameter and the folded column": "Search, WithSearchFold, RefoldSearch, the prefix parameter and the folded column",
	"The inputs of a table":         "Input, ParseInputs",
	"Request.Action":                "Request.Move",
	"Event.Action":                  "Event.Move",
	"Scopes, Principal.CheckScopes": "Scopes, HoldsScope, Principal.CheckScopes",
	"Strict, the method of FieldBuilder and of EdgeBuilder":                 "Strict, the method of FieldBuilder",
	"WithAnonymous, Request.Anonymous":                                      "WithAnonymous, the schema method Public() []Op, Request.Anonymous",
	"WithPlugin":                                                            "WithHandler",
	"The package pgtest (FromDDL, Own, Run)":                                "The package pgtest (DSN, NoPostgres, Scratch, FromDDL, Own, Run, Patience)",
	"ParseKind, NarrowKind":                                                 "KindSystem, ParseKind",
	"Comment of an action and of a schema":                                  "Comment of a move and of a schema",
	"Setting, Setting.Committed, AnySetting, Plugin.Settings, CheckSetting": "Setting, AnySetting, WithSettings, CheckSetting",
	"File, MaxSize, Accept, Storage, Plugin.Storage":                        "File, MaxSize, Accept, Storage, WithStorage",
	"Plugin.SettingsResource, LookupSetting, SettingInfo":                   "WithSettingsResource, LookupSetting, DeclaredSettings, SettingInfo",
	"`z0_files`, `z0_file_chunks`, `z0_file_chunks_file_id_fkey`, `z0_files_status_created_at_idx`, `z0_files_check`":                                                                                                        "`z0_files`, `z0_file_chunks`, `z0_file_chunks_file_id_fkey`, `z0_files_state_created_at_idx`",
	"FormField (with its members Strict, Precision, Scale, Accept, MaxSize, Label, Title, List, MinItems, MaxItems), and the Operation members Label, Description, Group, Fields, Query, InputSchema, OutputSchema, Outputs": "FormField, and the Operation members Label, Description, Group, Fields, InputSchema, OutputSchema, Outputs",
}

// deleted lists the rows Experimental at the newest tag whose surface is gone (its CHANGELOG line says so). A row that lost one of its names is
// here under the text it had at that tag: renamed gives the row without the name its older one, so the clock goes on.
var deleted = []string{
	"`settings force` `-reason`", "`Z0_STORE`", "`z0_operator_log`", "`z0.http` `z0.db`",
	"WithPrincipal", "WithUnsafeOpenAccess", "WithPublic", "WithDocs",
	"Condition, ParseCondition, ConditionError", "Condition.Check, Condition.Bind, Decl, Env, Env.Inputs, Slot, SubjectSlot, ResourceSlot", "Match",
	"Action, Act, Action.Sets, Actions(), Action.Target", "Plugin.SettingsResource, LookupSetting, DeclaredSettings, SettingInfo",
}

// closed lists the rows Experimental at the newest tag that are Not promised now: a name of z0's own that the code still has. Closing a row ends its
// clock as a delete does, so it is said here and never by the tier alone.
var closed = []string{
	"`z0.write`", "`z0_outbox_message_id_key`, the view outbox_messages", "`z0_outbox_instances`", "`z0_folds`", "`z0_outbox_revision`",
}

// closedUnsaid lists the rows Experimental in was, the page at the newest tag, that are Not promised in now and not on the list, and those of the list that are not.
func closedUnsaid(was, now string, list []string) (out []string) {
	gone := func(r string) bool { return strings.HasPrefix(rowOf(now, r), "| "+r+" | Not promised | ") }
	for _, r := range experimentalRows(was) {
		if gone(r) && !slices.Contains(list, r) {
			out = append(out, "a row closed as Not promised and not said: "+r)
		}
	}
	for _, r := range list {
		if !gone(r) {
			out = append(out, "a closed row that is not Not promised: "+r)
		}
	}
	return out
}

var (
	tagVersion       = regexp.MustCompile(`^v(\d+)\.(\d+)\.\d+$`)
	changelogVersion = regexp.MustCompile(`(?m)^## (?:Unreleased, for )?v(\d+)\.(\d+)\.\d+`)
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
// tags share one), now the current doc, current the version in the making, renamed and deleted as the variables of that name.
func oldRows(docs map[int]string, now string, current int, exceptions map[string]clockException, renamed map[string]string, deleted []string) []string {
	var out []string
	first := map[string]int{}
	tags := slices.Sorted(maps.Keys(docs))
	if len(tags) > 0 {
		was := slices.Collect(maps.Values(renamed))
		for _, r := range experimentalRows(docs[tags[len(tags)-1]]) {
			if rowOf(now, r) == "" && !slices.Contains(was, r) && !slices.Contains(deleted, r) {
				out = append(out, "a row gone with no rename or delete: "+r)
			}
		}
	}
	for r := range renamed {
		if rowOf(now, r) == "" {
			out = append(out, "a rename to a row that is not there: "+r)
		}
	}
	for _, v := range tags {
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
	live := map[string]bool{}
	for _, r := range experimentalRows(now) {
		live[r] = true
		v, ok := first[r]
		if w, was := first[renamed[r]]; was && (!ok || w < v) {
			v, ok = w, true
		}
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
	newest := docs[slices.Max(slices.Collect(maps.Keys(docs)))]
	for _, p := range append(oldRows(docs, now, major*1000+minor, clockExceptions, renamed, deleted), closedUnsaid(newest, now, closed)...) {
		t.Error(p)
	}
	for name, ex := range clockExceptions {
		// the release of the reset is two minors before the one that closes it
		note := fmt.Sprintf("clock reset at %d.%d.0: ", (ex.Close-2)/1000, (ex.Close-2)%1000)
		if !strings.Contains(now, "| "+name+" | Experimental | ") || !strings.Contains(rowOf(now, name), note) {
			t.Errorf("the row of an exception must say %q and its reason: %s", note, name)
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
		"Comment of an action and of a schema":                                  8,
		"Operations, Operation, Effect":                                         8,
		"Plugin.SettingsResource, LookupSetting, SettingInfo":                   8,
		"Setting, Setting.Committed, AnySetting, Plugin.Settings, CheckSetting": 8,
		"The fault codes of a condition":                                        8,
		"The settings member of the OpenAPI document":                           8,
		"`GET /catalogue.json`":                                                 8,
		"`z0_files`, `z0_file_chunks`, `z0_file_chunks_file_id_fkey`, `z0_files_status_created_at_idx`, `z0_files_check`":                                                                                                        8,
		"FormField (with its members Strict, Precision, Scale, Accept, MaxSize, Label, Title, List, MinItems, MaxItems), and the Operation members Label, Description, Group, Fields, Query, InputSchema, OutputSchema, Outputs": 8,

		"Route, Plugin.Routes": 9,
		"Search, WithSearchFold, RefoldSearch, the `_contains` parameter and the folded column":                                  9,
		"The options and the search of a Ref filter in the search control, and the OpenAPI member x-z0-options of its parameter": 9,
		"The action settle of a run": 9,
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
	if got := oldRows(docs, now, 3, ex, nil, nil); len(got) != 0 {
		t.Errorf("an excused old row, a promoted row and a young row must pass: %v", got)
	}
	if got := oldRows(docs, now, 3, nil, nil, nil); len(got) != 1 || !strings.HasSuffix(got[0], "Old") {
		t.Errorf("an old row with no exception must fail: %v", got)
	}
	if got := oldRows(docs, now, 5, ex, nil, nil); len(got) != 1 || !strings.HasPrefix(got[0], "exception is due") {
		t.Errorf("an exception must expire at its release: %v", got)
	}
	if got := oldRows(docs, now, 3, map[string]clockException{"Old": {"reset", 5}, "Gone": {"x", 5}}, nil, nil); len(got) != 1 {
		t.Errorf("an exception for a promoted row must fail: %v", got)
	}
	// a row that was Experimental at v0.2.0 but not at v0.1.0 starts at v0.3.0: it is young at v0.4.0 and old at v0.5.0
	late := map[int]string{1: row("Old", "Experimental"), 2: row("Old", "Experimental") + row("Late", "Experimental")}
	lateNow := row("Old", "Experimental") + row("Late", "Experimental")
	if got := oldRows(late, lateNow, 4, map[string]clockException{"Old": {"reset", 9}}, nil, nil); len(got) != 0 {
		t.Errorf("a row added at v0.2.0 is young at v0.4.0: %v", got)
	}
	if got := oldRows(late, lateNow, 5, map[string]clockException{"Old": {"reset", 9}}, nil, nil); len(got) != 1 || !strings.HasSuffix(got[0], "Late") {
		t.Errorf("a row added at v0.2.0 is old at v0.5.0: %v", got)
	}
	// a rename keeps the clock of the old name; a row gone from the newest tag is renamed or deleted, else it fails
	tagged := map[int]string{1: old, 2: old + row("Moved", "Experimental") + row("Dropped", "Experimental")}
	renamedNow := row("Old", "Experimental") + row("Gone", "Promised") + row("New", "Experimental")
	moved := map[string]string{"New": "Moved"}
	if got := oldRows(tagged, renamedNow, 5, map[string]clockException{"Old": {"reset", 9}}, moved, []string{"Dropped"}); len(got) != 1 || got[0] != "Experimental since 3, two minors or more: New" {
		t.Errorf("a renamed row is as old as its name at the tag: %v", got)
	}
	if got := oldRows(tagged, renamedNow, 3, ex, nil, []string{"Dropped"}); len(got) != 1 || got[0] != "a row gone with no rename or delete: Moved" {
		t.Errorf("a row gone with no rename must fail: %v", got)
	}
	if got := oldRows(tagged, renamedNow, 3, ex, moved, nil); len(got) != 1 || got[0] != "a row gone with no rename or delete: Dropped" {
		t.Errorf("a row gone with no delete must fail: %v", got)
	}
	// a row leaves by the tier Not promised only when the list says so, and the list holds no other
	shut := strings.Replace(row("Shut", "Not promised"), "TestX", "none", 1)
	if got := closedUnsaid(row("Shut", "Experimental"), shut, nil); len(got) != 1 || !strings.HasSuffix(got[0], "not said: Shut") {
		t.Errorf("a row closed unseen must fail: %v", got)
	}
	if got := closedUnsaid(row("Shut", "Experimental"), shut, []string{"Shut"}); len(got) != 0 {
		t.Errorf("a row closed by the list must pass: %v", got)
	}
	if got := closedUnsaid("", row("Shut", "Promised"), []string{"Shut"}); len(got) != 1 {
		t.Errorf("a closed row that is promised must fail: %v", got)
	}
	// the version in the making is read before its release, where the heading names it
	for head, want := range map[string]string{"## Unreleased, for v0.7.0\n\n## v0.6.2 - 2026-12-24\n": "7", "## Unreleased\n\n## v0.6.2 - 2026-12-24\n": "6", "## v0.7.0 - 2027-01-02\n": "7"} {
		if m := changelogVersion.FindStringSubmatch(head); m == nil || m[2] != want {
			t.Errorf("%q: the version %v, want the minor %s", head, m, want)
		}
	}
	// a renamed row renamed again leaves its key with no row
	if got := oldRows(tagged, renamedNow, 3, ex, map[string]string{"New": "Moved", "Newer": "Moved"}, []string{"Dropped"}); len(got) != 1 || got[0] != "a rename to a row that is not there: Newer" {
		t.Errorf("a rename to a row that is not there must fail: %v", got)
	}
}
