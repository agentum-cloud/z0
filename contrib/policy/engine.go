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
	"reflect"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// module is the name the decision moves of this module carry in the meta rows: policy.approve, policy.activate.
const module = "policy"

// Population is what the app knows of who exists now: the principals that could decide a change. The lock-out test at an activation and at
// the seed counts them; it is the identity module's list once that module gives one.
type Population func(ctx context.Context) ([]lifecycle.Present, error)

// engineKey carries the engine of the app in the context of a request: z0 builds a Hook from the type, never from a value an app holds, so
// the middleware of [Options] hands the app's own engine to the Hooks through the context. A context with none (a Hook outside an app that
// was given Options) has no population, so nothing is activated.
type engineKey struct{}

func withEngine(ctx context.Context, e *engine) context.Context {
	return context.WithValue(ctx, engineKey{}, e)
}

// present lists the principals the app's own population gives, never cached: the lock-out test of an activation and of the seed counts them.
// None given, a failure, or an empty list is an error, so nothing is activated (fail closed).
func present(ctx context.Context) ([]lifecycle.Present, error) {
	e, _ := ctx.Value(engineKey{}).(*engine)
	if e == nil || e.population() == nil {
		return nil, errors.New("no population is given (policy.WithPopulation in policy.Options): the lock-out test cannot run, so nothing is activated")
	}
	return e.population()(ctx)
}

// populationOf is the principals present, and whether a population was given at all (none: the lock-out cannot be tested, but a check can
// still run). A population that fails is an error.
func populationOf(ctx context.Context) ([]lifecycle.Present, bool, error) {
	e, _ := ctx.Value(engineKey{}).(*engine)
	if e == nil || e.population() == nil {
		return nil, false, nil
	}
	people, err := e.population()(ctx)
	return people, true, err
}

// state is the version in force: the head read in the request's transaction, and the meta rows of its document.
type state struct {
	headID, activeID, previousID string
	raw                          []byte // the document of the version in force
	meta                         lifecycle.Meta
}

// loadState reads the head by its key and the version it names. No head, a head that names no active version, and a document of a schema
// this code does not read all give nil: the module is closed. Only an error of the database is an error (a serialization failure is retried).
func loadState(rd z0.Reader) (*state, error) {
	rows, err := rd.List("policy_head", 1)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	head := rows[0]
	id, _ := head["active_id"].(string)
	if id == "" {
		return nil, nil
	}
	v, ok, err := rd.Get("policy_version", id)
	if err != nil || !ok || v["status"] != StatusActive {
		return nil, err
	}
	raw, err := json.Marshal(v["document"])
	if err != nil {
		return nil, nil
	}
	doc, err := ParseDocument(raw)
	if err != nil || doc.Schema != 1 {
		return nil, nil
	}
	hid, _ := head["id"].(string)
	prev, _ := head["previous_id"].(string)
	return &state{headID: hid, activeID: id, previousID: prev, raw: raw, meta: toMeta(doc.Meta)}, nil
}

func toMeta(m Meta) lifecycle.Meta {
	out := lifecycle.Meta{Who: m.Who, PersonOnly: m.PersonOnly, Classes: map[lifecycle.Class]lifecycle.ClassRule{}}
	for name, c := range m.Classes {
		out.Classes[lifecycle.Class(name)] = lifecycle.ClassRule{Need: c.Need, Apart: c.Apart, Moves: c.Moves}
	}
	return out
}

// classify is the class of a change of the active document into the candidate's: meta when a meta row differs, ordinary when no table row
// does, narrows when the check's report of this change proves the candidate admits nothing the active document refuses, and widens
// otherwise (no report, a report of another version in force, or a finding that widens, may widen or did not finish).
func classify(active []byte, candidate any, report any) lifecycle.Class {
	b, err := json.Marshal(candidate)
	if err != nil {
		return lifecycle.ClassWidens
	}
	return lifecycle.Classify(func(old, next []byte) (lifecycle.Class, bool) { return classifier(old, next, report) }, active, b)
}

// reportFor is the report of a version when it was made against the version in force, else nil: a report of another version in force says
// nothing of this change.
func reportFor(v map[string]any, st *state) any {
	if r, ok := v["report"].(map[string]any); ok && str(r, "active") == st.activeID {
		return r
	}
	return nil
}

