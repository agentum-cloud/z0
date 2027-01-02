// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Resource struct {
	Name string // "order"
	// Comment describes the resource in words: the description of its schema in OpenAPI and of its operations in the catalogue; "" for none.
	Comment string
	// Scopes are scope names the schema declares that no operation of it names ("notes:write"): a $request.scopes cell may test them and
	// the scope check knows them (ScopeNames).
	Scopes            []string
	ScopeDescriptions map[string]string `json:"-"` // literal text for extra scopes only
	Plural            string            // "orders", used for URL
	// Fields: Link caches what the fields give: change a linked resource's Fields by a new slice, never in place.
	Fields []Field
	// Uniques are the unique constraints over several fields: each is the names of one tuple, a field's or an edge's (the edge
	// "tag" is the field tag_id), of which at most one live record holds a given value; a tuple with a null member holds
	// nothing. A Unique field is a tuple of one and is not repeated here.
	Uniques []Unique
	// Plain are the plain indexes over several fields (z0.Fields): each is the names of one tuple, as in Uniques, in the order of the
	// index; it constrains nothing and opens no filter.
	Plain [][]string
	// Partials are core's own indexes that the schema DSL cannot say (a Where of its own, or every row, deleted ones too): no schema of an app
	// declares one (the unexported method partials of a core schema gives them), so no public name carries them. A unique one is a conflict
	// on its Columns (409 unique_conflict) for two records that both satisfy its Where and hold one value of every column.
	Partials []Index
	// Contains are the jsonb fields that get a GIN index for containment (JSONOps), core's own like Partials: the input of an approval
	// request and of a flow run, which an erase searches for the references to the record it removes.
	Contains []string
	// Inbound is the other end of the edges that name this resource, filled by Link; nothing else sets it.
	Inbound []Inbound
	// Judge is the rule of the resource, nil when it has none: a resource with no rule is closed. Peers is every resource of the app by name, for a rule that reads
	// another and for the check of a reference (filled by Link; a peer carries its own Inbound and this same map: a cycle, never print a linked resource).
	Judge JudgeFunc
	// Waits, when not nil, says of a request the Judge has refused whether it only waits for the approval of others: filled by the assembly
	// with the rule (the judge's), nil for a resource with no table.
	Waits WaitsFunc
	// Tells, when not nil, says which row refuses a step of a record as far as its reader is told, for the document of the record: filled by the
	// assembly with the rule (the judge's), nil for a resource with no table.
	Tells TellsFunc
	// Hides, when not nil, says the fields that some allow get row of the table in force leaves out of its `fields`, sorted, whatever the row's other
	// conditions and whatever the writer sees, and every field where no row reads the resource: the names an audit trigger keeps no value of (Tx.Announce). It reads through rd, in the transaction of
	// the write, and judges nothing; filled by the assembly with the rule (the judge's), nil for a resource with no table.
	Hides func(ctx context.Context, rd Reader) ([]string, error)
	// Redacts, when not nil, says the fields of one record an audit trigger keeps no value of whatever the rows say and whoever the writer is:
	// the resource of the setting overrides names `value` of a row stamped redacted (the `hide` row denies the row to a reader, it is no field
	// mask for the writer it spares), or whose key is declared so. Filled by the assembly; read by everyones for the new and the old image.
	Redacts func(Record) []string
	// Only maps a write operation or an action name of the resource to the one handler whose marked requests alone may make it (z0.Handler.Only,
	// filled by the assembly): the engine refuses any other request for it before the rule is asked. nil when no handler claims one. The
	// activate of a Digest resource is CoreOwner's: only the write its route makes (OpActivate, or a create judged as it) owns it.
	Only map[string]string
	// Confirms is the actions of Only whose owner declared them as confirming a fact it checked itself (z0.Handler.Confirms, filled by the
	// assembly): the engine admits such an action's write by its owner's own mark, with nobody behind it, before the rows (ruleScope). nil when none.
	Confirms map[string]bool
	// Owners are the plugins that declare the resource in their Schemas (z0.Plugin.Name; the app's type that replaces one keeps them), filled
	// by the assembly: none for the app's own resources, CoreOwner for core's. A sealed Secret of the resource opens, in the raw read of a Hook,
	// a Match or a Do, for their code alone (OpenedBy).
	Owners []string
	// HighImpact is the operations of the resource declared high impact besides its moves: only OpDelete in v0.4.0. It sets the
	// Effect of that row (Catalogue); nothing else reads it.
	HighImpact []Op
	// Hook is the hook of the resource, nil when it has none: the engine calls it on a create, an update and a patch.
	Hook Hook
	// PathDepth is K, the most steps a path walks along a self edge of this resource, asked with the context of the write (a setting
	// of the app); nil is DefaultPathDepth. A write that sets a self edge is refused as TooDeep when it would pass K.
	PathDepth func(context.Context) int
	// Fold is the fold the app gives with WithSearchFold: the text a search compares, written into the column of each field that declares
	// Search and applied to the typed text of a request (SearchFoldOf), and the function `fold` of its rules (FoldOf). nil is the default
	// of each.
	Fold  TextFold
	Peers map[string]Resource
	// Outbox lists the handlers that hold this resource (name and Match), so every write of it enqueues one row for each in its transaction
	// (set by EnableOutbox; Link keeps it). Without one the engine touches no outbox: an app with no handler has no
	// table and pays nothing.
	Outbox []OutboxHandler
	// Actions are the named steps of the Enum fields of the resource (see Move).
	Actions []Action
	// Queries are the read-only operations of the resource on one live record (core's evaluate of decision): each is a row of the catalogue.
	Reads  []ReadOp
	Review Review // optional comparison on a single masked version
	// SourceWarnings describes reads of a flow to the caller of a save or get.
	// It uses the masked version and never writes into the stored warnings.
	SourceWarnings func(context.Context, Reader, Request, Asks, Record) []any
	// Writers says the table keeps the distinct actors that wrote the record, or a Part child of it, in the column WritersField.
	Writers bool
	// Unstored says the resource has no table, no route, no OpenAPI path and so no /mcp reach: only a question (z0.Allowed) and the
	// permission tables (its vocabulary) see it. With no table in force it is closed, as any resource.
	Unstored bool
	// Immutable says a record of the resource is never changed once created: it may be deleted, but the catalogue has no update,
	// patch or restore row, so no route (a request answers 405), no OpenAPI path, no control and no /mcp reach for them, and the engine
	// refuses them as well for a Do and a Hook's Writer (see Changes). It declares no action and no Digest field. It is NoRestore too.
	Immutable bool
	// ReadOnly says the resource is a view that z0 never writes (core's outbox_message over z0_outbox): the catalogue has get, list and its
	// moves, and no row that creates, changes, deletes, restores or erases a record, so no route, no control and no /mcp reach for them, and the
	// engine refuses them for a Do and a Hook's Writer as well (see Changes). Its moves are served by a module's override, never by the engine,
	// which refuses a move of it like any change. It has no table (Tables), no Hook, no Writers, no File and no Digest field (check). Core's own
	// resources only: the unexported method readOnly of a core schema sets it, so no public name carries it.
	ReadOnly bool
	// Actor says the id of a record of the resource becomes a Principal's Actor or Via (a flow, a user, a key): z0 draws it, and a create
	// that names an id is refused (400 invalid_id) unless it is a Do's own write.
	Actor bool
	// NoRestore says a deleted record of the resource never comes back (z0.Schema's NoRestore, a revoked credential): the catalogue has no
	// restore row, so no route, scope, control or /mcp reach, and the engine refuses a restore of it for a Do, a Hook's Writer and a flow
	// step (see Changes). It is a mark, never a row: no permission table can give the restore back.
	// Law: Reference.deleted_stays_deleted
	NoRestore bool
	// Private says the resource has a table and no operation (z0.Schema's Private): its catalogue is empty, so no route, OpenAPI path,
	// scope, /mcp tool, /batch item, flow, approval or Ref pick reaches it; its name is refused in every read of a condition; the engine
	// writes none of its records for a Do, a Hook's Writer or a step (Handle), and the one write it makes is the delete of the private
	// children of a record a cascade deletes: one judgement, one statement (engine queueCascade). Its module writes its rows with its own
	// SQL. It is NoRestore too. A table of it may hold delete and erase rows that read the principal alone (decision checkTable).
	// Law: SetWrite.const_set_once
	Private bool

	vocab *vocab // set by Link: see Vocabulary
}

