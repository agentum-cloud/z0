// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// TriggerRecord projects a get in the delivery transaction. A refusal is
// indistinguishable from absence. A failed read must abort the decision.
func TriggerRecord(ctx context.Context, tx model.Tx, r model.Resource, id string, deleted bool) (model.Record, bool, error) {
	rec, found, shown, err := getMask(ctx, tx, r, id, deleted)
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		return nil, false, nil
	}
	if err != nil || !found {
		return nil, false, err
	}
	rows := []model.Record{rec}
	if err = mask(tx, r, rows, shown); err != nil {
		return nil, false, err
	}
	rec, err = answer(tx, r, rows[0])
	return rec, err == nil, err
}

// A blocker has to be visible in the caller's list and through its get,
// with the same fields as the evidence of a single run. Compile both
// before the limit, even when the caller may see no runs at all.
func (rd *reader) FlowSkips(ctx context.Context, version, flow, record string) ([]model.Skip, error) {
	r := rd.peers[model.ResFlowRun]
	ctx = withoutChain(ctx)
	var scope []model.Where
	for _, op := range []model.Op{model.OpList, model.OpGet} {
		filters, shown, err := scopeMask(ctx, rd.tx, r, request(ctx, r, op))
		if _, denied := errors.AsType[*model.Refusal](err); denied || r.Judge == nil {
			scope = []model.Where{{Cmp: model.Any}}
			break
		}
		if err != nil {
			return nil, err
		}
		scope = append(scope, filters...)
		for _, name := range []string{"flow_id", "record_id", "status", model.FieldOneRunPerRecord} {
			if c, ok := shown[name]; ok {
				scope = append(scope, shownWhere(r, c)...)
			}
		}
	}
	return rd.tx.(model.TriggerTx).FlowSkips(version, flow, record, scope)
}

// Evidence tests the fields with the same mask that admitted this record,
// including the separate mask for a deleted record.
func (rd *reader) Evidence(ctx context.Context, resource, id string, fields ...string) (model.Record, error) {
	r, ok := rd.peers[resource]
	if !ok || r.Judge == nil || id == "" {
		return nil, nil
	}
	rec, found, shown, err := getMask(withoutChain(ctx), rd.tx, r, id, true)
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		return nil, nil
	}
	if err != nil || !found {
		return nil, err
	}
	hidden, err := failing(rd.tx, r, shown, rec)
	if err != nil || slices.ContainsFunc(fields, func(f string) bool { return hidden[f] }) {
		return nil, err
	}
	return rec, nil
}

// DateInput prepares both reads once per snapshot. Test each scope and
// each field mask against the original record, never a partial projection.
func DateInput(ctx context.Context, tx model.Tx, r model.Resource) (func(model.Record) (model.Record, error), error) {
	var filters []model.Where
	var masks []map[string]model.Cond
	for _, op := range []model.Op{model.OpList, model.OpGet} {
		sc, shown, err := scopeMask(ctx, tx, r, request(ctx, r, op))
		if _, denied := errors.AsType[*model.Refusal](err); denied {
			return func(model.Record) (model.Record, error) { return nil, nil }, nil
		}
		if err != nil {
			return nil, err
		}
		filters = append(filters, sc...)
		if len(shown) > 0 {
			masks = append(masks, shown)
		}
	}
	return func(raw model.Record) (model.Record, error) {
		if ok, err := model.Matches(tx, filters, raw); err != nil || !ok {
			return nil, err
		}
		rec := raw
		for _, shown := range masks {
			hidden, err := failing(tx, r, shown, raw)
			if err != nil {
				return nil, err
			}
			if len(hidden) > 0 {
				rec = maps.Clone(rec)
				for field := range hidden {
					delete(rec, field)
				}
			}
		}
		return answer(tx, r, rec)
	}, nil
}
