// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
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

// WithPartitioning makes the app serve several partitions of data (companies, branches, other owners; not PostgreSQL's table
// partitioning) in one database, each person seeing the partitions it is entitled to (Experimental). e says who may enter which
// ([Entitled]). Every resource is partitioned unless its schema says `func (T) Global() bool { return true }` (a currency, a user,
// the entitlement itself), and the root, which is partitioned by its own id. z0 adds to each partitioned resource one required
// Immutable edge to the root, named like the root edge of e (the edge company is the column company_id), unless the resource
// declares an edge of that name already; a field named like the column is refused. On a partitioned resource Unique means unique
// within the partition: z0 puts the column first in each unique constraint, and a value that is unique across the app (an
// external id a webhook looks up) lives on a Global resource. It stops the start (exit 2) while the entitlement is not what Entitled
// says, a partition edge is optional or not Immutable, or a Global resource names a partitioned one. Without it an app runs as
// before. Experimental.
func WithPartitioning(e Entitlement) Option {
	return func(c *config) { c.partitioning = &partitioning{e} }
}

// partitioning is what WithPartitioning gave.
type partitioning struct {
	ent Entitlement
}

// partitionEntitlement is the entitlement of the app, nil when it does not partition.
func (c config) partitionEntitlement() *model.Entitlement {
	if c.partitioning == nil {
		return nil
	}
	return &c.partitioning.ent.e
}

// partitionFault is the declaration error of the partitions of rs (with the partition edges added) against the option, nil when there is none.
func (c config) partitionFault(rs []model.Resource) error {
	if c.partitioning == nil {
		return nil
	}
	return errors.Join(model.CheckPartition(rs, &c.partitioning.ent.e), c.partitionedUseFault(rs))
}

// judgeBypasses are the writes that go round the judge, each with the names of the resources or tables it writes. A resource of one of
// these names that is partitioned stops the start: the write has no actor and no partition, so it would either skip the partition row
// (a leak) or be refused by it. The list is the SQL exceptions of internal/z0vet/wrote (identity's insertUser and the probe user on the
// users, touchKey on the keys) with core's own: the activation and stop steps that the judge allows without the table, the outbox and the
// sweeps of the files, whose tables are no resource.
var judgeBypasses = []struct {
	what   string
	writes []string
}{
	{"the activation and the stop step of a decision version, which the judge allows without the table in force", []string{"decision", "decision_version"}},
	{"identity's insertUser and its start probe, SQL on the users", []string{"user"}},
	{"identity's touchKey, SQL on the keys", []string{"api_key"}},
	{"the outbox, claimed and purged outside every transaction of a request", []string{"z0_outbox"}},
	{"the sweeps of the files", []string{"z0_files", "z0_file_chunks"}},
}

// partitionedUseFault is the faults of what a partitioned app does with its partitioned resources outside the judge's reach: a module's
// Need, a bypass of the judge, a first table that lets a visitor in.
func (c config) partitionedUseFault(rs []model.Resource) error {
	part := c.partitioned(rs)
	var errs []error
	for _, m := range c.modules {
		for _, n := range m.needs {
			if part[n.Resource] {
				errs = append(errs, fmt.Errorf("WithModule %q: the Need of %q is on a resource of a partition: the module writes with no actor and no partition, which the partition row refuses: make %q Global(), or drop the Need", m.name, n.Resource, n.Resource))
			}
		}
	}
	for _, b := range judgeBypasses {
		for _, name := range b.writes {
			if part[name] {
				errs = append(errs, fmt.Errorf("resource %q is partitioned, and %s writes it round the judge: give it the method Global() bool returning true", name, b.what))
			}
		}
	}
	for _, doc := range c.decisions.Seed {
		var entries []struct {
			Name, Resource string
			Table          json.RawMessage
		}
		if json.Unmarshal(doc, &entries) != nil { // CheckSeeds says what is wrong with a document
			continue
		}
		for _, e := range entries {
			if part[e.Resource] && bytes.Contains(e.Table, []byte("$request.anonymous")) {
				errs = append(errs, fmt.Errorf("WithSeed: the table %q of resource %q lets a visitor in ($request.anonymous), and the resource is partitioned: a visitor has no partition, so the partition row refuses every request of one; drop the row, or make the resource Global()", e.Name, e.Resource))
			}
		}
	}
	return errors.Join(errs...)
}

// partitioned is the names of the resources of rs whose records the judge restricts to the partitions of the asker: those that declare a
// path or are stamped, and the root of the partitioning, partitioned by its own id. Nil when the app does not partition.
func (c config) partitioned(rs []model.Resource) map[string]bool {
	if c.partitioning == nil {
		return nil
	}
	e, root := c.partitioning.ent.e, ""
	for _, r := range rs {
		if f, ok := r.Member(e.Root); ok && r.Name == e.Resource {
			root = f.Target
		}
	}
	out := map[string]bool{}
	for _, r := range rs {
		if k := r.Partition.Kind; k == model.PartitionPath || k == model.PartitionStamp || r.Name == root {
			out[r.Name] = true
		}
	}
	return out
}