// String is the name: a linked Resource is a cycle (Peers and Inbound point back), so a %v would never end.
func (r Resource) String() string { return r.Name }

// Changes says a write of kind op may change a record of r once it is created. An Immutable resource is created and deleted, never
// changed: for it an update, a patch, a restore, an action (a patch) and the activate of a Digest field are no row of the catalogue (Catalogue)
// and no write of the engine (finish); New refuses a declaration that could not run (check). This is the one place of that rule.
// A NoRestore resource has no restore. A Private resource is deleted (by a cascade) and erased (by retention), and nothing else: it has
// no catalogue at all (Catalogue).
func (r Resource) Changes(op Op) bool {
	switch {
	case r.ReadOnly: // a view: get and list only; its moves are the catalogue's own rows (Catalogue), served by an override
		return op == OpGet || op == OpList
	case r.Private:
		return op == OpDelete || op == OpErase
	case op == OpRestore && r.NoRestore:
		return false
	}
	return !r.Immutable || op != OpUpdate && op != OpPatch && op != OpRestore
}

// Routed says r has routes: a resource that is neither Unstored nor Private. The builders of the routes, the OpenAPI document, the
// hypermedia, /batch, the approvals and the operations list read it.
func (r Resource) Routed() bool { return !r.Unstored && !r.Private }

