// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0"
)

// SettingApproval is one approval of a setting at the version the approver read: a row of the policy counts the approvals of the version a
// confirm applies, so a write of the setting after the approval leaves it counting nothing. Which record_version may be approved, who may
// approve and withdraw, and how many approvals a confirm needs are rows too. An app adds it beside Setting.
type SettingApproval struct{ z0.Schema }

// Fields lists the approval.
func (SettingApproval) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("record_version").Immutable(),
		z0.String("reason").MaxLen(500).Optional().Immutable(),
	}
}

// Edges: the setting approved.
func (SettingApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("setting", Setting{}).Immutable()}
}

// Hook keeps an approval append-only (a delete withdraws it, nothing changes or restores it) and one for each actor, setting and
// version, so a count of approvals counts actors.
func (SettingApproval) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpDelete:
			return nil
		case z0.OpCreate:
		default:
			return errors.New("an approval never changes and a withdrawn one is not restored: approve again")
		}
		// ponytail: a read, not a unique index (Indexes takes no system column): SERIALIZABLE keeps two of them from both passing.
		mine, err := z0.ReaderFrom(ctx).List("setting_approval", 1, z0.Eq("setting_id", rec["setting_id"]),
			z0.Eq("record_version", rec["record_version"]), z0.Eq("created_by", req.Actor))
		if err != nil {
			return err
		}
		if len(mine) > 0 {
			return fmt.Errorf("you already approved this version of the setting: %w", z0.ErrStale)
		}
		return nil
	}
}
