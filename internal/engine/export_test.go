// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import "github.com/agentum-cloud/z0/internal/model"

// MeetUpTo is the list of the partitions of the chain ids (n members) with a cap of limit seats for each member.
func MeetUpTo(tx model.Tx, e model.Resource, user, root string, ids []string, n int, limit int) ([]string, error) {
	return meet(tx, e, user, root, ids, n, "", limit)
}