// Unique is one unique tuple of a resource: Names are its members (see Resource.Uniques). Field limits it to the records where that
// field, a member name as in Names, is null (In empty) or holds one of In: a record outside holds no value and never clashes; "" is no
// limit besides the live one. Deferred says the tuple is checked at COMMIT, so a transaction may pass through a clash and end clean.
type Unique struct {
	Names    []string
	Field    string
	In       []string
	Deferred bool
}

// Inbound is a Ref field of another resource that names this one: the record of From, in its field Field, holds this record's id.
// Name is the name of the link back (the Inverse of the field, else the plural of From); Plural is that plural. Cascade says a delete of
// this record deletes the live records of From that name it (Field.Cascade).
type Inbound struct {
	Name, From, Plural, Field string
	Cascade                   bool
}

// reserved are the names of links every record has.
var reserved = []string{"self", "collection"}

// Link returns rs with the Inbound of each resource filled from the Ref fields of all of them. It leaves rs alone, and may be
// called again on its own result. A Ref field whose target is not in rs is skipped: ValidateAll names it.
func Link(rs []Resource) []Resource {
	out := make([]Resource, len(rs))
	at := map[string]int{}
	peers := make(map[string]Resource, len(rs))
	for i, r := range rs {
		r.Inbound, r.Peers = nil, nil
		r.vocab = &vocab{r.Fields, r.buildVocabulary()}
		out[i], at[r.Name] = r, i
	}
	for _, r := range rs {
		for _, f := range r.Fields {
			if i, ok := at[f.Target]; ok && f.Type == Ref {
				out[i].Inbound = append(out[i].Inbound, Inbound{cmpOr(f.Inverse, r.Plural), r.Name, r.Plural, f.Name, f.Cascade})
			}
		}
	}
	// Each peer is the finished resource: its Inbound filled and its Peers this same map, so no reader copies Peers back.
	for i := range out {
		out[i].Peers = peers
		peers[out[i].Name] = out[i]
	}
	return out
}

// OutboxHandler is a handler as the outbox knows it: its name, the resources it is for (every resource when none) and its Match,
// nil for none: the handler then gets a row, with no tags, for every write of its resources. A Match gets the request of the write
// and says its tags; none, and the write leaves no row for this handler. Its context carries the Reader of the write's transaction
// (ReaderFrom), read-only and valid until the Match returns.
type OutboxHandler struct {
	Engine    bool // internal delivery also checks the waits for a write
	Name      string
	Resources []string
	Match     func(context.Context, Request) []string
}

// EnableOutbox returns rs, linked, with the outbox on for the resources the handlers are registered for: the Outbox of a
// resource lists the handlers that hold it, in the order of hs, so a write leaves one row for each. A name that
// is no resource is an error, and so is a Private one: no handler holds a Private resource, and a handler with no Resources holds every other
// (its module's raw writes and its parents' cascade leave no row: OutboxRows.rows_of_commit). It leaves rs alone.
// Law: OutboxRows.rows_of_commit
func EnableOutbox(rs []Resource, hs []OutboxHandler) ([]Resource, error) {
	out := slices.Clone(rs)
	for _, h := range hs {
		for _, n := range h.Resources {
			i := slices.IndexFunc(out, func(r Resource) bool { return r.Name == n })
			if i < 0 {
				return nil, fmt.Errorf("Plugin.Handler names %q, which is no resource of the app", n)
			}
			if out[i].Private {
				return nil, fmt.Errorf("Plugin.Handler names %q, which is Private: no write of it leaves an outbox row", n)
			}
		}
	}
	for i := range out {
		out[i].Outbox = nil
		if out[i].Private {
			continue
		}
		for _, h := range hs {
			if len(h.Resources) == 0 || slices.Contains(h.Resources, out[i].Name) {
				out[i].Outbox = append(out[i].Outbox, h)
			}
		}
	}
	return Link(out), nil
}

