// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

// Direct writes at once, in one transaction, for code that is no request (z0.Do): each call runs the operation a client's write runs, so the
// scope, the rule, the Hook (and the writes it asks for, as the same actor, with Outer), the Strict check of the moves and the outbox rows
// are the ones the API's write of the same request has. It is the Writer of a Hook with the answer in hand: the caps are the Writer's (a
// record once, at most maxInner writes in all), counted over the chain of every write of one Direct. A refusal, a record that is not there
// and an invalid body are errors of the call, and the caller (z0.Tx) fails the whole transaction on the first.
type Direct struct {
	ctx   context.Context // carries the one chain of every write below
	tx    model.Tx
	peers map[string]model.Resource
	by    model.Stamp
}

// NewDirect is a Direct over tx for the actor, the instant and the request id ctx carries; by is the stamp of its writes.
func NewDirect(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) *Direct {
	ctx = context.WithValue(ctx, chainKey{}, &chain{seen: map[[2]string]bool{}})
	return &Direct{ctx: ctx, tx: tx, peers: peers, by: by}
}

// Reader reads the live records of any resource, raw, in the transaction (what a Hook's ReaderFrom gives).
func (d *Direct) Reader() model.Reader { return &reader{tx: d.tx, peers: d.peers} }

// Allowed is the question of z0.Allowed asked in this transaction: the rules in force in it, with its own writes.
func (d *Direct) Allowed(ctx context.Context, req model.Request) error {
	return AllowedIn(ctx, d.tx, d.peers, req)
}

// Admitted asks the rule of resource whether it admits an op of the actor and the mark ctx carries, with no record in hand: nil when some row
// does (whatever it asks of the record), a *model.Refusal when none does (Undecided: no row says anything of the request) or a row denies. op
// is a write operation or the name of a move of the resource, which the rows ask as a patch that is that move. It is the start's check that
// the app wrote the rows of a module (z0.WithHandler); an error of the database is returned as it is.
func (d *Direct) Admitted(resource string, op model.Op) error {
	return admitted(d.ctx, &reader{tx: d.tx, peers: d.peers}, resource, op)
}

// HookAdmitted is [Direct.Admitted] asked inside a Hook, in the transaction of its write, as the actor and the mark ctx carries (the Hook's
// context, which the caller may mark): the check of a handler's Needs as a table is activated.
func HookAdmitted(ctx context.Context, resource string, op model.Op) error {
	hr, ok := model.ReaderFrom(ctx).(*hookReader)
	if !ok {
		return errors.New("z0: HookAdmitted is asked inside a Hook only")
	}
	if hr.done.Load() {
		return errReaderClosed
	}
	hr.mu.Lock()
	defer hr.mu.Unlock()
	rd := &reader{tx: hr.rd.tx, peers: hr.rd.peers} // its own mask: the Hook's reader keeps its own
	err := admitted(ctx, rd, resource, op)
	if rd.dbErr != nil {
		hr.rd.fail(rd.dbErr) // the write fails with the database's error, whatever the Hook does with this one
	}
	return err
}

// admitted is the one Admitted: the rule of resource asked for op with no record, through rd.
func admitted(ctx context.Context, rd *reader, resource string, op model.Op) error {
	r, ok := rd.peers[resource]
	if !ok {
		return fmt.Errorf("z0: the app has no resource %q", resource)
	}
	r.Peers = rd.peers
	req := request(ctx, r, op)
	if m, ok := r.MoveByName(string(op)); ok {
		req.Op, req.Action = model.OpPatch, m.Name
	}
	_, err := ruleScope(ctx, rd, r, req)
	return err
}

// write counts a write of the record id of resource against the caps and runs it.
func (d *Direct) write(resource, id string, prep func(r model.Resource) (string, error), run func(r model.Resource) (model.Record, bool, error)) (model.Record, error) {
	r, ok := d.peers[resource]
	if !ok {
		return nil, fmt.Errorf("z0.Do: the app has no resource %q", resource)
	}
	r.Peers = d.peers
	if prep != nil {
		var err error
		if id, err = prep(r); err != nil {
			return nil, err
		}
	}
	id = model.CanonicalID(id)
	switch d.ctx.Value(chainKey{}).(*chain).take(resource, id, 0) {
	case capSeen:
		return nil, fmt.Errorf("z0.Do: the record %s %s is written twice in one Do", resource, id)
	case capMany:
		return nil, fmt.Errorf("z0.Do: more than %d writes (its Hooks' included) in one Do", maxInner)
	}
	rec, found, err := run(r)
	switch {
	case err != nil:
		return nil, err // an operation may return the record with the error of its outbox row: the write fails whole
	case !found:
		return nil, model.ErrNotFound
	}
	return rec, nil
}

