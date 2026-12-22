// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/agentum-cloud/z0/internal/model"
)

// The law of references: a live record names only live targets (INV). Two checks keep it, both inside the write's
// transaction. A write that makes a record live (create, update, patch, restore) reads each target and refuses one that is not
// live; a delete reads the live records that name the one deleted, after the writes its Hook asked for, and refuses while there is
// one. Under SERIALIZABLE the two
// reads and the writes cannot all happen: PostgreSQL aborts one of a create and a delete that cross, and the retry sees the other.
// The foreign key of the table is a second line: its violation means these checks were missed.

// Referenced is a delete that would leave a live record naming the deleted one. Cascade says the edge is declared Cascade() and the
// records that name this one are nested deeper than one request deletes.
type Referenced struct {
	Resource, Field string
	Cascade         bool
}

func (e *Referenced) Error() string {
	if e.Cascade {
		return fmt.Sprintf("the live records of %s that name this one in %s are nested deeper than one request deletes with it (at most %d levels): delete the deepest first, then this one", e.Resource, e.Field, maxDepth)
	}
	return fmt.Sprintf("a live record of %s still names this one in %s", e.Resource, e.Field)
}

// InUse is an erase of a record that a flow run still going works on.
type InUse struct{}

func (e *InUse) Error() string { return "a flow run that is still going works on this record" }

// checkNotInUse refuses an erase of record id of r while a flow run of a live status names it: the predicate the erase's own mask uses (Tx.RunNames),
// so a run the erase would mask is a run that refuses it. A wait needs no check: it ends wait_record_gone. An app with no flow runs has none to meet.
func checkNotInUse(tx model.Tx, r model.Resource, id string) error {
	if _, ok := r.Peers[flowRun]; !ok {
		return nil
	}
	named, err := tx.RunNames(r.Name, id, model.LiveRun)
	if err != nil {
		return err
	}
	if named {
		return &InUse{}
	}
	return nil
}

// flowRun is the resource of the runs of the flow engine (flow.ResRun, which this layer cannot import).
const flowRun = "flow_run"

// bodyKey carries the names of the fields the client's body names, taken at the start of an outer write, before its Hook runs.
type bodyKey struct{}

// Names is a set of the names of a body's members: the ones the client's body names, which check A asks the token for (withBody).
type Names map[string]struct{}

// NamesOf is the set of the names body holds.
func NamesOf(body model.Record) Names {
	names := make(Names, len(body))
	for k := range body {
		names[k] = struct{}{}
	}
	return names
}

// withBody notes names, the field names the client's body holds (a create's, a PATCH's body, an action's Input, a /batch item's body, an MCP
// call's arguments, a hypermedia form's: every route reaches an Op with the client's body; a PUT's are PrepareReplace's, taken before the
// Defaults). The set is made once, from the body as the client sent it; a Hook sees the record, never this set, so it cannot add to it. An
// inner write (a Hook's Writer, a cascade, a step) sets its own from its own record, and asks no token name whatever it holds (scopeWith); a
// delete, a restore and a regenerate change no Ref.
// Law: RefScope.token_read_through_body_edges
func withBody(ctx context.Context, names Names) context.Context {
	return context.WithValue(ctx, bodyKey{}, names)
}

