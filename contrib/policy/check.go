// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// budgetSteps is the work the searches of a check may do for one resource, all of it counted: building the columns, each candidate request,
// each row judged on it. A search that stops on it is said so: the check never reads an exhausted search as a pass.
const budgetSteps = 200_000 // ponytail: unmeasured beyond the worst valid document of the tests; measure on real documents

// The severities of a finding: refuses (the check fails with 422 and stores nothing), blocks (the activation refuses), informs.
const (
	sevRefuses = "refuses"
	sevBlocks  = "blocks"
	sevInforms = "informs"
)

// severityOf is the severity of every code of a finding.
var severityOf = map[string]string{
	"invalid": sevRefuses, "dead_row": sevRefuses, "masked": sevRefuses, "masked_by_union": sevRefuses, "limit": sevRefuses,
	"lock_out": sevRefuses, "case_failed": sevRefuses, "widens": sevBlocks, "may_widen": sevBlocks, "incomplete": sevBlocks, "may_lock_out": sevBlocks,
	"duplicate": sevInforms, "not_searched": sevInforms, "cut": sevInforms, "deny_unused": sevInforms, "nobody": sevInforms, "null_denies": sevInforms,
	"self_grant": sevInforms, "narrows": sevInforms,
}

// acknowledgeable is the one list of the codes of a finding that blocks an activation until the activation names it in acknowledge, judged by the
// meta rows through policy.acknowledge. lock_out and case_failed refuse and are never on it.
var acknowledgeable = []string{"may_lock_out", "widens", "may_widen", "incomplete"}

// A finding is one thing the check says of a document, as data: its code and severity, the resource and table, the rows it is about
// (table key / row key), a JSON pointer into the document, a witness built from column values (never from a record) and the rows of the
// version in force (Old) and of this one (New) it compares.
type finding struct {
	Code     string         `json:"code"`
	Severity string         `json:"severity"`
	Resource string         `json:"resource,omitempty"`
	Table    string         `json:"table,omitempty"`
	Rows     []string       `json:"rows,omitempty"`
	Pointer  string         `json:"pointer,omitempty"`
	Detail   string         `json:"detail,omitempty"`
	Witness  map[string]any `json:"witness,omitempty"`
	Old      string         `json:"old,omitempty"`
	New      string         `json:"new,omitempty"`
}

func (f finding) sortKey() string {
	return strings.Join([]string{f.Code, f.Resource, f.Table, strings.Join(f.Rows, "\x00"), f.Pointer, f.Detail, f.Old, f.New}, "\x01")
}

// report is the report a check stores on a version. It holds no wall time and no map in an order: the same document, catalogue and version
// in force give the same bytes (an activation runs the check again and compares).
type report struct {
	Digest     string         `json:"digest"`
	Active     string         `json:"active"`
	Trail      string         `json:"trail"`
	Catalogue  string         `json:"catalogue"`
	Population string         `json:"population"`
	Checker    string         `json:"checker"`
	Findings   []finding      `json:"findings"`
	Widening   string         `json:"widening"`
	Grid       []any          `json:"grid"`
	Cases      []any          `json:"cases"`
	LockOut    any            `json:"lock_out"`
	Budget     map[string]any `json:"budget"`
}

