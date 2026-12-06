// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// NoUserOps is what the table of r lets a request with no user do, asked at start: the name of every operation (each Op, then each move
// by its name, which is a patch) for which the judge, asked as a request would ask it (the same scope function, a Reader over tx that
// remembers its reads, as the probe of the controls does), allows the request {Actor: "", Op, Move, Resource, At: at}. The probe has no
// record, so a row on the record is the scope it makes. Only a refusal is closed (no table in force, a deny, a table that fails): an
// allow counts even when it narrows to nothing at run time. An error of the database (or the context) is returned: the start cannot say,
// so it fails.
func NoUserOps(ctx context.Context, tx model.Tx, r model.Resource, at time.Time, m *Memo) (open []string, err error) {
	try := func(name string, req model.Request) error {
		req.Resource, req.At = r.Name, at
		_, err := scopeWith(ctx, &reader{tx: tx, peers: r.Peers, memo: m.m}, r, req)
		switch {
		case err == nil:
			open = append(open, name)
		case !errors.Is(err, model.ErrForbidden):
			return err
		}
		return nil
	}
	for _, op := range model.Ops {
		if err := try(string(op), model.Request{Op: op}); err != nil {
			return nil, err
		}
	}
	for _, mv := range r.Moves {
		if err := try(mv.Name, model.Request{Op: model.OpPatch, Move: mv.Name}); err != nil {
			return nil, err
		}
	}
	return open, nil
}

// Memo holds the reads of one start probe, shared by every rule it asks: a View is read-only, so what a rule read cannot change under it.
type Memo struct{ m *memo }

// NewMemo is an empty Memo.
func NewMemo() *Memo {
	return &Memo{&memo{gets: map[[2]string]getAnswer{}, lists: map[string][]map[string]any{}, aggs: map[string]aggAnswer{}}}
}
