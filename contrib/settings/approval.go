// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"errors"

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

// Indexes: one approval for each setting, version and actor, so a count of approvals counts actors; a second is the 409 of the index.
func (SettingApproval) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("setting", "record_version", "created_by")}
}

// Hook keeps an approval append-only: a delete withdraws it, nothing changes or restores it.
func (SettingApproval) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, _ map[string]any) error {
		switch req.Op {
		case z0.OpDelete, z0.OpCreate:
			return nil
		}
		return errors.New("an approval never changes and a withdrawn one is not restored: approve again")
	}
}