// reportMap is the report as a store reads it back: the JSON of the report decoded to maps, lists and strings, so that two checks compare
// with reflect.DeepEqual however the report was made.
func reportMap(r report) (map[string]any, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// runningSchemaMap is the schemas of the app now running, by resource name.
func runningSchemaMap() map[string]z0.Interface {
	runningMu.Lock()
	defer runningMu.Unlock()
	return runningSchemas
}

// runningCatalogue is the catalogue of the app now running.
func runningCatalogue() Catalogue {
	runningMu.Lock()
	defer runningMu.Unlock()
	return running
}

// check is the check of a draft document against the running catalogue and the version in force (nil at the seed): its findings, sorted,
// and whether a search ran out of budget. It reads nothing else and writes nothing.
func check(cat Catalogue, draft []byte, active []byte) (fs []finding, exhausted []string) {
	d, err := ParseDocument(draft)
	if err != nil {
		return faultFindings(err, nil), nil
	}
	if faults := d.Validate(cat); faults != nil { // a document with a fault is refused whole: nothing else is said of it
		return faultFindings(faults, d.Tables), nil
	}
	var old *Document
	if len(active) > 0 {
		if o, err := ParseDocument(active); err == nil && o.Validate(cat) == nil {
			old = &o
		} else { // nothing can be proved against a version the running catalogue refuses
			fs = append(fs, finding{Code: "incomplete", Severity: sevBlocks, Detail: "the version in force does not fit the running catalogue: the change cannot be compared with it"})
		}
	}
	names := map[string]bool{}
	for _, t := range d.Tables {
		if _, ok := cat[t.Resource]; ok {
			names[t.Resource] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		l := newLint(cat, d, old, name)
		l.hasActive = old != nil
		l.run()
		fs = append(fs, l.findings...)
		if l.exhausted {
			exhausted = append(exhausted, name)
		}
	}
	slices.SortStableFunc(fs, func(a, b finding) int { return strings.Compare(a.sortKey(), b.sortKey()) })
	return fs, exhausted
}

// faultFindings turns the faults of a document into findings: a bound is a limit, the rest invalid. A fault in a table says its resource.
func faultFindings(err error, tables []Table) []finding {
	var e *Error
	if !errors.As(err, &e) {
		return nil
	}
	var out []finding
	for _, f := range e.Faults {
		code := "invalid"
		if f.Code == FaultTooMany {
			code = "limit"
		}
		x := finding{Code: code, Severity: severityOf[code], Pointer: f.Pointer, Detail: f.Detail + " (" + f.Code + ")"}
		if i := tableAt(f.Pointer); i >= 0 && i < len(tables) {
			x.Resource, x.Table = tables[i].Resource, tables[i].Key
		}
		out = append(out, x)
	}
	return out
}

// tableAt is the index of the table a pointer "/tables/N/..." names, or -1.
func tableAt(ptr string) int {
	rest, ok := strings.CutPrefix(ptr, "/tables/")
	if !ok {
		return -1
	}
	n, _, _ := strings.Cut(rest, "/")
	i, err := strconv.Atoi(n)
	if err != nil {
		return -1
	}
	return i
}

// wideningOf is what the check says of the change as a whole, read from its findings: widens, incomplete or may_widen when the search found
// one (in that order), narrows when the version in force admits a request this one refuses, else pass. A change is never read as narrower than
// the findings prove, and with no version in force there is nothing to widen.
func wideningOf(fs []finding, hasActive bool) string {
	if !hasActive {
		return "pass"
	}
	for _, code := range []string{"widens", "incomplete", "may_widen", "narrows"} {
		if slices.ContainsFunc(fs, func(f finding) bool { return f.Code == code }) {
			return code
		}
	}
	return "pass"
}

// freshProbe, set by a test only, is called each time the whole check runs again.
var freshProbe func()

// freshCheck is the check as it stands now: the report of the document of old against the running catalogue and the version in force, with
// the digest of the document, the version in force and the head of the trail chain (every activation moves it, so a report made before an
// activation never matches again) and the hash of the catalogue. A finding that refuses is an error with the report in its text. The
// report is deterministic, or no activation would match its own check.
func freshCheck(ctx context.Context, rd z0.Reader, old map[string]any) (map[string]any, string, error) {
	if freshProbe != nil {
		freshProbe()
	}
	activeID, trail := "", ""
	rows, err := rd.List("policy_head", 1)
	if err != nil {
		return nil, "", err
	}
	if len(rows) > 0 {
		activeID, trail = str(rows[0], "active_id"), str(rows[0], "trail_hash")
	}
	hash, err := catalogueHash()
	if err != nil {
		return nil, "", err
	}
	var activeRaw []byte
	if st, err := loadState(rd); err != nil {
		return nil, "", err
	} else if st != nil {
		activeRaw = st.raw
	}
	draft, err := json.Marshal(old["document"])
	if err != nil {
		return nil, "", err
	}
	fs, exhausted := check(runningCatalogue(), draft, activeRaw)
	popDigest := ""
	run := runReport{Cases: []any{}, Grid: []any{}, LockOut: map[string]any{"tested": false}}
	if len(refusals(fs)) == 0 { // a document the check refuses is not run: its cases, grid and lock-out say nothing
		people, given, err := populationOf(ctx)
		if err != nil {
			return nil, "", err
		}
		popDigest = populationDigest(people, given)
		var extra []finding
		extra, run = checkRun(runningCatalogue(), runningSchemaMap(), draft, activeRaw, people, given)
		fs = append(fs, extra...)
	}
	if exhausted != nil {
		fs = append(fs, notSearched(exhausted)...)
	}
	slices.SortStableFunc(fs, func(a, b finding) int { return strings.Compare(a.sortKey(), b.sortKey()) })
	r := report{Digest: str(old, "digest"), Active: activeID, Trail: trail, Catalogue: hash, Population: popDigest, Checker: checker(), Findings: fs, Widening: wideningOf(fs, len(activeRaw) > 0),
		Grid: run.Grid, Cases: run.Cases, LockOut: run.LockOut, Budget: map[string]any{"limit": strconv.Itoa(budgetSteps), "exhausted": exhausted}}
	if r.Cases == nil {
		r.Cases = []any{}
	}
	if r.Findings == nil {
		r.Findings = []finding{}
	}
	if r.Budget["exhausted"] == nil {
		r.Budget["exhausted"] = []string{}
	}
	m, err := reportMap(r)
	if err != nil {
		return nil, "", err
	}
	if refusing := refusals(fs); len(refusing) > 0 {
		b, _ := json.Marshal(m)
		return nil, "", fmt.Errorf("the check refuses this version (%s); report: %s", strings.Join(refusing, ", "), b)
	}
	return m, hash, nil
}

// populationDigest is the digest of the principals present as a check read them (and of whether a population was given at all): what the
// lock-out of a report rests on besides the document, the version in force and the catalogue.
func populationDigest(people []lifecycle.Present, given bool) string {
	lines := make([]string, 0, len(people))
	for _, p := range people {
		lines = append(lines, strings.Join([]string{p.Actor, p.Via, string(p.Kind)}, "\x00"))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strconv.FormatBool(given) + "\x01" + strings.Join(lines, "\x01")))
	return hex.EncodeToString(sum[:])
}

// checker names the code that makes a check: the modules of z0 and of this one that the running binary was built from, with their versions
// and sums, the revision of its tree, the version of the Go toolchain and the modules the check compares through ([checkedModules]). The
// digests of a report cover its inputs; this covers the check itself, so a release that checks otherwise (another lint rule, another search) never activates on the verdict of the release before it. It is "" when the build does not say
// (no build information, a development version with no revision, a modified tree): then the whole check runs at every activation.
// A variable so that a test can say what it is.
var checker = buildChecker

// checkedModules are the modules whose code decides a verdict: z0 and this module, and golang.org/x/text, which compares the strings of a
// document and a request (NFC). The standard library is covered by the toolchain version.
var checkedModules = []string{"github.com/agentum-cloud/z0", "github.com/agentum-cloud/z0/contrib/policy", "golang.org/x/text"}

func buildChecker() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return checkerOf(bi)
}