// EdgeName is the name of the edge a Ref field is: the field without its _id, and the name of the link to the target.
func EdgeName(f Field) string { return strings.TrimSuffix(f.Name, "_id") }

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ident is the one rule for every name that reaches a URL, a spec or a SQL
// identifier; 40 bytes leave room under PostgreSQL's 63 for the suffixes z0 adds.
var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// opSuffixes are the suffixes of the filter operators a filtered field may take (in, not equal, is null, contains) and of the one z0 may
// add (prefix). A filtered field may not end in one, so an operator a field gains later (an _in with an Enum, a _null when it turns
// Optional, a _contains with Search, a _prefix) cannot turn a field that exists into a clash.
var opSuffixes = []string{"_in", "_ne", "_null", "_prefix", "_contains"}

// reservedQuery are the query names z0 may give to a list (a text search, a choice of fields) and does not implement yet. A filtered
// field may not take one, as it may not take the name of a parameter a list has.
var reservedQuery = []string{"q", "fields"}

// Problem is one fault of a declaration. Resource and Field say where (Field is "" for a fault of the resource), and Error is
// the whole text, which names both.
type Problem struct {
	Resource, Field string
	Msg             string
}

func (p *Problem) Error() string { return p.Msg }

// Problems returns the faults inside err, which Validate and ValidateAll return as an errors.Join of them, in order.
func Problems(err error) (ps []*Problem) {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, x := range j.Unwrap() {
			ps = append(ps, Problems(x)...)
		}
	} else if p, ok := errors.AsType[*Problem](err); ok {
		ps = append(ps, p)
	}
	return ps
}

func bad(resource, field, format string, args ...any) *Problem {
	return &Problem{Resource: resource, Field: field, Msg: fmt.Sprintf(format, args...)}
}

// Validate returns every problem found in r as an errors.Join of *Problem, or nil.
func (r Resource) Validate() error {
	ps := r.check()
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}

// ReservedPrefix starts the names z0 keeps for its own tables, settings and columns; a field may not start with it.
const ReservedPrefix = "z0_"