// prepCreate checks and completes the body of a create of r (a Digest resource's is refused) and says its id: rec's, else a new one.
func prepCreate(r model.Resource, rec *map[string]any) (string, error) {
	if _, digest := r.DigestField(); digest {
		return "", errors.New("z0.Do: a create of a Digest resource makes a value that only a request may show")
	}
	var err error
	if *rec, err = asBody(*rec); err != nil {
		return "", err
	}
	if err := PrepareCreate(r, *rec); err != nil {
		return "", err
	}
	if id, _ := (*rec)["id"].(string); id != "" {
		return id, nil
	}
	id := model.NewID()
	(*rec)["id"] = id
	return id, nil
}

// Create is a client's create of rec (the id of rec, else a new one).
func (d *Direct) Create(resource string, rec map[string]any) (model.Record, error) {
	return d.write(resource, "", func(r model.Resource) (string, error) { return prepCreate(r, &rec) }, func(r model.Resource) (model.Record, bool, error) {
		out, err := OpCreate(d.ctx, d.tx, r, rec, d.by)
		return out, err == nil, err
	})
}

// CreateIfAbsent is Create that makes the record only when no live record holds its unique key (key names it, "" for the one the resource
// declares: see uniqueKeyOf); else it makes nothing and answers the id of the record that holds it. The judge, the Hook, the checks of the
// record and the statements to the database are the same for a taken and a free key; made is true when it was made.
func (d *Direct) CreateIfAbsent(resource, key string, rec map[string]any) (id string, made bool, err error) {
	a := &absentRun{}
	_, err = d.write(resource, "", func(r model.Resource) (string, error) {
		var err error
		if a.key, err = uniqueKeyOf(r, key); err != nil {
			return "", err
		}
		return prepCreate(r, &rec)
	}, func(r model.Resource) (model.Record, bool, error) {
		_, err := OpCreate(context.WithValue(d.ctx, absentKey{}, a), d.tx, r, rec, d.by)
		return nil, err == nil, err
	})
	if err != nil {
		return "", false, err
	}
	return a.id, a.made, nil
}

// Update is a client's PUT of rec on the record id.
func (d *Direct) Update(resource, id string, rec map[string]any) (model.Record, error) {
	return d.write(resource, id, func(r model.Resource) (string, error) {
		var err error
		if rec, err = asBody(rec); err != nil {
			return "", err
		}
		return id, PrepareReplace(r, rec)
	}, func(r model.Resource) (model.Record, bool, error) { return OpUpdate(d.ctx, d.tx, r, id, rec, d.by, 0) })
}

// Patch is a client's merge patch on the record id.
func (d *Direct) Patch(resource, id string, patch map[string]any) (model.Record, error) {
	return d.write(resource, id, func(r model.Resource) (string, error) {
		var err error
		if patch, err = asBody(patch); err != nil {
			return "", err
		}
		return id, Prepare(r, patch, true)
	}, func(r model.Resource) (model.Record, bool, error) { return OpPatch(d.ctx, d.tx, r, id, patch, d.by, 0) })
}

// Delete is a client's delete of the record id.
func (d *Direct) Delete(resource, id string) (model.Record, error) {
	return d.write(resource, id, nil, func(r model.Resource) (model.Record, bool, error) { return OpDelete(d.ctx, d.tx, r, id, d.by, 0) })
}

// Restore is a client's restore of the record id.
func (d *Direct) Restore(resource, id string) (model.Record, error) {
	return d.write(resource, id, nil, func(r model.Resource) (model.Record, bool, error) { return OpRestore(d.ctx, d.tx, r, id, d.by, 0) })
}

// Move is a client's POST of the declared move on the record id, with body for its Input.
func (d *Direct) Move(resource, id, move string, body map[string]any) (model.Record, error) {
	var m model.Move
	return d.write(resource, id, func(r model.Resource) (string, error) {
		var ok bool
		if m, ok = r.MoveByName(move); !ok {
			return "", fmt.Errorf("z0.Do: the resource %q has no action %q", resource, move)
		}
		if _, digest := r.DigestField(); digest && m.Name == model.ActivateMove {
			return "", errors.New("z0.Do: the activate of a Digest resource makes a value that only a request may show")
		}
		var err error
		if body, err = asBody(body); err != nil {
			return "", err
		}
		return id, Prepare(r, body, true)
	}, func(r model.Resource) (model.Record, bool, error) {
		return OpMove(d.ctx, d.tx, r, m, id, body, d.by, 0)
	})
}