// checkerOf is [checker] for a build. A dependency (not the main module) that has no sum, a directory replace, says nothing of its code: the
// revision of the tree is the app's, not the replaced checkout's, so an edited check could not be told: "".
func checkerOf(bi *debug.BuildInfo) string {
	var parts []string
	for _, m := range append([]*debug.Module{&bi.Main}, bi.Deps...) {
		if !slices.Contains(checkedModules, m.Path) {
			continue
		}
		main := m == &bi.Main
		if m.Replace != nil {
			m = m.Replace
		}
		if !main && m.Sum == "" {
			return ""
		}
		parts = append(parts, m.Path+" "+m.Version+" "+m.Sum)
	}
	rev := ""
	for _, s := range bi.Settings {
		switch {
		case s.Key == "vcs.modified" && s.Value == "true":
			return ""
		case s.Key == "vcs.revision":
			rev = s.Value
		}
	}
	if len(parts) == 0 || rev == "" && slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(p, "(devel)") || strings.HasSuffix(p, "  ") }) {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n") + "\n" + rev + "\n" + bi.GoVersion))
	return hex.EncodeToString(sum[:])
}

// storedCheck is the report a check stored on version old when the activation need not run the check again: the digests of its inputs (the
// document, the version in force and the head of the trail, the catalogue, the principals present, the budget of the search) are what the
// report holds, and every one is the same now. ok is false for anything else (a report that is missing, has no such member, was made for
// other inputs, or holds a finding that refuses), and the activation runs the whole check as it always did: a stale report never activates.
func storedCheck(ctx context.Context, rd z0.Reader, old map[string]any) (rep map[string]any, hash string, ok bool, err error) {
	rep, _ = old["report"].(map[string]any)
	if str(rep, "digest") == "" || str(rep, "digest") != str(old, "digest") || str(rep, "population") == "" || checker() == "" || str(rep, "checker") != checker() {
		return nil, "", false, nil
	}
	rows, err := rd.List("policy_head", 1)
	if err != nil || len(rows) == 0 {
		return nil, "", false, err
	}
	hash, err = catalogueHash()
	if err != nil {
		return nil, "", false, err
	}
	people, given, err := populationOf(ctx)
	if err != nil {
		return nil, "", false, err
	}
	b, _ := rep["budget"].(map[string]any)
	if str(rep, "active") != str(rows[0], "active_id") || str(rep, "trail") != str(rows[0], "trail_hash") || str(rep, "catalogue") != hash ||
		hash != str(old, "catalogue_hash") || str(rep, "population") != populationDigest(people, given) || str(b, "limit") != strconv.Itoa(budgetSteps) {
		return nil, "", false, nil
	}
	findings, _ := rep["findings"].([]any)
	for _, f := range findings {
		if m, _ := f.(map[string]any); str(m, "severity") == sevRefuses {
			return nil, "", false, nil
		}
	}
	return rep, hash, true, nil
}

// notSearched says a lint search stopped at its budget: the findings it would have made are not there. It informs; only the widening search
// that proves a change narrower says incomplete (and blocks), as nothing the approvers rely on is read from a lint search.
func notSearched(resources []string) []finding {
	var out []finding
	for _, r := range resources {
		out = append(out, finding{Code: "not_searched", Severity: sevInforms, Resource: r,
			Detail: "a search for witnesses stopped at its budget of " + strconv.Itoa(budgetSteps) + " steps: a finding it would have made may be missing"})
	}
	return out
}

// refusals lists the findings that refuse, as "code at pointer".
func refusals(fs []finding) []string {
	var out []string
	for _, f := range fs {
		if f.Severity == sevRefuses {
			out = append(out, f.Code+" at "+f.Pointer)
		}
	}
	return out
}

// fixedAt is the instant of every witness: a check reads no clock.
var fixedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
