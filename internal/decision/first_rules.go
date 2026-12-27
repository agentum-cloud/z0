// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The first tables of a module, at the first install, when an application that runs lists it, and of a resource it gains in a later version. A start
// puts in force the application's table of a resource, else that of the module that declares it; a table another module gives for it is a draft
// ([seedTable].foreign). On an application that runs that is so for a resource it serves for the first time; anything else a start finds changed in the
// program is a draft. A resource somebody closed on purpose looks, in the decisions, like one nobody ever served, so what is new is asked of [model.KnownTable].

// meeting is what a start finds of the resources it serves before it writes anything, and the first tables it then puts in force.
type meeting struct {
	install bool                // no decision was ever made: the first install, which puts in force each table of the program that is not foreign
	older   bool                // a decision and no known name: a release that kept none served this database last, and nothing is new in it
	missing []string            // the resources of the program that are not known, sorted
	open    map[string]bool     // the resources with a version in force before this start
	beside  map[string][]string // by module, those of its resources that are not known and have a decision, live or deleted, sorted
	opened  []openedTable
	added   []seedTable // the rows a module added to a table in force of a resource it does not declare
	owners  []string    // the set of owners this start declared
	emptied bool        // no decision is there and the owners were declared before: every one was removed, and nothing goes in force again for them
}

// openedTable is a first table this start put in force: its resource, the module that declares it, and whose table it is.
type openedTable struct{ resource, module, entry string }

// meet reads every known name and every decision, the deleted ones too and with no bound, in the transaction of the declaration and before its
// first write: a start whose reads another one made old is run again from them, or it would put back what an owner has just taken out. A read
// that fails is the start's failure and never an empty list, which would read as a first install or as an older one.
// Law: FirstRules.stale_read_reopens
func (j *Judge) meet(tx model.Tx) (meeting, error) {
	m := meeting{open: map[string]bool{}, beside: map[string][]string{}}
	names, err := tx.Known()
	if err != nil {
		return m, fmt.Errorf("policy: the table %s cannot be read, so this start cannot tell a resource that is new here from one that was closed (is the migration of this release applied?): %w", model.KnownTable.Name, err)
	}
	ds, err := tx.List(model.ResDecision, model.Query{IncludeDeleted: true, SortField: "created_at", SortType: model.Time, Limit: math.MaxInt32})
	if err != nil {
		return m, err
	}
	m.install, m.older = len(ds) == 0, len(ds) > 0 && len(names) == 0
	known := make(map[string]bool, len(names))
	for _, n := range names {
		known[n] = true
	}
	for _, r := range slices.Sorted(maps.Keys(j.cat.Resources)) {
		if !known[r] {
			m.missing = append(m.missing, r)
		}
	}
	for _, d := range ds {
		r := versionlife.Str(d, "resource")
		if model.IsLive(d) && versionlife.Str(d, "active_version_id") != "" {
			m.open[r] = true
		}
		if module := j.declares[r]; module != "" && !known[r] && !slices.Contains(m.beside[module], r) {
			m.beside[module] = append(m.beside[module], r)
		}
	}
	for _, rs := range m.beside {
		slices.Sort(rs)
	}
	return m, nil
}

// isNew says this start is the first of a release that keeps the names to serve resource, of a module: the name is not known, and no resource of
// the module that is not known either has a decision. Such a decision is the one trace a start of an older release leaves, so the module was
// served by one, and a resource of it with no decision may have been closed there.
// Law: FirstRules.first_rules_open
func (j *Judge) isNew(resource string) bool {
	module := j.declares[resource]
	return !j.met.install && !j.met.older && module != "" && slices.Contains(j.met.missing, resource) && len(j.met.beside[module]) == 0
}

// isFirst says t is a first table that this start of an application that runs puts in force: of a resource that is new here, and the application's own
// or that of the module that declares the resource.
// Law: FirstRules.own_only
func (j *Judge) isFirst(t seedTable) bool {
	return t.isTable() && !t.foreign && j.isNew(t.Resource)
}

