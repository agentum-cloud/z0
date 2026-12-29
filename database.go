// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WithPools supplies both runtime pools. They remain the caller's to close.
func WithPools(business, control *pgxpool.Pool) Option {
	return func(c *config) { c.pool, c.control, c.pair = business, control, true }
}

// Law: Duties.no_downgrade
func databasePair(ctx context.Context, b *pgxpool.Pool, getenv func(string) string, c config) (*pgxpool.Pool, func(), error) {
	ctl, closeCtl := c.control, func() {}
	if c.pair && (c.pool == nil || ctl == nil) {
		return nil, closeCtl, errors.New("WithPools needs both the business and control pools")
	}
	if url := getenv("Z0_CONTROL_DATABASE_URL"); url != "" && ctl == nil {
		cfg, err := postgres.Config(url)
		if err != nil {
			return nil, closeCtl, errors.New("cannot read Z0_CONTROL_DATABASE_URL")
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = "pg_catalog"
		ctl, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return nil, closeCtl, errors.New("cannot open the control pool")
		}
		closeCtl = ctl.Close
	}
	protected, err := duties.Pair(ctx, b, ctl)
	if err != nil {
		closeCtl()
		if protected {
			err = fmt.Errorf("protected database: %w", err)
		}
		return nil, func() {}, err
	}
	if protected && c.ownerLookup != nil && c.ownerLookup.check == nil {
		closeCtl()
		return nil, func() {}, wrongSetup(errors.New("protected database: custom OwnerResolve is not supported"))
	}
	return ctl, closeCtl, nil
}

const singleLogin = "single database login. Application SQL can change rules and flows. See docs/deploy.md for two logins."