func (r Resource) check() (ps []*Problem) {
	if !ident.MatchString(r.Name) {
		ps = append(ps, bad(r.Name, "", "resource name %q must match %s", r.Name, ident))
	}
	if !ident.MatchString(r.Plural) {
		ps = append(ps, bad(r.Name, "", "resource %q: plural %q must match %s", r.Name, r.Plural, ident))
	}
	seen := map[string]bool{}
	for _, sf := range SystemFields { // added by z0
		seen[sf.Name] = true
	}
	var sound []Field // the fields with no problem
	for _, f := range r.Fields {
		n := len(ps)
		switch {
		case !ident.MatchString(f.Name):
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field name %q must match %s", r.Name, f.Name, ident))
		case strings.HasPrefix(f.Name, ReservedPrefix):
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is reserved: the prefix %s is kept for the tables, settings and columns of z0", r.Name, f.Name, ReservedPrefix))
		case seen[f.Name]:
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is duplicated or reserved", r.Name, f.Name))
		default:
			seen[f.Name] = true
			if _, ok := Types[f.Type]; !ok {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q has unknown type %d", r.Name, f.Name, f.Type))
			} else if err := f.validateRules(); err != nil {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q: %v", r.Name, f.Name, err))
			} else {
				if f.Type == Strings && !r.Unstored {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is a list of strings, which is for a route's Answer: a stored resource has none", r.Name, f.Name))
				}
				if f.Sort && (!ordered(f.Type) || f.Optional) {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q cannot be sorted: Sort needs an Int, Time, Date or Decimal field that is not Optional", r.Name, f.Name))
				}
				if f.Unique && Types[f.Type].Unindexed {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q cannot be Unique: a %s has no index", r.Name, f.Name, f.Type))
				}
				if f.indexedLong() {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is a String with Filter, Sort or Unique, so it needs MaxLen(%d) or less: an index entry holds 2,704 bytes and a character takes up to 4", r.Name, f.Name, MaxIndexed))
				}
				for _, suffix := range opSuffixes {
					if f.Filter && strings.HasSuffix(f.Name, suffix) {
						ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q cannot be filtered: names ending in %s are kept for filter operators", r.Name, f.Name, suffix))
						break
					}
				}
			}
		}
		if len(ps) == n {
			sound = append(sound, f)
		}
	}
	for _, f := range r.Fields {
		if f.HookSet && r.Hook == nil && !f.Optional && f.Default == nil { // a module's Hook is attached after the schemas are checked: only a field the create must fill needs one here
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is HookSet and required but the resource has no Hook to give it a value", r.Name, f.Name))
		}
	}
	digests, titles, prevs, untils := 0, 0, 0, 0
	for _, f := range r.Fields {
		if f.Title {
			if titles++; titles > 1 {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is a second Title: a resource has at most one field that names its records", r.Name, f.Name))
			}
		}
		if f.Digest {
			digests++
			if digests > 1 {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is a second Digest: a resource has at most one", r.Name, f.Name))
			}
		}
		if d, ok := r.Member(f.Hint); f.Hint != "" && (!ok || !d.Digest) {
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is the hint of %q, which is no Digest field of the resource", r.Name, f.Name, f.Hint))
		}
		for _, n := range []string{f.PreviousOf, f.UntilOf} {
			if d, ok := r.Member(n); n != "" && (!ok || !d.Digest) {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is the previous digest or the window end of %q, which is no Digest field of the resource", r.Name, f.Name, n))
			}
		}
		if f.PreviousOf != "" {
			prevs++
		}
		if f.UntilOf != "" {
			untils++
		}
	}
	if prevs > 1 || untils > 1 || prevs != untils {
		ps = append(ps, bad(r.Name, "", "resource %q: a Digest field has no previous digest or both a PreviousOf field and an UntilOf field, one of each at most", r.Name))
	}
	for _, f := range r.searchFields() {
		if _, ok := r.Field(f.Name + FoldSuffix); ok {
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Search, so its folded text is the column %q: a field of that name is refused", r.Name, f.Name, f.Name+FoldSuffix))
		}
	}
	ps = append(ps, r.checkUniques()...)
	moves := r.checkActions()
	ps = append(ps, moves...)
	if len(moves) == 0 { // a bad move is told once: its catalogue row is not the scope's fault
		ps = append(ps, r.checkScopes()...)
	}
	if _, digest := r.DigestField(); r.Immutable && !r.ReadOnly && (len(r.Actions) > 0 || digest) { // the one write of either is a patch, which Changes refuses (a Private one: privateProblems)
		ps = append(ps, bad(r.Name, "", "resource %q is Immutable: a record of it is created and deleted, never changed, so it can declare no action and no Digest field (their one write is a patch)", r.Name))
	}
	if _, digest := r.DigestField(); r.ReadOnly && (r.Hook != nil || r.Writers || len(r.FileFields()) > 0 || digest) { // a view nothing writes: a Hook, the writers, a file and a key's value have no write to belong to
		ps = append(ps, bad(r.Name, "", "resource %q is ReadOnly: no write reaches it, so it can have no Hook, no Writers, no File field and no Digest field", r.Name))
	}
	// the filter parameters are made from sound fields only
	params := map[string]bool{}
	for _, lp := range ListParams {
		params[lp.Name] = true
	}
	for _, name := range reservedQuery {
		params[name] = true
	}
	for _, p := range FilterParams(Resource{Fields: sound}) {
		if params[p.Name] {
			ps = append(ps, bad(r.Name, p.Field, "resource %q: filter parameter %q is used twice or is reserved (rename a field)", r.Name, p.Name))
		}
		params[p.Name] = true
	}
	return ps
}

// MaxUniqueMembers is PostgreSQL's limit of columns of one index, 32.
const MaxUniqueMembers = 32

