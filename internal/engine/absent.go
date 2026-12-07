// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

// inserter is a Tx that inserts a record, or finds the live one that holds its unique key, in one statement (the PostgreSQL one).
type inserter interface {
	InsertIfAbsent(resource string, rec model.Record, key model.UniqueIndex) (stored model.Record, made bool, err error)
}

type absentKey struct{}

// absentRun is one create-if-absent in flight: the unique key it names, and what commit leaves of it.
type absentRun struct {
	key  model.UniqueIndex
	used bool // commit has taken the write: it takes one only
	id   string
	made bool
}

// uniqueKeyOf is the unique key a create-if-absent of r goes by: the one unique constraint r declares. A resource with none, with more than
// one (the call names none), a tuple checked at COMMIT, a Part edge (a create bumps the record it is part of, which a key that is taken must not),
// or a File field (a create claims the file before the insert) is refused, loudly, at the first call.
func uniqueKeyOf(r model.Resource) (model.UniqueIndex, error) {
	keys := r.UniqueIndexes()
	switch {
	case len(keys) == 0:
		return model.UniqueIndex{}, fmt.Errorf("z0.Do: CreateIfAbsent of %q: the resource declares no unique key", r.Name)
	case len(keys) > 1:
		return model.UniqueIndex{}, fmt.Errorf("z0.Do: CreateIfAbsent of %q: the resource declares %d unique keys, and the call names none of them", r.Name, len(keys))
	case keys[0].Deferred:
		return model.UniqueIndex{}, fmt.Errorf("z0.Do: CreateIfAbsent of %q: its unique key is checked at the commit, which cannot tell a taken key at the insert", r.Name)
	}
	for _, f := range r.Fields {
		if f.Part || f.Type == model.File {
			return model.UniqueIndex{}, fmt.Errorf("z0.Do: CreateIfAbsent of %q: the field %q is a Part edge or a File, whose create writes beyond the record", r.Name, f.Name)
		}
	}
	return keys[0], nil
}

// commitAbsent is commit's end of a create-if-absent: ONE statement inserts the record or finds the live one that holds its key, then the
// Matches run on the record (the stored one, or the candidate when the key was taken) and ONE statement writes the outbox rows (none when
// the key was taken), so a taken and a free key issue the same statements to the database, whatever the Matches read. A taken key writes
// nothing: no new version, no UPDATE trigger, no row. The Hook may not have asked for a write: the record may not be made.
func commitAbsent(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record, by model.Stamp, a *absentRun) error {
	a.used = true
	if q, _ := ctx.Value(queueKey{}).(*queue); q != nil && len(q.runs) > 0 {
		return errors.New("z0.Do: the Hook of a CreateIfAbsent asked for a write: the record may not be made, so it may not")
	}
	ins, ok := tx.(inserter)
	b, okb := tx.(batcher)
	if !ok || !okb {
		return errors.New("z0.Do: the transaction is not one of the PostgreSQL store")
	}
	stored, made, err := ins.InsertIfAbsent(r.Name, rec, a.key)
	if err != nil {
		return err
	}
	a.id, _ = stored["id"].(string)
	a.made = made
	if len(r.Outbox) == 0 {
		return nil
	}
	if made {
		rec = stored
	}
	ms, err := messages(ctx, tx, r, model.OpCreate, derived(ctx, r, nil, rec), nil, rec, by, request(ctx, r, model.OpCreate), false)
	if err != nil {
		return err
	}
	if !made {
		ms = nil
	}
	return b.EnqueueAll(ms)
}
