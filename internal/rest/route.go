// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"errors"
	"slices"

	"github.com/agentum-cloud/z0/internal/approval"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

type protectedStore interface {
	Protected() bool
	ControlWrite(context.Context, func(model.Tx) error) error
}

var errMixed = errors.New("a protected batch must contain only control operations or only business operations")
var errChangedTarget = errors.New("the approval target changed. Send the request again")

// Classify creates from the operation catalogue, never a target supplied by the caller.
// Law: Duties.cited_request
func destination(tx model.Tx, o batchOp, multiple bool) (bool, error) {
	res := o.r.Name
	if o.row.Read != nil {
		return false, nil
	}
	ctl := model.IsDefinition(res)
	if res == model.ResApprovalRequest || res == model.ResApproval {
		rec := o.body
		if o.row.Op != model.OpCreate {
			var err error
			var found bool
			ctl, found, err = engine.ApprovalControl(tx, res, o.id)
			if multiple && err == nil && !found {
				return false, model.ErrApprovalRefused //mutant:equivalent negate-bool choose returns errMixed before reading the flag
			}
			if err != nil {
				return false, err
			}
		} else {
			if res == model.ResApprovalRequest {
				name, _ := rec["operation"].(string)
				target := ""
				if r, op := approval.Lookup(o.r.Peers, name); !r.Unstored && op.Writes && op.Read == nil {
					target = r.Name
				}
				rec = model.Record{"resource": target}
			}
			var err error
			if multiple && res == model.ResApproval {
				id, _ := rec["approval_request_id"].(string)
				if _, valid := model.UUIDBytes(id); !valid {
					return false, model.ErrApprovalRefused //mutant:equivalent negate-bool choose returns errMixed before reading the flag
				}
				var found bool
				ctl, found, err = engine.ApprovalControl(tx, model.ResApprovalRequest, model.CanonicalID(id))
				if err == nil && !found {
					return false, model.ErrApprovalRefused
				}
			} else {
				ctl, err = engine.Control(tx, res, rec)
			}
			if err != nil {
				return false, err
			}
		}
	}
	if o.cites != "" {
		cited, ok, err := engine.ApprovalControl(tx, model.ResApprovalRequest, o.cites)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, model.ErrApprovalRefused
		}
		if cited && !ctl {
			return false, model.ErrApprovalRefused
		}
		ctl = ctl || cited
	}
	return ctl, nil
}

// Law: Duties.routed
func (h resourceHandler) routed(ctx context.Context, ops []batchOp, fn func(model.Tx) error) error {
	p, ok := h.store.(protectedStore)
	if !ok || !p.Protected() {
		return h.store.Do(ctx, fn)
	}
	choose := func(tx model.Tx) (bool, error) {
		var ctl bool
		for i, o := range ops {
			candidate, err := destination(tx, o, len(ops) > 1)
			if len(ops) > 1 && errors.Is(err, model.ErrApprovalRefused) {
				return false, errMixed
			}
			if err != nil {
				return false, err
			}
			// Law: Duties.mixed
			if i > 0 && candidate != ctl {
				return false, errMixed
			}
			ctl = candidate
		}
		return ctl, nil
	}
	if !slices.ContainsFunc(ops, func(o batchOp) bool {
		return o.cites != "" || o.r.Name == model.ResApproval || o.r.Name == model.ResApprovalRequest && o.row.Op != model.OpCreate
	}) {
		control, err := choose(nil)
		if err != nil {
			return err
		}
		if control {
			return p.ControlWrite(ctx, fn)
		}
		return h.store.Do(ctx, fn)
	}
	var control bool
	if err := h.store.View(ctx, func(tx model.Tx) error { var err error; control, err = choose(tx); return err }); err != nil {
		return err
	}
	write := h.store.Do
	if control {
		write = p.ControlWrite
	}
	return write(ctx, func(tx model.Tx) error {
		again, err := choose(tx)
		if err != nil {
			return err
		}
		if again != control {
			return errChangedTarget
		}
		err = fn(tx)
		// A refusal must not distinguish a hidden approval from a missing one.
		if !control && len(ops) > 1 && (errors.Is(err, model.ErrForbidden) || errors.Is(err, model.ErrNotFound)) {
			return errMixed
		}
		return err
	})
}