// provesNoWider says the report proves the change no wider: its widening is pass or narrows and no finding widens, may widen or is incomplete.
func provesNoWider(report any) bool {
	r, ok := report.(map[string]any)
	if !ok {
		return false
	}
	if w, _ := r["widening"].(string); w != "pass" && w != "narrows" {
		return false
	}
	fs, ok := r["findings"].([]any)
	if !ok {
		return false
	}
	for _, f := range fs {
		m, ok := f.(map[string]any)
		if !ok {
			return false
		}
		switch m["code"] {
		case "widens", "may_widen", "incomplete":
			return false
		}
	}
	return true
}

// classifier shows a change is ordinary (no table or meta row differs, only cases and words), meta (a meta row differs), or narrows (the
// report proves the candidate no wider). Anything else it cannot show.
func classifier(old, next []byte, report any) (lifecycle.Class, bool) {
	o, err1 := ParseDocument(old)
	n, err2 := ParseDocument(next)
	if err1 != nil || err2 != nil {
		return "", false
	}
	if !reflect.DeepEqual(o.Meta, n.Meta) {
		return lifecycle.ClassMeta, true
	}
	if slices.ContainsFunc(o.HighImpact, func(k string) bool { return !slices.Contains(n.HighImpact, k) }) {
		return "", false // a key no longer high impact lets one person apply what two applied: it widens, and no table shows it away
	}
	added := len(n.HighImpact) > len(o.HighImpact)
	switch {
	case tablesEqual(o.Tables, n.Tables) && !added:
		return lifecycle.ClassOrdinary, true
	case tablesEqual(o.Tables, n.Tables) || provesNoWider(report): // a key made high impact asks more of a change
		return lifecycle.ClassNarrows, true
	}
	return "", false
}

// plain is a row or a table without what no decision reads: the words, and where in the text it was written.
func plainRow(r Row) Row {
	r.Title, r.Description = "", ""
	r.When = slices.Clone(r.When)
	for i := range r.When {
		r.When[i].Ptr = ""
	}
	return r
}

func plainTable(t Table) Table {
	t.Title, t.Description, t.Rows = "", "", nil
	return t
}

func rowsByKey(t Table) map[string]Row {
	m := map[string]Row{}
	for _, r := range t.Rows {
		m[r.Key] = plainRow(r)
	}
	return m
}

func tablesEqual(a, b []Table) bool {
	if len(a) != len(b) {
		return false
	}
	return narrows(a, b) && narrows(b, a)
}

// narrows says that going from old to next only takes authority away: a table that went held only allow rows, a table that came only
// deny rows, and in a table that stayed (the same but for its rows and words) each row that went was an allow row, each that came a deny row,
// and a row that stayed did not change.
func narrows(old, next []Table) bool {
	nm := map[string]Table{}
	for _, t := range next {
		nm[t.Key] = t
	}
	om := map[string]Table{}
	for _, t := range old {
		om[t.Key] = t
	}
	for k, t := range om {
		nt, ok := nm[k]
		if !ok {
			if slices.ContainsFunc(t.Rows, func(r Row) bool { return r.Effect != allow }) {
				return false
			}
			continue
		}
		if !reflect.DeepEqual(plainTable(t), plainTable(nt)) {
			return false
		}
		orows, nrows := rowsByKey(t), rowsByKey(nt)
		for rk, r := range orows {
			if nr, ok := nrows[rk]; ok {
				if !reflect.DeepEqual(r, nr) {
					return false
				}
			} else if r.Effect != allow {
				return false
			}
		}
		for rk, r := range nrows {
			if _, ok := orows[rk]; !ok && r.Effect != deny {
				return false
			}
		}
	}
	for k, t := range nm {
		if _, ok := om[k]; !ok && slices.ContainsFunc(t.Rows, func(r Row) bool { return r.Effect != deny }) {
			return false
		}
	}
	return true
}

