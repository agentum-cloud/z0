// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// A decider is a resource whose moves decide a pending change of something other than a policy version: the module that owns the moves
// (the "module" of "module.move" in the meta rows), the class of the change, who proposed the pending change (read from the record), whether
// the actor proposed it, and whether a switch of the module that predates the rows still asks the confirmer to be apart.
type decider struct {
	module string
	// class is the class of the change a move makes, as the server computes it from the record before and after.
	class    func(move string, old, rec map[string]any) lifecycle.Class
	writers  func(req z0.Request) ([]z0.Author, bool)
	proposer func(old map[string]any, actor, via string) bool
	apart    func(rd z0.Reader, resource string) (bool, error)
	edge     func(old, rec map[string]any) string
	pending  func(old map[string]any) bool
	// lockMove is the move the lock-out check asks the deny rows about; confirms are the moves that gather the confirmations of the meta rows
	// (a need above one is refused: they cannot be gathered), none meaning every move of the resource; apartMoves are the moves a confirmer apart from the writers is asked for besides
	// the ones lifecycle.Judge asks it for (every move ending in approve or confirm).
	lockMove   string
	alsoMoves  []string // the moves that the principal who makes lockMove makes in the same request: an activation over a head retires it
	confirms   []string
	apartMoves []string
}

// widens is the class of a change that can only be a widening.
func widens(string, map[string]any, map[string]any) lifecycle.Class { return lifecycle.ClassWidens }

// deciders are the resources of the other modules whose decision moves the meta rows judge ([DecisionMoves]). A pending change of a setting
// exists only for a high-impact key (a write of any other is in force at once), so every confirm is judged as a change that widens: the class
// a high-impact change needs, whose need and apart the shipped meta templates set. A flow version's moves are judged by the class of what they do:
// publish, activate and adopt widen, retire, discard and renew narrow ([flowClass]); none of the moves of a flow gathers confirmations, so a class that
// asks more than one refuses them all.
var deciders = map[string]decider{
	"setting": {module: "settings", class: widens, writers: func(req z0.Request) ([]z0.Author, bool) { return settingWriters(req.Old) },
		proposer: settingProposer, apart: settingApart, edge: settingEdge, pending: settingPending, lockMove: "confirm", confirms: []string{"confirm"}},
	"flow_version": {module: "flow", class: flowClass, writers: flowWriters,
		proposer: never, apart: noApart, edge: flowVersionEdge, pending: neverPending, lockMove: "activate", alsoMoves: []string{"retire"}, apartMoves: []string{"activate"}},
	"flow_task": {module: "flow", class: func(string, map[string]any, map[string]any) lifecycle.Class { return lifecycle.ClassOrdinary },
		writers: func(z0.Request) ([]z0.Author, bool) { return nil, true }, proposer: never, apart: noApart, edge: flowTaskEdge, pending: neverPending, lockMove: "resolve"},
}

func never(map[string]any, string, string) bool { return false }
func neverPending(map[string]any) bool          { return false }
func noApart(z0.Reader, string) (bool, error)   { return false, nil }

// flowWriters are everyone who wrote a version: the writers the core recorded, and every writer of the version an adopter copied (the copy's own
// writers are the adopter alone), which contrib/flow keeps in adopted_from_authors as a list of {actor, via}. The field name and the shape are a
// contract with contrib/flow (authorsOf); change both together.
func flowWriters(req z0.Request) ([]z0.Author, bool) {
	out := slices.Clone(req.Writers)
	list, _ := req.Old["adopted_from_authors"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, z0.Author{Actor: str(m, "actor"), Via: str(m, "via")})
	}
	return out, true
}

// flowClass is the class of a move of a flow version: publish, activate and adopt widen (they give a flow authority), retire and discard take
// authority away, and a renew narrows: the module keeps a renewal within what the version already held (the stored scopes cut to the fresh
// token's, a changed catalogue refused), so the only thing it extends is the time of an authority the same actor already holds, by that actor's fresh
// request; anyone else adopts instead.
func flowClass(move string, _, _ map[string]any) lifecycle.Class {
	switch move {
	case "retire", "discard", "renew":
		return lifecycle.ClassNarrows
	}
	return lifecycle.ClassWidens
}

// flowVersionEdge is the move an edit of a flow version makes whatever the route: the edge of its status, or the flip of the field of renew
// or of adopt.
func flowVersionEdge(old, rec map[string]any) string {
	if rec == nil {
		return ""
	}
	if o, n := str(old, "status"), str(rec, "status"); o != n {
		switch {
		case o == "draft" && n == "published":
			return "publish"
		case n == "active":
			return "activate"
		case o == "active" && n == "retired":
			return "retire"
		case o == "draft" && n == "discarded":
			return "discard"
		}
		return ""
	}
	switch {
	case str(old, "renewal") != str(rec, "renewal"):
		return "renew"
	case str(old, "adoption") != str(rec, "adoption"):
		return "adopt"
	}
	return ""
}