// checkUniques is the faults of the unique tuples and of the plain ones (Fields): an empty one, a name that is no field or edge, a
// name twice, a field that has no index, and too many members; and two different constraints that would make one index name (a field
// a_b with Unique() and the tuple (a, b)), which is refused because the second would silently go; a plain index whose name is another
// plain index's, built in or declared.
func (r Resource) checkUniques() (ps []*Problem) {
	tuples := func(kind, what string, ts [][]string) {
		for _, t := range ts {
			in := map[string]bool{}
			fault := func(format string, args ...any) {
				ps = append(ps, bad(r.Name, "", "resource %q: "+kind+"(%s): "+format, append([]any{r.Name, strings.Join(t, ", ")}, args...)...))
			}
			if len(t) == 0 {
				fault("%s needs at least one field or edge", what)
			}
			if len(t) > MaxUniqueMembers {
				fault("at most %d members", MaxUniqueMembers)
			}
			for _, n := range t {
				f, ok := r.Member(n)
				switch {
				case !ok:
					fault("%q is neither a field nor an edge of the resource", n)
				case in[f.Name]:
					fault("%q is named twice", n)
				case Types[f.Type].Unindexed && kind == "Unique":
					fault("%q cannot be unique: a %s has no index", n, f.Type)
				case Types[f.Type].Unindexed:
					fault("%q cannot be indexed: a %s has no index", n, f.Type)
				case f.Sealed():
					fault("%q is Secret, so sealed at rest with a fresh nonce on every write: no index can find its value (a value only compared is a Digest)", n)
				case f.Secret && kind == "Unique":
					fault("%q is Secret: a conflict would say its value is taken", n)
				}
				in[f.Name] = true
			}
		}
	}
	var unique [][]string
	for _, u := range r.Uniques {
		unique = append(unique, u.Names)
		ps = append(ps, r.checkPredicate(u)...)
	}
	tuples("Unique", "a unique constraint", unique)
	tuples("Fields", "an index", r.Plain)
	var names []string
	for _, u := range r.UniqueIndexes() {
		if slices.Contains(names, u.Name) {
			ps = append(ps, bad(r.Name, "", "resource %q: two unique constraints would both be the index %q (a field named like the others joined by _): rename a field", r.Name, u.Name))
		}
		names = append(names, u.Name)
	}
	names = nil
	for _, ix := range r.Table().Indexes {
		if ix.Unique {
			continue
		}
		if slices.Contains(names, ix.Name) {
			ps = append(ps, bad(r.Name, "", "resource %q: two indexes would both be %q (Fields twice, or the columns of an index z0 makes already): drop one", r.Name, ix.Name))
		}
		names = append(names, ix.Name)
	}
	return ps
}

// checkPredicate is the faults of the field a unique tuple is limited by: no such member, WhereNull on a field that is never null, and
// WhereIn on one with no Enum or with a value outside it.
func (r Resource) checkPredicate(u Unique) (ps []*Problem) {
	if u.Field == "" {
		return nil
	}
	fault := func(format string, args ...any) {
		ps = append(ps, bad(r.Name, "", "resource %q: Unique(%s): "+format, append([]any{r.Name, strings.Join(u.Names, ", ")}, args...)...))
	}
	f, ok := r.Member(u.Field)
	switch {
	case !ok:
		fault("%q is neither a field nor an edge of the resource", u.Field)
	case f.Sealed():
		fault("%q is Secret, so sealed at rest: no SQL of the schema may name its column (a value only compared is a Digest)", u.Field)
	case len(u.In) == 0 && !f.Optional:
		fault("WhereNull(%q): the field is required, so it is never null", u.Field)
	case len(u.In) > 0 && f.Enum == nil:
		fault("WhereIn(%q): the field has no Enum", u.Field)
	default:
		for _, v := range u.In {
			if !slices.Contains(f.Enum, v) {
				fault("WhereIn(%q): %q is not one of its Enum", u.Field, v)
			}
		}
	}
	return ps
}

// Member is the field that a name of a unique tuple stands for: the field of that name, or else the edge of that name, which is its
// field <name>_id, or the system column created_by (one record per author: an approval once per actor).
func (r Resource) Member(n string) (Field, bool) {
	if f, ok := r.Field(n); ok {
		return f, true
	}
	if n == "created_by" {
		return Field{Name: n, Type: String, Optional: true}, true
	}
	if f, ok := r.Field(n + "_id"); ok && f.Type == Ref {
		return f, true
	}
	return Field{}, false
}

// Field is the declared field with the column name n.
func (r Resource) Field(n string) (Field, bool) {
	i := slices.IndexFunc(r.Fields, func(f Field) bool { return f.Name == n })
	if i < 0 {
		return Field{}, false
	}
	return r.Fields[i], true
}