// catalogueHash is the hash of the catalogue a check ran against.
func catalogueHash() (string, error) {
	runningMu.Lock()
	cat := running
	runningMu.Unlock()
	if cat == nil {
		return "", errors.New("no catalogue")
	}
	b, err := json.Marshal(cat)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// rule is the Rule of the four resources: the meta rows of the version in force decide, read from the head in the transaction of the
// request. Nothing here names a kind or a person: see authorize.
func rule(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
	ok, err := authorize(ctx, rd, req)
	if err != nil || !ok {
		return z0.Deny(), err
	}
	return z0.Allow(), nil
}

func scopeOf(req z0.Request, plural string) string {
	switch {
	case req.Move != "":
		return plural + ":" + req.Move
	case req.Op == z0.OpGet || req.Op == z0.OpList:
		return plural + ":read"
	case req.Op == z0.OpCreate:
		return plural + ":create"
	case req.Op == z0.OpDelete:
		return plural + ":delete"
	case req.Op == z0.OpRestore:
		return plural + ":restore"
	}
	return plural + ":update"
}

// authorize is the one judgement of a request of the module. A request of a write the engine makes for its own move (it has an Outer) is
// let through only when it is a step of that move and the move itself is allowed, judged again here. Otherwise the floor and the Who of the
// meta rows come first, then the scope, then what the resource and the move need.
func authorize(ctx context.Context, rd z0.Reader, req z0.Request) (bool, error) {
	st, err := loadState(rd)
	if err != nil || st == nil {
		return false, err
	}
	p := lifecycle.Principal{Actor: req.Actor, Via: req.Via, Kind: req.Kind}
	if req.Resource == "policy_version" && req.Move == "" && req.Old != nil && req.New != nil {
		// z0 asks a write twice, with and without the name of its move. The unnamed ask is the move's only when the write changes nothing a move
		// does not (no title, reason, tags, document or parent); a body that carries more is a plain edit, which is refused unless the version
		// is a draft and the caller its writer, so it is never judged under the more permissive move.
		if changedContent(req.Old, req.New) == "" {
			req.Move = moveOf(req, req.New)
		}
	}
	read := req.Op == z0.OpGet || req.Op == z0.OpList
	if req.Outer != nil && !read { // a read of a step (a reference it names) is judged as any read
		return authorizeStep(ctx, rd, st, req)
	}
	if lifecycle.MayDecide(lifecycle.Meta{}, p) != nil { // the floor
		return false, nil
	}
	// the writer of a pending change may always withdraw it (discard it), whatever the meta rows say: only the floor holds for that, and only
	// the writer withdraws (versionAllowed)
	if (req.Move != "discard" || !writer(req, p.Actor)) && lifecycle.MayDecide(st.meta, p) != nil {
		return false, nil
	}
	pr, ok := z0.PrincipalFrom(ctx)
	plural := plurals[req.Resource]
	if !ok || plural == "" || !z0.HoldsScope(pr.Scopes, scopeOf(req, plural)) {
		return false, nil
	}
	switch req.Resource {
	case "policy_head", "policy_activation":
		return read, nil
	case "policy_approval":
		if req.Op == z0.OpCreate {
			return approveAllowed(rd, st, req, p)
		}
		return read, nil
	}
	if read || req.Op == z0.OpCreate {
		return true, nil // reading is the scope and the Who; a proposal is made by a principal that may decide (the writer's kind)
	}
	return versionAllowed(rd, st, req, p)
}

// plurals names the scope of each resource (the resources themselves are named in the singular).
var plurals = map[string]string{"policy_version": "policy_versions", "policy_head": "policy_head", "policy_approval": "policy_approvals", "policy_activation": "policy_activations"}

func writer(req z0.Request, actor string) bool {
	return slices.ContainsFunc(req.Writers, func(a z0.Author) bool { return a.Actor == actor })
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// versionAllowed judges an edit and the moves of a version.
func versionAllowed(rd z0.Reader, st *state, req z0.Request, p lifecycle.Principal) (bool, error) {
	if req.Old == nil {
		return false, nil
	}
	pending := req.Old["status"] == StatusDraft || req.Old["status"] == StatusChecked
	switch req.Move {
	case "":
		// an edit: a draft only, and only a writer of it (a write to a checked version is its re-check, a move: see moveOf)
		return req.Old["status"] == StatusDraft && writer(req, p.Actor), nil
	case "check":
		return true, nil
	case "discard":
		return pending && writer(req, p.Actor), nil // a withdraw: the writer's alone; nobody else's discard clears a change
	case "activate":
		return activateAllowed(rd, st, req, p)
	}
	return false, nil // retire is the engine's own step of an activation, never a request
}

// approvals reads the approvals of version id bound to digest: the rows that count for what the version is now.
func approvals(rd z0.Reader, id, digest string) ([]lifecycle.Approval, error) {
	rows, err := rd.List("policy_approval", 200, z0.Eq("policy_version_id", id), z0.Eq("report_digest", digest))
	if err != nil {
		return nil, err
	}
	out := make([]lifecycle.Approval, 0, len(rows))
	for _, r := range rows {
		out = append(out, lifecycle.Approval{Actor: str(r, "created_by"), Via: str(r, "via"), Kind: z0.ParseKind(str(r, "actor_kind"))})
	}
	return out, nil
}

func activateAllowed(rd z0.Reader, st *state, req z0.Request, p lifecycle.Principal) (bool, error) {
	digest := str(req.Old, "report_digest")
	if digest == "" {
		return false, nil
	}
	c := classify(st.raw, req.Old["document"], reportFor(req.Old, st))
	if lifecycle.Judge(st.meta, c, module+"."+lifecycle.Activate, module, p, req.Writers) != nil {
		return false, nil
	}
	as, err := approvals(rd, str(req.Old, "id"), digest)
	if err != nil {
		return false, err
	}
	return lifecycle.Confirmations(st.meta, c, module, as, req.Writers) >= lifecycle.Need(st.meta, c), nil
}

// approveAllowed judges the creation of an approval of the version it names, as the meta rows of the version in force say.
func approveAllowed(rd z0.Reader, st *state, req z0.Request, p lifecycle.Principal) (bool, error) {
	id := str(req.New, "policy_version_id")
	v, ok, err := rd.Get("policy_version", id)
	if err != nil || !ok || (v["status"] != StatusChecked && v["status"] != StatusRetired) { // only a version a check made can be approved
		return false, err
	}
	c := classify(st.raw, v["document"], reportFor(v, st))
	return lifecycle.Judge(st.meta, c, module+"."+lifecycle.Approve, module, p, authorsOf(v)) == nil, nil
}

// authorsOf reads the writers of a version as the Reader gives them.
func authorsOf(v map[string]any) []z0.Author {
	var out []z0.Author
	list, _ := v["z0_writers"].([]any)
	for _, w := range list {
		if m, ok := w.(map[string]any); ok {
			out = append(out, z0.Author{Actor: str(m, "actor"), Via: str(m, "via")})
		}
	}
	return out
}

// authorizeStep lets through a write of an activation: the retirement of the version in force, the row of the trail and the move of the
// head, each only as a step of the activate move of the version, which is judged again here, never by the resource alone.
func authorizeStep(ctx context.Context, rd z0.Reader, st *state, req z0.Request) (bool, error) {
	outer := *req.Outer
	if outer.Resource != "policy_version" || outer.Move != lifecycle.Activate || outer.Outer != nil {
		return false, nil
	}
	next := str(outer.Old, "id")
	if req.Resource == "policy_version" { // the last step: the head already names the version, and the one before it is retired
		return req.Move == "retire" && st.activeID == next && st.previousID == str(req.Old, "id"), nil
	}
	if ok, err := authorize(ctx, rd, outer); err != nil || !ok { // the move is judged again, by the version still in force
		return false, err
	}
	switch req.Resource {
	case "policy_activation":
		k := str(req.New, "kind")
		return req.Op == z0.OpCreate && (k == "activate" || k == "rollback") && str(req.New, "policy_version_id") == next && str(req.New, "from_version_id") == st.activeID, nil
	case "policy_head":
		return (req.Op == z0.OpPatch || req.Op == z0.OpUpdate) && str(req.Old, "id") == st.headID && str(req.New, "active_id") == next && str(req.New, "previous_id") == st.activeID, nil
	}
	return false, nil
}

// moveOf is the move the record makes, as z0 will name it after the hook: the edge of status, and a version that stays checked is
// checked again.
func moveOf(req z0.Request, rec map[string]any) string {
	if req.Old == nil {
		return ""
	}
	to := str(rec, "status")
	switch {
	case to == str(req.Old, "status") && to == StatusChecked:
		return "check"
	case to == str(req.Old, "status"):
		return ""
	}
	return map[string]string{StatusChecked: "check", StatusActive: "activate", StatusRetired: "retire", StatusDiscarded: "discard"}[to]
}

// versionMove is the part of the hook of a version that is the lifecycle: the report is made only by a check, and an activation re-runs
// the check, tests the lock-out and writes its steps in the order status (the move itself), the one in force retired, the trail, the head.
func versionMove(ctx context.Context, req z0.Request, rec map[string]any) error {
	req.Move = moveOf(req, rec) // z0 names the move after the hook, so the hook reads it from the edge the record makes
	var oldReport, oldHash any
	if req.Old != nil {
		oldReport, oldHash = req.Old["report"], req.Old["catalogue_hash"]
	}
	if req.Move != "check" && (!reflect.DeepEqual(rec["report"], oldReport) || !reflect.DeepEqual(rec["catalogue_hash"], oldHash)) {
		return errors.New("the report and the catalogue hash are made by a check, never written")
	}
	acked, err := ackGuard(req, rec)
	if err != nil {
		return err
	}
	if req.Move != "check" && req.Move != "activate" {
		return nil
	}
	rd := z0.ReaderFrom(ctx)
	if ok, err := authorize(ctx, rd, req); err != nil || !ok {
		return err // refused: the rule says so after the hook, with no reason given
	}
	var (
		report map[string]any
		hash   string
		ok     bool
	)
	if req.Move == "activate" { // the activation compares the digests of the inputs of the stored report and keeps its verdict when they are the same
		if report, hash, ok, err = storedCheck(ctx, rd, req.Old); err != nil {
			return err
		}
	}
	if !ok {
		if report, hash, err = freshCheck(ctx, rd, req.Old); err != nil {
			return err
		}
	}
	if req.Move == "check" {
		rec["report"], rec["catalogue_hash"] = report, hash
		return nil
	}
	if !reflect.DeepEqual(report, req.Old["report"]) || hash != str(req.Old, "catalogue_hash") {
		return errors.New("the version in force or the catalogue changed since this version was checked: check it again, and have it approved again")
	}
	return activate(ctx, rd, req, rec, report, blockedBy(report, acked))
}

// wideningBlock is the code the report's widening member asks the activation to name: none for pass and narrows, its own value for widens,
// may_widen and incomplete, and incomplete for a member that is missing or unknown (fail closed: a report that does not say is not a proof).
func wideningBlock(report map[string]any) string {
	switch w := str(report, "widening"); w {
	case "pass", "narrows":
		return ""
	case "widens", "may_widen", "incomplete":
		return w
	}
	return "incomplete"
}

// blockedBy keeps of the codes an activation named those of a finding that blocks (or of the widening member) in the fresh report: an acknowledgement of a finding the
// report does not have is nothing, and is neither judged nor put on the trail.
func blockedBy(report map[string]any, acked []string) []string {
	var out []string
	if w := wideningBlock(report); w != "" && slices.Contains(acked, w) {
		out = append(out, w)
	}
	findings, _ := report["findings"].([]any)
	for _, f := range findings {
		m, _ := f.(map[string]any)
		if code := str(m, "code"); str(m, "severity") == sevBlocks && slices.Contains(acked, code) && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	slices.Sort(out)
	return out
}

const maxAcknowledge = 16

// ackGuard keeps `acknowledge` to the activation. A check clears it (an acknowledgement is bound to the report it was made on, and a re-check
// makes another); every other move but the activation leaves it as it was. At the activation it returns the acknowledgeable codes named
// (anything else named is ignored: nothing but the codes above can be acknowledged).
func ackGuard(req z0.Request, rec map[string]any) ([]string, error) {
	switch req.Move {
	case "check":
		rec["acknowledge"] = nil
		return nil, nil
	case "activate":
		var named []any
		switch v := rec["acknowledge"].(type) {
		case nil:
		case []any:
			named = v
		default:
			return nil, errors.New("acknowledge is a list of codes")
		}
		if len(named) > maxAcknowledge {
			return nil, errors.New("acknowledge names too many codes")
		}
		var out []string
		for _, n := range named {
			code, ok := n.(string)
			if !ok || len(code) > 64 {
				return nil, errors.New("acknowledge is a list of codes")
			}
			if slices.Contains(acknowledgeable, code) && !slices.Contains(out, code) {
				out = append(out, code)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	var was any
	if req.Old != nil {
		was = req.Old["acknowledge"]
	}
	if !reflect.DeepEqual(rec["acknowledge"], was) {
		return nil, errors.New("an acknowledgement is made with the activation, never written")
	}
	return nil, nil
}

// gate refuses an activation while a finding of the report blocks it, unless it is an acknowledgeable code the activator acknowledged
// (and, where the active meta rows name policy.acknowledge, may). The meta rows are the only rule of who: none is written here.
func gate(st *state, req z0.Request, rec map[string]any, report map[string]any, acked []string) error {
	var open []string
	findings, _ := report["findings"].([]any)
	for _, f := range findings {
		m, _ := f.(map[string]any)
		if str(m, "severity") == sevBlocks && !slices.Contains(acked, str(m, "code")) {
			open = append(open, str(m, "code")+" at "+str(m, "pointer"))
		}
	}
	if w := wideningBlock(report); w != "" && !slices.Contains(acked, w) { // the member decides as the findings do, and a report that forgot a finding still says it
		open = append(open, w+" (the widening of the report)")
	}
	if len(open) > 0 {
		return fmt.Errorf("the activation is blocked by %s: a finding is acknowledged by naming its code in acknowledge, and only %s may be", strings.Join(open, ", "), strings.Join(acknowledgeable, ", "))
	}
	if len(acked) == 0 {
		return nil
	}
	named := false
	for _, c := range st.meta.Classes {
		named = named || slices.Contains(c.Moves, module+".acknowledge")
	}
	if !named { // fail closed: with no class listing the move nobody is allowed it (so the person_only floor needs no second reading)
		return errors.New("no class of the active meta rows lists " + module + ".acknowledge, so a finding cannot be acknowledged")
	}
	p := lifecycle.Principal{Actor: req.Actor, Via: req.Via, Kind: req.Kind}
	if err := lifecycle.Judge(st.meta, classify(st.raw, rec["document"], reportFor(map[string]any{"report": report}, st)), module+".acknowledge", module, p, req.Writers); err != nil {
		return fmt.Errorf("this principal may not acknowledge: %w", err)
	}
	return nil
}

func activate(ctx context.Context, rd z0.Reader, req z0.Request, rec map[string]any, report map[string]any, acked []string) error {
	raw, err := json.Marshal(rec["document"])
	if err != nil {
		return err
	}
	doc, err := ParseDocument(raw)
	if err != nil {
		return err
	}
	people, err := present(ctx)
	if err != nil {
		return err
	}
	for _, f := range lockOutFindings(toMeta(doc.Meta), people) { // defence in depth: the check refuses this too, by the same function
		if f.Severity == sevRefuses {
			return errors.New(f.Detail)
		}
	}
	st, err := loadState(rd)
	if err != nil || st == nil {
		return errors.Join(err, errors.New("no version is in force"))
	}
	if err := gate(st, req, rec, report, acked); err != nil {
		return err
	}
	kind := "activate"
	if rows, err := rd.List("policy_activation", 1, z0.Eq("policy_version_id", str(req.Old, "id"))); err != nil {
		return err
	} else if len(rows) > 0 {
		kind = "rollback"
	}
	w := z0.WriterFrom(ctx)
	if _, err := w.Create("policy_activation", map[string]any{"kind": kind, "reason": str(req.Old, "reason"), "policy_version_id": str(req.Old, "id"), "from_version_id": st.activeID,
		"acknowledged": strings.Join(acked, ",")}); err != nil {
		return err
	}
	if err := w.Patch("policy_head", st.headID, map[string]any{"active_id": str(req.Old, "id"), "previous_id": st.activeID}); err != nil {
		return err
	}
	return w.Patch("policy_version", st.activeID, map[string]any{"status": StatusRetired})
}
