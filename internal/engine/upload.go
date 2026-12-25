// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
)

// MayUpload asks the rule of r whether the actor of ctx may do one of ops (create or update: those the token holds the scope of, or
// both) to a record of r, before a file is stored for it: any Allow passes, a narrowed one too (the record does not exist yet, so a rule that depends on the record cannot be judged here: it is judged
// when a record claims the file). A denial, an error of the rule and a panic are a *model.Refusal and write nothing; an error of the
// database is returned as it is. The token's scopes and the Hook are not asked here.
func MayUpload(ctx context.Context, store model.Store, r model.Resource, ops []model.Op) error {
	if len(ops) == 0 {
		return &model.Refusal{Resource: r.Name} // no operation to ask: nothing is allowed
	}
	return store.View(ctx, func(tx model.Tx) error {
		rd := &reader{tx: tx, peers: r.Peers}
		var err error
		for _, op := range ops {
			if _, err = ruleScope(ctx, rd, r, request(ctx, r, op)); err == nil {
				return nil
			}
			if _, refused := errors.AsType[*model.Refusal](err); !refused {
				return err
			}
		}
		return err
	})
}
