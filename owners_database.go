// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// The held transaction does no work for the declaration. It pins the people
// while the serializable transaction writes and checks the platform.
// Law: Kinds.checked_twice
func holdOwners(ctx context.Context, a *App, c config, owners []string, declare func(map[string]string, func() error) error) error {
	s := a.store.(*postgres.Store)
	l := c.ownerLookup
	if !s.Protected() || l == nil || len(owners) == 0 {
		return declare(nil, nil)
	}
	if l.check == nil {
		return wrongSetup(errors.New("protected database: custom OwnerResolve is not supported"))
	}
	ctx, cancel := context.WithTimeout(ctx, startBudget)
	defer cancel()
	var known bool
	err := s.Control().DoRaw(ctx, postgres.RunOptions{ReadOnly: true}, func(raw pgx.Tx, _ model.Tx) error {
		return raw.QueryRow(ctx, `SELECT EXISTS(SELECT FROM "public"."z0_owner" WHERE owners_key=$1)`, dec.OwnerKey(owners)).Scan(&known)
	})
	if err != nil {
		return err
	}
	if known {
		return declare(map[string]string{}, nil)
	}
	people := map[string]string{}
	actx, _ := AsHandler(l.h).ctx(c.judge.Shipped(ctx))
	err = s.DoRaw(actx, postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) error {
		return inTx(actx, a.peers, raw, tx, nil, func(t Tx) error {
			for _, k := range owners {
				id, err := l.resolve(t, k)
				if err != nil {
					return fmt.Errorf("policy: the owner %s: %w", k, err)
				}
				if id == "" {
					return errors.New("the owner lookup answered no id")
				}
				people[k] = id
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	var ids []string
	for _, id := range people {
		if _, ok := model.UUIDBytes(id); ok {
			ids = append(ids, id)
		}
	}
	return s.DoRaw(actx, postgres.RunOptions{ReadCommitted: true, Idle: 2 * startBudget}, func(held pgx.Tx, _ model.Tx) error {
		if _, err := held.Exec(ctx, `SELECT id FROM "public"."users" WHERE id=ANY($1::uuid[]) ORDER BY id FOR UPDATE`, ids); err != nil {
			return err
		}
		// A serializable disable may already have read the old owners.
		// A row lock alone lets it commit against that stale snapshot after
		// release. Leave a new tuple with the same values so it must retry.
		// Law: Kinds.checked_twice
		if _, err := held.Exec(ctx, `UPDATE "public"."users" SET id=id WHERE id=ANY($1::uuid[])`, ids); err != nil {
			return err
		}
		check := func() error {
			err := l.check(actx, held, people)
			if err == nil {
				_, err = held.Exec(ctx, "SELECT 1")
			}
			if err != nil && held.Conn().IsClosed() {
				return errors.New("lost the connection holding the owners")
			}
			return err
		}
		if err := check(); err != nil {
			return err
		}
		return declare(people, check)
	})
}