// checkTargets (check A) refuses a record that names a target the actor cannot get: one that is not live, or that the get scope of
// its own resource hides (it is refused as if absent). A record that names itself is skipped (it counts as live), so one that
// does so can be restored.
// It judges the Refs the write names: each one the client's body names (withBody), whatever its value, the stored one too; each one whose
// value the write changes (the Hook's, a replace's Default); and every Ref of a create and of a restore (the record before is not live). A Ref
// that an update or a patch of a live record keeps, unnamed by the body and unchanged (model.SameValue), is not judged again: its target is
// live by INV (check B refuses the target's delete while this record names it), and the writer's grant was judged when the edge was made. So
// the answer reads nothing of a kept target, neither its visibility nor its state. A judged Ref whose target the actor cannot get, hidden,
// deleted or absent alike, is a 400 unknown_reference at its pointer.
// A Ref the client's body names and the write changes is asked the token's get scope of its target's resource as well as its rule: the
// client chose that target. Every other judged Ref (one the Hook fills, one the body sends again unchanged, a default) is part of the action's
// own operation, which the token's one scope covers: only the rule of the target is asked (one action, one scope).
// A Ref the caller's mask hides (named holds it: reader.named) changes when, and only when, the body names it, a replace writes it or the Hook
// changed it, never by comparing values: a guess of the stored target sent again is asked as a change.
// Law: Reference.step_preserves
func checkTargets(ctx context.Context, tx model.Tx, r model.Resource, old, rec model.Record, hidden map[string]bool) error {
	var errs []FieldError
	type view struct { // what the actor can get of a target resource: the records that satisfy fs, none when !can
		fs  []model.Where
		can bool
	}
	type asking struct { // a target resource, asked with the token's get scope (a Ref the body names and changes) or by its rule alone
		target string
		token  bool
	}
	named, _ := ctx.Value(bodyKey{}).(Names)
	oldLive := old != nil && model.IsLive(old) // an update or a patch of a live record; a create and a restore judge every Ref
	views := map[asking]view{}                 // asked once for each
	for _, f := range r.Fields {
		id, _ := rec[f.Name].(string)
		if f.Type != model.Ref || id == "" {
			continue
		}
		if f.Target == r.Name && id == rec["id"] {
			continue
		}
		changed := !model.SameValue(f, old[f.Name], rec[f.Name])
		// Law: MaskWrite.declassify_any_order
		if n, isHidden := hidden[f.Name]; isHidden {
			changed = n
		}
		_, inBody := named[f.Name]
		// Law: RefScope.rows_judge_named_edges
		if oldLive && !inBody && !changed { // kept: live by INV, never read again
			continue
		}
		// Law: RefScope.checkA_iff
		key := asking{f.Target, inBody && changed}
		v, asked := views[key]
		if !asked {
			t, known := r.Peers[f.Target]
			if !known {
				t = model.Resource{Name: f.Target, Judge: model.Closed, Peers: r.Peers} // a target the app does not know has no rule: closed
			}
			askCtx := ctx
			if !key.token {
				askCtx = unchecked(ctx)
			}
			fs, can, _, err := canGet(askCtx, tx, t)
			if err != nil {
				return err
			}
			v = view{fs, can}
			views[key] = v
		}
		shown := false // the target's row, live or deleted, is within the actor's view: whether it is live is no news to the actor
		live := false
		if v.can {
			target, ok, err := tx.Get(f.Target, id)
			if err != nil {
				return err
			}
			if ok {
				if shown, err = model.Matches(tx, v.fs, target); err != nil {
					return err
				}
				live = model.IsLive(target)
			}
		}
		if shown && live {
			continue
		}
		errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeUnknownReference, Detail: fmt.Sprintf("field %q must name a record of %s that exists and is not deleted", f.Name, f.Target)})
	}
	if errs == nil {
		return nil
	}
	inv := newInvalid(errs)
	inv.Code = model.CodeUnknownReference
	return inv
}

// deletePrivate is the cascade of the delete of record id into the Private children of kind that name it in the edge in: queued as the
// per-row deletes are (after the parent's own judgement and write, before its check B), in the parent's transaction, as its actor, with the
// parent's delete as Outer. When no live child names id, nothing is asked and nothing written. Else the delete of kind is judged ONCE, with no
// record: a Private resource has no Hook, no get is asked of it, and its rows read the principal alone (decision checkTable), so that one
// judgement is the judgement of every child (SetWrite.privateKid_of_fieldBlind). A refusal is the parent's 409 referenced, nothing written;
// an allow is ONE statement that soft-deletes every live child (Tx.DeleteNaming). It writes no audit announcement, no outbox row (no handler
// holds a Private resource) and counts nothing against the caps of the chain: one statement, whatever the number of children, and no
// cascade below a private child (it is no edge's target). The read of a live child opens nothing (Answer): it asks whether one exists, and a
// value the module's SQL wrote is never core's to open.
// Law: SetWrite.const_set_once
func deletePrivate(ctx context.Context, tx model.Tx, kind model.Resource, in model.Inbound, id string, by model.Stamp) error {
	live, err := tx.List(kind.Name, model.Query{
		Filters:   []model.Where{{Field: in.Field, Type: model.Ref, Cmp: model.Eq, Value: id}},
		SortField: "created_at", SortType: model.Time, Limit: 1, Answer: true,
	})
	if err != nil || len(live) == 0 { // no child, no question (SetWrite.judge_empty_breaks)
		return err
	}
	rd := &reader{tx: tx, peers: kind.Peers}
	fs, err := ruleScope(ctx, rd, kind, request(ctx, kind, model.OpDelete))
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		return &Referenced{Resource: in.From, Field: in.Field}
	}
	if err != nil {
		return err
	}
	// a scope that would test a record: no row of a Private table gives one (decision checkPrivate refuses it at save and at start), so this
	// stands only against a table that got past both
	if len(fs) > 0 { //mutant:equivalent drop-cond no saved row of a Private table yields filters (checkPrivate), so this never holds
		return &Referenced{Resource: in.From, Field: in.Field}
	}
	_, err = tx.DeleteNaming(kind.Name, in.Field, id, by)
	return err
}