// flowTaskEdge is the move an edit of a task makes: an open task that ends resolved is a resolve.
func flowTaskEdge(old, rec map[string]any) string {
	if rec != nil && str(old, "status") == "open" && str(rec, "status") == "resolved" {
		return "resolve"
	}
	return ""
}

// judged is the decider of a resource when the meta rows judge its decision moves: the module has one for this resource name AND the resource of the
// running catalogue is that module's (its fields tell it from an app's own of the same name). It is the ONE predicate of whether the engine judges
// these moves: the decider asks it, and so does the answer to Governed, which a module's Hook reads to leave the judging to the engine, so the Hook
// and the engine never both skip it. False fails closed: the Hook keeps its own check.
func judged(resource string) (decider, bool) {
	dr, ok := deciders[resource]
	return dr, ok && holds(runningCatalogue(), resource)
}

// separateKey is the key of the switch of contrib/settings that asks the confirmer to differ from the proposers: the meta row `apart`
// supersedes it, and a stored ON value is still honoured (this module cannot import the settings module, so the key is copied).
const separateKey = "settings.confirm.separate_person"

// settingApart is whether the stored switch separate_person is on now, read through the reader of the request's transaction: a value that does
// not decode as a bool, or a null, reads as on (failing open would let a proposer confirm); no override in force is the default, off.
func settingApart(rd z0.Reader, resource string) (bool, error) {
	rows, err := rd.List(resource, 1, z0.Eq("key", separateKey))
	if err != nil {
		return false, err
	}
	if len(rows) == 0 || str(rows[0], "status") != "active" {
		return false, nil
	}
	var on *bool
	if json.Unmarshal([]byte(str(rows[0], "value")), &on) != nil || on == nil {
		return true, nil
	}
	return *on, nil
}

// settingEdge is the decision move an edit of a setting makes whatever the route: a pending proposal (set or reset) that ends as none is a
// confirm, as rejected a reject. The hook has rewritten every other field from old, so the edge is all a client chose. The write asked for
// the move is asked again for its other edits (the value, the status) with no move: those are the move's own bookkeeping, judged with it.
func settingEdge(old, rec map[string]any) string {
	if p := str(old, "proposal"); p != "set" && p != "reset" {
		return ""
	}
	switch str(rec, "proposal") {
	case "none":
		return "confirm"
	case "rejected":
		return "reject"
	}
	return ""
}

// settingPending is whether the record holds a proposal a person has yet to decide.
func settingPending(old map[string]any) bool {
	p := str(old, "proposal")
	return p == "set" || p == "reset"
}

// settingProposer is whether the principal made the CURRENT proposal: the actor is the one in proposed_by and acts through the same agent
// as proposed_via (none for none). An earlier proposer the current one replaced, and an agent that was only the via of an earlier proposal,
// are not: their reject is a decision.
func settingProposer(old map[string]any, actor, via string) bool {
	return actor != "" && actor == str(old, "proposed_by") && via == str(old, "proposed_via")
}

// settingWriters are everyone who proposed to the pending change of a setting, as its record keeps them (a JSON list of ids: the person and
// the agent of each proposal since the last decision). A list that cannot be read, is empty or holds an empty id gives false: nobody can be
// shown apart from its writers.
func settingWriters(old map[string]any) ([]z0.Author, bool) {
	var ids []string
	if json.Unmarshal([]byte(str(old, "proposers")), &ids) != nil || len(ids) == 0 || slices.Contains(ids, "") {
		return nil, false
	}
	out := make([]z0.Author, 0, len(ids)+1)
	for _, id := range ids {
		out = append(out, z0.Author{Actor: id})
	}
	return append(out, z0.Author{Actor: str(old, "proposed_by"), Via: str(old, "proposed_via")}), true
}

