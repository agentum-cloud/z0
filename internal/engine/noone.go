// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// NoUserOps is what the rule of r lets a request with no user do, asked at start: the name of every operation (each Op, then each move
// by its name, which is a patch) for which the rule, called as a request would call it (the same scope function, a Reader over tx that
// remembers its reads, as the probe of the controls does), allows the request {Actor: "", Op, Move, Resource, At: at}. The probe has no
// record, so only a rule that refuses the empty actor first is reliably closed. Only an explicit refusal (a Deny, no rule in an app that
// has one) is closed: an Allow counts even when it narrows to nothing at run time, and so does a rule that fails or panics for this
// request (unshown: it could not be shown to deny, and may decide on a record it was not given). An error of the database (or the
// context) is returned: the start cannot say, so it fails. A resource with no rule has the closed rule from the assembly, so it shows no operation.
func NoUserOps(ctx context.Context, tx model.Tx, r model.Resource, at time.Time, m *Memo) (open []string, unshown bool, err error) {
	panicked := false
	try := func(name string, req model.Request) error {
		req.Resource, req.At = r.Name, at
		_, err := scopeWith(ctx, &reader{tx: tx, peers: r.Peers, memo: m.m, panicked: &panicked}, r, req)
		var ref *model.Refusal
		switch {
		case err == nil:
			open = append(open, name)
		case !errors.As(err, &ref):
			return err
		case ref.Cause != nil: // the rule failed or panicked, or its scope did not fit: not a Deny
			open, unshown = append(open, name), true
		}
		return nil
	}
	for _, op := range model.Ops {
		if err := try(string(op), model.Request{Op: op}); err != nil {
			return nil, false, err
		}
	}
	for _, mv := range r.Moves {
		if err := try(mv.Name, model.Request{Op: model.OpPatch, Move: mv.Name}); err != nil {
			return nil, false, err
		}
	}
	return open, unshown, nil
}

// Memo holds the reads of one start probe, shared by every rule it asks: a View is read-only, so what a rule read cannot change under it.
type Memo struct{ m *memo }

// NewMemo is an empty Memo.
func NewMemo() *Memo {
	return &Memo{&memo{gets: map[[2]string]getAnswer{}, lists: map[string][]map[string]any{}, aggs: map[string]aggAnswer{}}}
}