// ValidateAll checks every resource and that names and plurals are unique. It returns every problem as an errors.Join of *Problem, in
// the order of the declarations: a problem of one resource does not hide another's.
func ValidateAll(rs []Resource) error {
	var ps []*Problem
	names, plurals := map[string]bool{}, map[string]bool{}
	ok := make([]bool, len(rs))
	for i, r := range rs {
		own := r.check()
		ps = append(ps, own...)
		ok[i] = len(own) == 0
		if strings.HasPrefix(r.Plural, "z0_") {
			ps = append(ps, bad(r.Name, "", "resource %q: a plural may not start with z0_, which z0 keeps for its own tables", r.Name))
			ok[i] = false
		}
		if r.Plural == "batch" || r.Plural == "mcp" || r.Plural == "healthz" {
			ps = append(ps, bad(r.Name, "", "resource %q: the plural %q is a path of z0 itself (the batch of operations, the MCP endpoint, the liveness probe)", r.Name, r.Plural))
			ok[i] = false
		}
		if names[r.Name] || plurals[r.Plural] {
			ps = append(ps, bad(r.Name, "", "resource %q: name or plural %q already used", r.Name, r.Plural))
			ok[i] = false
		}
		names[r.Name], plurals[r.Plural] = true, true
	}
	ps = append(ps, edgeProblems(rs)...)
	ps = append(ps, schemaIDProblems(rs)...)
	var sound []Resource // a resource with a fault of its own has no sure Catalogue: its ids are checked once it is sound
	for i, r := range rs {
		if ok[i] {
			sound = append(sound, r)
		}
	}
	ps = append(ps, OperationIDProblems(sound, nil)...)
	ps = append(ps, unstoredProblems(rs)...)
	ps = append(ps, privateProblems(rs)...)
	taken := map[string]bool{} // tables and indexes share one namespace in PostgreSQL
	for _, r := range rs {
		taken[r.Plural] = true
	}
	for i, r := range rs {
		if !ok[i] { // the indexes come from sound fields only
			continue
		}
		for _, ix := range r.Table().Indexes {
			if taken[ix.Name] {
				ps = append(ps, bad(r.Name, "", "resource %q: the index %q has the name of a table or another index (rename a field)", r.Name, ix.Name))
			}
			taken[ix.Name] = true
		}
	}
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}

// unstoredProblems is one fault for each Unstored resource that needs a table or a route: the target of an edge, or one that declares
// an edge, a file, Writers, Public reads or moves. The fault names them all.
func unstoredProblems(rs []Resource) (ps []*Problem) {
	for _, u := range rs {
		if !u.Unstored {
			continue
		}
		var what []string
		for _, f := range u.Fields {
			switch f.Type {
			case Ref:
				what = append(what, "edge "+EdgeName(f))
			case File:
				what = append(what, "file "+f.Name)
			}
		}
		if u.Writers {
			what = append(what, "Writers")
		}
		for _, m := range u.Actions {
			what = append(what, "action "+m.Name)
		}
		for _, r := range rs {
			for _, f := range r.Fields {
				if f.Type == Ref && f.Target == u.Name {
					what = append(what, "the target of edge "+EdgeName(f)+" of "+r.Name)
				}
			}
		}
		if len(what) > 0 {
			ps = append(ps, bad(u.Name, "", "resource %q is Unstored (no table, no route), so it cannot have: %s", u.Name, strings.Join(what, ", ")))
		}
	}
	return ps
}

// privateProblems is one fault for each Private resource that declares what needs an operation or a write of the engine, or that a record
// could name: a Hook (its delete is judged once for every row, so nothing may see one row: FieldBlind.hook), an action, a scope name, a File
// or Digest field, Writers, a Part edge, HighImpact, Unstored, Immutable or ReadOnly; and one for each edge of any resource that targets a
// Private one (no record names a private child, and none sits below it: PrivateKid.unnamed, PrivateKid.leaf). The fault names them all. A
// Private resource may declare edges to the records it belongs to, restrict or Cascade(). A sealed Secret field is the assembly's to judge
// (it needs a plugin that owns the resource: z0's config.privateSecretFault).
// Law: SetWrite.privateKid_of_fieldBlind
func privateProblems(rs []Resource) (ps []*Problem) {
	for _, p := range rs {
		if !p.Private {
			continue
		}
		var what []string
		add := func(when bool, s string) {
			if when {
				what = append(what, s)
			}
		}
		add(p.Hook != nil, "a Hook")
		for _, m := range p.Actions {
			what = append(what, "action "+m.Name)
		}
		add(len(p.Scopes) > 0, "Scopes()")
		for _, f := range p.Fields {
			add(f.Type == File, "file "+f.Name)
			add(f.Digest, "Digest field "+f.Name)
			add(f.Part, "Part edge "+EdgeName(f))
		}
		add(p.Writers, "Writers")
		add(len(p.HighImpact) > 0, "HighImpact")
		add(p.Unstored, "Unstored")
		add(p.Immutable, "Immutable")
		add(p.ReadOnly, "ReadOnly")
		for _, r := range rs {
			for _, f := range r.Fields {
				add(f.Type == Ref && f.Target == p.Name, "the target of edge "+EdgeName(f)+" of "+r.Name)
			}
		}
		if len(what) > 0 {
			ps = append(ps, bad(p.Name, "", "resource %q is Private (no operation: its module writes it, its parents' cascade deletes it), so it cannot have: %s", p.Name, strings.Join(what, ", ")))
		}
	}
	return ps
}

