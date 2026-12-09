// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"fmt"
	"slices"
	"strings"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"
)

// Turning partitioning on over a table that holds rows is an expand and a contract, each a file of its own, with short locks.
//
// The expand (columnsFirst, expandKeys) only ADDS: the partition column nullable, the new indexes (CONCURRENTLY) and the new keys NOT VALID
// (a brief lock, no scan). It drops nothing: the old unique and the old foreign key stay, so the database goes on refusing a duplicate and
// a line that names no bill, while the new ones skip every row whose partition column is still NULL. A key that replaces one of the same
// name is added under another name (tmpKey).
//
// The contract (contractsOf) is written by the next diff, which finds the column nullable where it is declared required. It runs outside a
// transaction, a statement at a time: the NOT NULL is added NOT VALID (a brief lock, no scan) and validated (SHARE UPDATE EXCLUSIVE:
// reads and writes go on), the keys are validated the same way, and only then are the old keys dropped, the new ones taking their
// name, and the old unique indexes dropped CONCURRENTLY.

// tmpKey is the name a new composite key has beside the old key of the name it will take: PostgreSQL names are 63 bytes at most.
func tmpKey(name string) string { return name[:min(len(name), 59)] + "_new" }

// expandKeys is the part of the expand that is about the keys of a table that gains its partition column: nothing is dropped, and the new
// keys are NOT VALID.
func expandKeys(m *schema.ModifyTable) {
	m.Changes = slices.DeleteFunc(m.Changes, func(c schema.Change) bool {
		switch c.(type) {
		case *schema.DropIndex, *schema.DropForeignKey:
			return true // the contract drops them, after the new ones are valid
		}
		return false
	})
	for i, c := range m.Changes {
		switch c := c.(type) {
		case *schema.ModifyForeignKey:
			fk := *c.To
			fk.Symbol = tmpKey(fk.Symbol)
			m.Changes[i] = &schema.AddForeignKey{F: &fk, Extra: []schema.Clause{&postgres.NotValid{}}}
		case *schema.AddForeignKey:
			c.Extra = append(c.Extra, &postgres.NotValid{})
		}
	}
}

// contractPartition is the contract of one table: not a change Atlas plans, so it is made into statements by PlanChanges (contractStatements).
// The embedded Change is nil: the type only has to be a Change to travel through the diff.
type contractPartition struct {
	schema.Change
	Table, Col string
	Validate   []string    // the keys that include the column: added NOT VALID by the expand
	Swaps      [][3]string // old key, new key under its temporary name, the name it takes
}

// sameKey says two foreign keys join the same columns to the same columns of the same table.
func sameKey(a, b *schema.ForeignKey) bool {
	names := func(cs []*schema.Column) []string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = c.Name
		}
		return out
	}
	return a.RefTable.Name == b.RefTable.Name && slices.Equal(names(a.Columns), names(b.Columns)) && slices.Equal(names(a.RefColumns), names(b.RefColumns))
}