// openNew puts in force the table of each resource that is new here: the application's own, or that of the module that declares the resource. A
// table another module gives for it stays a draft. A table that cannot be saved or put in force (it does not check, or it leaves a handler's Need
// unmet) ends the start: the name of the resource would be kept, and no later start would open it.
// Law: FirstRules.own_only
func (j *Judge) openNew(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	for _, t := range j.seed {
		if !j.isFirst(t) {
			continue
		}
		module := j.declares[t.Resource]
		if err := j.putInForce(ctx, tx, peers, t, by, seedReason+": the application serves the resource for the first time"); err != nil {
			return tableFault(fmt.Sprintf("the first table of %s, a resource of the module %q (the entry %q of the seed)", t.Resource, module, t.Name), err)
		}
		j.met.opened = append(j.met.opened, openedTable{t.Resource, module, t.Name})
		for i := range j.waiting { // a flow that was looked at before the tables no longer waits for this one
			j.waiting[i].tableless = slices.DeleteFunc(j.waiting[i].tableless, func(r string) bool { return r == t.Resource })
		}
	}
	return nil
}

// refusedWhole ends every refusal of a start that is made before its commit.
const refusedWhole = "the start is refused and nothing of it is written"

// SeedRefusal is the refusal of a table of the program that a start puts in force: the program is wrong (the table does not check, or it leaves a
// handler's Need unmet), and no error of the database.
type SeedRefusal struct{ error }

// Unwrap is the refusal of the write.
func (e *SeedRefusal) Unwrap() error { return e.error }

// tableFault is err of the save or the activation of a table of the seed, named by what: a [SeedRefusal] when the table was refused.
func tableFault(what string, err error) error {
	err = fmt.Errorf("policy: %s: %w", what, err)
	_, refused := errors.AsType[*engine.HookRefusal](err)
	if _, invalid := errors.AsType[*engine.Invalid](err); !refused && !invalid {
		return err
	}
	return &SeedRefusal{fmt.Errorf("%w; %s", err, refusedWhole)}
}

// Asks says a Need on resource is asked before the declaration commits: this start is the first to serve it and it had no table in force, or the
// start is a first install. It answers for the last [Judge.Declare].
func (j *Judge) Asks(resource string) bool {
	return j.met.install || slices.Contains(j.met.missing, resource) && !j.met.open[resource]
}

// emptiedText is what a start says of a database whose decisions were all removed ([meeting.emptied]).
const emptiedText = "every decision of this database was removed, and these owners were declared before, so no table goes in force again for them: restore the decisions from a backup, " +
	"or declare a set of owners that was never declared (Z0_OWNER, <app> init --owner OWNER), which installs the program again"

// ofCore says core has a first table of its own for resource (seeds/decisions.json).
func ofCore(resource string) bool {
	core, _ := parseSeed(seedTables) // it parses: every declaration of owners parses it too
	_, is := resourcesOf(core)[resource]
	return is
}

// Cure is what to do about a Need on resource when a plugin that does not declare it gives a table for it, which is a draft; "" when none does, or when a
// table of the program would go in force for it in no way at this start. It answers for the last [Judge.Declare] or [Judge.Foresee].
func (j *Judge) Cure(resource string) string {
	i := slices.IndexFunc(j.seed, func(t seedTable) bool { return t.foreign && t.isTable() && t.Resource == resource })
	if i < 0 || j.met.emptied {
		return ""
	}
	t := j.seed[i]
	if ofCore(resource) {
		if !j.Asks(resource) && len(j.met.owners) == 0 {
			return ""
		}
		return fmt.Sprintf("the table that the plugin %q gives for %s (its entry %q) is a draft, for %[2]s is a resource of core, which has its own: "+
			"if the row is in that entry, mark the entry \"extend\": true and leave it its inputs and rows alone, which go into core's table, or give %[2]s a whole table in z0.WithSeed", t.module, resource, t.Name)
	}
	if !j.met.install && !j.isNew(resource) {
		return ""
	}
	return fmt.Sprintf("the table of %s is given by the plugin %q (its entry %q), which does not declare the resource, so it is a draft: "+
		"give %[1]s a whole table that has the row, in z0.WithSeed or in the Seed of the plugin that declares it (an entry marked \"extend\" does not help, for its rows go into the draft)", resource, t.module, t.Name)
}