// schemaIDProblems finds the resources whose OpenAPI schemas would overwrite another's: every resource owns n, n_replace, n_create and n_patch
// (a Digest resource also n_issued) in the one namespace of the document, with problem and z0_document, which are z0's own (the operationIds cannot clash: each starts
// with a verb, and list_ is the only one that holds a plural). A name that is taken is refused where it is declared.
func schemaIDProblems(rs []Resource) (ps []*Problem) {
	owner := map[string]string{"problem": "", "z0_document": ""} // "" is z0
	for _, r := range rs {
		ids := []string{r.Name, r.Name + "_replace", r.Name + "_create", r.Name + "_patch"}
		if _, digest := r.DigestField(); digest {
			ids = append(ids, r.Name+"_issued") // the answer that holds the value
		}
		for _, id := range ids {
			who, taken := owner[id]
			switch {
			case !taken:
				owner[id] = r.Name
			case who == "":
				ps = append(ps, bad(r.Name, "", "resource %q: the OpenAPI schema %q is one of z0's own (the problem details and the hypermedia document): name the type another way", r.Name, id))
			case who != r.Name: // the same name twice is told once, where the names are checked
				ps = append(ps, bad(r.Name, "", "resource %q: the OpenAPI schema %q is also a schema of resource %q (a name that ends in _replace, _create or _patch, or _issued beside a Digest field, collides with the schema of another): rename one", r.Name, id, who))
			}
		}
	}
	return ps
}

// edgeProblems finds what only the whole list shows about the Ref fields: a target that is no resource, and links that share a name
// on one record (the links back of two edges, an edge of the target, or a name every record has).
func edgeProblems(rs []Resource) (ps []*Problem) {
	names := map[string]bool{}
	frozen := map[string]bool{} // the Immutable resources
	for _, r := range rs {
		names[r.Name] = true
		frozen[r.Name] = !r.Changes(OpPatch)
	}
	used := map[string]map[string]string{} // by target: link name -> who has it
	take := func(target, link, who string) string {
		if used[target] == nil {
			used[target] = map[string]string{}
			for _, n := range reserved {
				used[target][n] = "every record"
			}
		}
		prev, taken := used[target][link]
		if !taken {
			used[target][link] = who
		}
		return prev
	}
	for _, r := range rs { // the edges of a record come first, so a link back that clashes with one is the one named
		for _, f := range r.Fields {
			if f.Type == Ref {
				take(r.Name, EdgeName(f), "the edge "+f.Name+" of the target")
			}
		}
	}
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Type != Ref {
				continue
			}
			edge := EdgeName(f)
			link := cmpOr(f.Inverse, r.Plural)
			switch {
			case !names[f.Target]:
				ps = append(ps, bad(r.Name, f.Name, "resource %q: edge %q: the target %q is not a declared resource", r.Name, edge, f.Target))
			case !ident.MatchString(link):
				ps = append(ps, bad(r.Name, f.Name, "resource %q: edge %q: the link back %q must match %s", r.Name, edge, link, ident))
			case f.Part && frozen[f.Target]: // a part's every write bumps its whole, which is a write of it
				ps = append(ps, bad(r.Name, f.Name, "resource %q: edge %q is a Part of %q, which is Immutable: a part's write bumps its whole, and a record of an Immutable resource is never changed", r.Name, edge, f.Target))
			default:
				if prev := take(f.Target, link, r.Name+" "+f.Name); prev != "" {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: edge %q: the link %q on %q is already taken by %s; give this edge another name with Ref", r.Name, edge, link, f.Target, prev))
				}
			}
		}
	}
	return ps
}