// checkNotNamed (check B) refuses to delete record id of r while a live record names it. A record of r that names itself is not
// counted: it goes with the one deleted. Nor is a record a cascade of the chain has queued for delete (a diamond: a record that names
// the deleted one and a record the cascade deletes first; the queued delete runs in this transaction, and a fault of it undoes all).
//
// Law: Reference.reachable_inv
func checkNotNamed(ctx context.Context, tx model.Tx, r model.Resource, id string) error {
	c, _ := ctx.Value(chainKey{}).(*chain)
	for _, in := range r.Inbound {
		limit := 2 // the record itself and one more
		if c != nil {
			limit += len(c.queued)
		}
		recs, err := tx.List(in.From, model.Query{
			Filters:   []model.Where{{Field: in.Field, Type: model.Ref, Cmp: model.Eq, Value: id}},
			SortField: "created_at", SortType: model.Time, Limit: limit,
		})
		if err != nil {
			return err
		}
		for _, rec := range recs {
			kidID, _ := rec["id"].(string)
			if in.From == r.Name && kidID == id || c != nil && c.queued[[2]string{in.From, kidID}] {
				continue
			}
			return &Referenced{Resource: in.From, Field: in.Field}
		}
	}
	return nil
}

// queueCascade queues the delete of each live record that names record id of r through an edge declared Cascade(): one delete for
// each, run after the delete of id is stored (runQueue), in the same transaction and as the same actor, through OpDelete, so each is
// judged by its own rows with the delete of id as Outer and has its Hook, audit row and outbox message. A child that refuses fails the
// whole delete. The children are the set of the edge (SetWrite): each a record once, at most maxDepth levels, and no cap on their number (a
// client with 5,000 grants goes with its delete); a delete that would pass the depth is 409 referenced (Cascade). A record that names
// itself is not queued: it goes with the one deleted (checkNotNamed skips it); a record the chain already wrote is not queued twice (so a
// record two edges or two paths reach is deleted once, whatever the order of the declarations: checkNotNamed skips the queued ones).
// A record the chain wrote and does not delete stays live, and checkNotNamed refuses the delete. A child the actor cannot delete or get, or whose
// Hook refuses (the reason is logged, never shown), makes the delete 409 referenced, as a referrer of a restrict edge does (the answer names the resource and the edge, never a record), so
// a parent the actor can see is never 404. A referrer of a restrict edge is left to checkNotNamed, which runs after the queue.
// Law: Reference.cascade_is_chain
func queueCascade(ctx context.Context, tx model.Tx, r model.Resource, id string) error {
	q, _ := ctx.Value(queueKey{}).(*queue)
	for _, in := range r.Inbound {
		if !in.Cascade || q == nil {
			continue
		}
		if kind := r.Peers[in.From]; kind.Private {
			q.runs = append(q.runs, func(ctx context.Context, tx model.Tx) error { return deletePrivate(ctx, tx, kind, in, id, q.by) })
			continue
		}
		kids, err := listAll(tx, in.From, model.Query{Filters: []model.Where{{Field: in.Field, Type: model.Ref, Cmp: model.Eq, Value: id}}})
		if err != nil {
			return err
		}
		kind, ok := r.Peers[in.From]
		if !ok {
			return fmt.Errorf("z0: the resource %q of a Cascade edge is not in the app", in.From)
		}
		for _, kidID := range kids {
			if in.From == r.Name && kidID == id {
				continue
			}
			switch q.chain.take(in.From, kidID, q.depth, false) {
			case capNone:
			case capSeen:
				continue
			default:
				return &Referenced{Resource: in.From, Field: in.Field, Cascade: true}
			}
			if q.chain.queued == nil {
				q.chain.queued = map[[2]string]bool{}
			}
			q.chain.queued[[2]string{in.From, kidID}] = true
			q.runs = append(q.runs, func(ctx context.Context, tx model.Tx) error {
				_, found, err := OpDelete(ctx, tx, kind, kidID, q.by, 0)
				_, denied := errors.AsType[*model.Refusal](err)
				hook, hooked := errors.AsType[*HookRefusal](err)
				// a Hook that panicked or whose Writer failed did not answer: its fault reaches the caller as it is, never hidden as a conflict
				hooked = hooked && !hook.fault
				if hooked { // the reason is the kid's own: the parent's actor may not read it, the log does
					slog.ErrorContext(ctx, "z0: the Hook of a child refused its delete, so the delete of its parent is refused", "resource", in.From, "field", in.Field, "reason", hook.Msg)
				}
				if denied || hooked || err == nil && !found || errors.Is(err, model.ErrNotFound) {
					return &Referenced{Resource: in.From, Field: in.Field}
				}
				return err
			})
		}
	}
	return nil
}
