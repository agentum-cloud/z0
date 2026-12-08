// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
)

// Partition is what a schema's method Partition() says of where its records belong when one app serves several companies, branches or
// other owners of data (not PostgreSQL's table partitioning). It is made by [PartitionBy] or [Global]; the zero value declares nothing.
// Experimental.
//
//	func (InvoiceItem) Partition() z0.Partition { return z0.PartitionBy("invoice.company") }
//	func (Currency) Partition() z0.Partition    { return z0.Global() }
type Partition struct{ p model.Partition }

// PartitionBy declares that a record of the resource belongs to the partition of the root its path leads to: the names of edges, from
// the resource to the root, separated by dots ("invoice.company": the item's edge invoice, then the invoice's edge company, which is
// the root). Every edge of the path must be required and Immutable, the path has at most 4 hops (5 edges), never returns to a resource
// and ends at the root; the app must give [WithPartitioning]. Experimental.
func PartitionBy(path string) Partition {
	return Partition{model.Partition{Kind: model.PartitionPath, Path: path}}
}

// Global declares that a record of the resource belongs to no partition (a currency, a user): it lifts the partition constraint only,
// it is not public, and the resource may not hold an edge to a partitioned resource other than the root. Experimental.
func Global() Partition { return Partition{model.Partition{Kind: model.PartitionGlobal}} }

// PartitionMode is how an app partitions its data. Experimental.
type PartitionMode uint8

const (
	// Strict makes every resource declare [PartitionBy] or [Global]: a resource that declares nothing stops the start. The mode is
	// always given by [WithPartitioning], never inferred, so removing the last Partition() method does not turn isolation off.
	Strict PartitionMode = iota + 1
)

// Entitlement says which resource holds who may enter which partition: [Entitled]. Experimental.
type Entitlement struct{ e model.Entitlement }

// Entitled names the resource whose live records say that a user is entitled to a root: the name of the resource, of its edge to a
// user (a Global resource) and of its edge to the root, both required, with one record at most for a user and a root (a
// z0.Unique(user, root)). The resource must be Global. The root is the target of its root edge; it declares nothing, its records are
// partitioned by their own id. Experimental.
func Entitled(resource, user, root string) Entitlement {
	return Entitlement{model.Entitlement{Resource: resource, User: user, Root: root}}
}

// WithPartitioning makes the app serve several partitions of data in one database (Experimental): mode is [Strict], e says who may
// enter which partition ([Entitled]). It stops the start (exit 2) while a resource declares no partition, a path is wrong, or the
// entitlement is not what Entitled says. Without it an app runs as before, and a resource that declares [PartitionBy] stops the start.
func WithPartitioning(mode PartitionMode, e Entitlement) Option {
	return func(c *config) { c.partitioning = &partitioning{mode, e} }
}

// partitioning is what WithPartitioning gave.
type partitioning struct {
	mode PartitionMode
	ent  Entitlement
}

// partitionFault is the declaration error of the partitions of rs against the option, nil when there is none.
func (c config) partitionFault(rs []model.Resource) error {
	if c.partitioning == nil {
		return model.CheckPartition(rs, nil)
	}
	if c.partitioning.mode != Strict {
		return errors.New("WithPartitioning: the mode must be z0.Strict")
	}
	return model.CheckPartition(rs, &c.partitioning.ent.e)
}