// Unmet is what the refusal of a start adds to the Needs it found unmet on resources ([Judge.Asks]): that nothing was written, and what to do,
// which differs with why no table of this start meets them. It never says to open what may have been closed on purpose; where the start cannot
// tell a module that ran here from one that is new, it gives the cure of both, the one that keeps things closed first.
func (j *Judge) Unmet(resources []string) error {
	const page = " (docs/operating.md, "
	out := []error{errors.New(refusedWhole)}
	say := func(format string, a ...any) {
		if err := fmt.Errorf(format, a...); !slices.ContainsFunc(out, func(e error) bool { return e.Error() == err.Error() }) {
			out = append(out, err)
		}
	}
	seeded := resourcesOf(j.seed)
	for _, r := range resources {
		foreign := j.Cure(r)
		module := j.declares[r]
		tables := strings.Join(j.met.beside[module], ", ")
		_, own := seeded[r]
		switch {
		case j.met.emptied:
			say("%s", emptiedText)
		case ofCore(r) && !own: // with owners that are new its table goes in force before this, and a Need it does not meet is refused there (putTables)
			say("%s is a resource of core, whose table goes in force with a set of owners: declare one that was never declared (Z0_OWNER, <app> init --owner OWNER)", r)
			if foreign != "" {
				say("%s", foreign)
			}
		case foreign != "":
			say("%s", foreign)
		case j.met.install:
			say("this is the first install, which puts in force the tables of z0.WithSeed and those a plugin gives for its own resources: give %s a table that has the row, in z0.WithSeed or in the Seed of the plugin that declares it", r)
		case module == "":
			say(`%s is a resource of no module, so its first table is a draft for an owner: deploy the resource before the handler that needs it (docs/deploy.md, "A handler needs a row")`, r)
		case j.met.older:
			say("an older release of z0 served this database last, so this start cannot tell what is new here from what was closed, and opens nothing. "+
				"If the module %[1]q ran here before, deploy this release with the version of it that ran, and its next version in a deploy after that: to leave it out would open what was closed of it. "+
				"If it never ran here, leave it out of this deploy and add it in the next"+page+`"Upgrades")`, module)
			if tables != "" {
				say("the module %q has permission tables here (%s): if it was tried under the older release and refused, read also"+page+`"A module that was tried under an older release")`, module, tables)
			}
		case tables != "":
			say("the module %q has permission tables here (%s) and no start of this release has served them: it was tried under an older release, or served while this one was rolled back. "+
				"What it has no table in force for may have been closed on purpose, so the start opens nothing of it"+page+`"A module that was tried under an older release")`, module, tables)
		default:
			say("%s, of the module %q, is new here, and this start puts its first table in force: give it one that has the row, in the Seed of the plugin or in z0.WithSeed", r, module)
		}
	}
	return errors.Join(out...)
}

// say logs what the start did: the owners it declared, what it opened, the rows a plugin added to a table in force that is not its own, and, of an older installation, that it opened nothing (that start keeps
// the names, so the next one is not one).
func (m meeting) say() {
	if len(m.owners) > 0 {
		slog.Info("policy: the owners are declared; the decision tables are managed by: " + strings.Join(m.owners, ", "))
	}
	for _, o := range m.opened {
		slog.Info("policy: a resource that is new to this application starts with its first table in force", "resource", o.resource, "module", o.module, "entry", o.entry)
	}
	for _, x := range m.added {
		slog.Info("policy: a plugin added rows to the table of a resource that it does not declare, and they are in force with it", "resource", x.Resource, "plugin", x.module, "entry", entryOf(x))
	}
	if m.older {
		slog.Info("policy: an older release of z0 served this database last: this start puts no first table in force and keeps the names of the resources it serves. " +
			"From the next start on, a module that is added begins with its own first tables in force; until then add none")
	}
	if m.emptied {
		slog.Warn("policy: " + emptiedText)
	}
}
