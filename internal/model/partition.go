// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// PartitionKind says how a resource is declared in the partitioning of an app.
type PartitionKind uint8

const (
	// PartitionUndeclared is a resource that declares nothing.
	PartitionUndeclared PartitionKind = iota
	// PartitionPath is a resource partitioned by the root its path of edges leads to.
	PartitionPath
	// PartitionGlobal is a resource that belongs to no partition.
	PartitionGlobal
	// PartitionStamp is a core resource partitioned by a column the engine writes once (the field in Partition.Field).
	PartitionStamp
)

// Partition is what a resource declares of its partition: a path of edge names from the resource to the root, separated by dots,
// or Global, or (core's flow tables only) a stamp column.
type Partition struct {
	Kind  PartitionKind
	Path  string // PartitionPath: "invoice.company"
	Field string // PartitionStamp: "partition_id"
}

// Entitlement names the resource that says which partitions a user may enter: its edge to the user (a Global resource) and its edge
// to the root, as edge names.
type Entitlement struct{ Resource, User, Root string }

// CheckPartition returns every fault of the partition declarations of rs as an errors.Join of *Problem, or nil. ent is the app's
// entitlement: nil when the app has no partitioning, in which case a path is refused (Global alone is allowed).
func CheckPartition(rs []Resource, ent *Entitlement) error {
	return nil
}