// decide judges a request that makes a decision move of a resource of another module (the confirm or the reject of a setting) by the meta
// rows of the version in force, with the same evaluation as an activation: the floor, the Who, the class of the change (widens: it is a high-impact setting),
// the moves the class lets decide, the moves kept to a person, and the confirmer apart from the proposers. A table never ALLOWS the move (no
// allow row, and no missing row of its own action, matters), but an enforced deny row of it that fires on the move (its action is the move's,
// whatever the route: the edge makes the move, and the move's own other edits are asked with it) refuses it: a deny row only narrows. The table
// of the version in force also decides whether the principal may SEE the record (a table that does not show it makes the move the 404 of an
// absent id, and with no table for the resource the move is closed). The proposer of a pending change may always withdraw it (reject): only
// the floor holds for that, no deny row either. ok is false when the request is no such move, or the resource is an app's own that
// only has the name of the settings module's.
func (e *engine) decide(ctx context.Context, rd z0.Reader, resource string, req z0.Request) (d z0.Decision, ok bool, err error) {
	dr, found := judged(resource)
	if !found {
		return z0.Decision{}, false, nil
	}
	if req.Op == z0.OpDelete && dr.pending(req.Old) { // the end of a pending proposal by a delete is the reject it is, not a write of the tables
		req.Move = "reject"
	}
	if req.Move == "" {
		req.Move = dr.edge(req.Old, req.New)
	}
	move := dr.module + "." + req.Move
	if req.Move == "" || !slices.Contains(DecisionMoves, move) {
		return z0.Decision{}, false, nil
	}
	st, err := loadState(rd)
	if err != nil {
		return z0.Deny(), true, err
	}
	refuse := func(reason string, args ...any) (z0.Decision, bool, error) {
		slog.InfoContext(ctx, "policy: refused", append([]any{"resource", resource, "op", req.Op, "move", move, "reason", reason}, args...)...)
		return z0.Deny(), true, nil
	}
	if st == nil {
		return refuse("no version is in force, or the head cannot be read")
	}
	if !e.sees(ctx, rd, resource, req) {
		return refuse("the table of the version in force does not show this record to the principal")
	}
	p := lifecycle.Principal{Actor: req.Actor, Via: req.Via, Kind: req.Kind}
	writers, known := dr.writers(req)
	class := dr.class(req.Move, req.Old, req.New)
	// A withdrawal: the principal made the current proposal (the actor and the agent it acted through). No one else, whatever they proposed before.
	if req.Move == "reject" && dr.proposer(req.Old, req.Actor, req.Via) {
		if err := lifecycle.MayDecide(lifecycle.Meta{}, p); err != nil {
			return refuse(err.Error())
		}
		return z0.Allow(), true, nil
	}
	meta := st.meta
	sep, err := dr.apart(rd, resource)
	if err != nil {
		return z0.Deny(), true, err
	}
	if cr := meta.Classes[class]; sep && !cr.Apart { // the stored switch can only add the separation
		meta.Classes = maps.Clone(meta.Classes)
		cr.Apart = true
		meta.Classes[class] = cr
	}
	if !known && meta.Classes[class].Apart { // the proposers cannot be read: nobody is shown apart from them
		return refuse("the proposers of the pending change cannot be read")
	}
	if err := lifecycle.Judge(meta, class, move, dr.module, p, writers); err != nil {
		return refuse(err.Error())
	}
	if slices.Contains(dr.apartMoves, req.Move) && meta.Classes[class].Apart && lifecycle.Shares(p, writers) {
		return refuse("a confirmer is apart from the writers of the change")
	}
	if (len(dr.confirms) == 0 || slices.Contains(dr.confirms, req.Move)) && lifecycle.Need(meta, class) > 1 { // a change keeps one confirmation: it cannot gather the others
		return refuse("confirmations_unsupported: the meta rows ask more than one confirmation of this change, which it cannot store yet", "need", lifecycle.Need(meta, class))
	}
	rows, err := e.denied(ctx, rd, resource, req)
	switch {
	case err != nil:
		return z0.Deny(), true, err
	case rows != nil:
		return refuse("an enforced deny row of the tables of the version in force fires on this move", "rows", rows)
	}
	return z0.Allow(), true, nil
}

// denied is the keys of the enforced deny rows of the version in force that fire on the move of req for its principal and the record it
// decides (nil when none does). A deny row only narrows: a move the meta rows allow is refused by one, and no row of a table ever allows it.
// A deny row that holds for some records is applied to this one by the store, the way a get is; a NULL on a deny cell denies.
func (e *engine) denied(ctx context.Context, rd z0.Reader, resource string, req z0.Request) ([]string, error) {
	_, comp, err := e.inForce(rd)
	if err != nil || comp == nil {
		return []string{"(no version)"}, err // sees refused first: a version that cannot be read stays a refusal
	}
	f, fires, always, tr, err := comp.denial(req, CredentialFrom(ctx))
	if len(tr.Audit) > 0 {
		slog.InfoContext(ctx, "policy: audit rows would deny", "resource", resource, "op", req.Op, "move", req.Move, "rows", tr.Audit)
	}
	rows := tr.Deny
	switch {
	case err != nil || !fires:
		return nil, err
	case always:
		return append([]string{}, rows...), nil
	}
	hit, err := rd.List(resource, 1, z0.Eq("id", str(req.Old, "id")), z0.Unless(z0.All(), f))
	if err != nil || len(hit) == 1 {
		return nil, err
	}
	return append([]string{}, rows...), nil // the record is outside what the deny rows leave
}

// sees is whether the table of the version in force lets the principal of req read the record of the request (the answer a get would give):
// false when no table names the resource, none of its rows lets the principal read, or the record is outside what they let it read. An error of
// the database is not an answer: the request stays refused.
func (e *engine) sees(ctx context.Context, rd z0.Reader, resource string, req z0.Request) bool {
	_, comp, err := e.inForce(rd)
	id := str(req.Old, "id")
	if err != nil || comp == nil || id == "" {
		return false
	}
	f, all, ok, err := comp.visible(req, CredentialFrom(ctx))
	if err != nil || !ok {
		return false
	}
	if all {
		return true
	}
	rows, err := rd.List(resource, 1, z0.Eq("id", id), f)
	return err == nil && len(rows) == 1
}