// contractsOf finds, in the changes from the database to the declarations, a partition column that is nullable where it is declared
// required (what the expand left) and replaces its SET NOT NULL, and the change of the keys around it, by a contractPartition.
func contractsOf(changes []schema.Change, from *schema.Schema, part map[string]string) []schema.Change {
	var out []schema.Change
	for _, c := range changes {
		m, ok := c.(*schema.ModifyTable)
		if !ok || part[m.T.Name] == "" {
			out = append(out, c)
			continue
		}
		col := part[m.T.Name]
		ft, found := from.Table(m.T.Name)
		if !found {
			out = append(out, c)
			continue
		}
		var done bool
		m.Changes = slices.DeleteFunc(m.Changes, func(mc schema.Change) bool {
			a, ok := mc.(*schema.ModifyColumn)
			if !ok || a.To.Name != col || a.Change != schema.ChangeNull || a.To.Type.Null {
				return false
			}
			done = true
			return true
		})
		if !done {
			out = append(out, c)
			continue
		}
		k := &contractPartition{Table: m.T.Name, Col: col}
		for _, mc := range slices.Clone(m.Changes) {
			mf, ok := mc.(*schema.ModifyForeignKey)
			if !ok {
				continue
			}
			i := slices.IndexFunc(m.Changes, func(c schema.Change) bool { d, ok := c.(*schema.DropForeignKey); return ok && sameKey(d.F, mf.To) })
			if i < 0 {
				continue
			}
			tmp := m.Changes[i]
			k.Swaps = append(k.Swaps, [3]string{mf.From.Symbol, tmp.(*schema.DropForeignKey).F.Symbol, mf.To.Symbol})
			m.Changes = slices.DeleteFunc(m.Changes, func(c schema.Change) bool { return c == mc || c == tmp })
		}
		for _, fk := range ft.ForeignKeys {
			gone := slices.ContainsFunc(m.Changes, func(c schema.Change) bool { d, ok := c.(*schema.DropForeignKey); return ok && d.F.Symbol == fk.Symbol })
			if !gone && slices.ContainsFunc(fk.Columns, func(c *schema.Column) bool { return c.Name == col }) {
				k.Validate = append(k.Validate, fk.Symbol)
			}
		}
		if len(m.Changes) > 0 {
			out = append(out, m)
		}
		out = append(out, k)
	}
	return out
}

// splitContracts takes the contractPartition out of the changes, which Atlas cannot plan.
func splitContracts(changes []schema.Change) (rest []schema.Change, contracts []*contractPartition) {
	for _, c := range changes {
		if k, ok := c.(*contractPartition); ok {
			contracts = append(contracts, k)
			continue
		}
		rest = append(rest, c)
	}
	return rest, contracts
}

// contractStatements are the statements of the contracts, in the order that keeps every guarantee: the NOT NULL, then the keys validated,
// then the old keys dropped. Each runs alone: the file is outside a transaction (a lock taken by one is released before the next).
func contractStatements(contracts []*contractPartition) []*migrate.Change {
	var out []*migrate.Change
	add := func(table, comment, format string, args ...any) {
		out = append(out, &migrate.Change{Cmd: "ALTER TABLE " + pgx.Identifier{table}.Sanitize() + " " + fmt.Sprintf(format, args...), Comment: comment})
	}
	id := func(s string) string { return pgx.Identifier{s}.Sanitize() }
	for _, k := range contracts {
		nn := k.Table + "_" + k.Col + "_not_null" // the name PostgreSQL gives the NOT NULL of CREATE TABLE
		add(k.Table, fmt.Sprintf("require %q of %q: the constraint, with no scan", k.Col, k.Table), "ADD CONSTRAINT %s NOT NULL %s NOT VALID", id(nn), id(k.Col))
		add(k.Table, fmt.Sprintf("require %q of %q: the scan, with reads and writes going on", k.Col, k.Table), "VALIDATE CONSTRAINT %s", id(nn))
		for _, v := range k.Validate {
			add(k.Table, fmt.Sprintf("validate the key %q of %q", v, k.Table), "VALIDATE CONSTRAINT %s", id(v))
		}
	}
	for _, k := range contracts {
		for _, s := range k.Swaps {
			add(k.Table, fmt.Sprintf("drop the old key %q of %q", s[0], k.Table), "DROP CONSTRAINT %s", id(s[0]))
			add(k.Table, fmt.Sprintf("the new key %q of %q takes the name of the old one", s[1], k.Table), "RENAME CONSTRAINT %s TO %s", id(s[1]), id(s[2]))
		}
	}
	return out
}

// noTransaction says the statement cannot, or must not, run inside the transaction of its file: CONCURRENTLY is refused in one, and a
// lock of NOT VALID or VALIDATE would be held until the commit of every other statement.
func noTransaction(cmd string) bool {
	return strings.Contains(cmd, " CONCURRENTLY ") || strings.Contains(cmd, " NOT VALID") || strings.Contains(cmd, "VALIDATE CONSTRAINT")
}
