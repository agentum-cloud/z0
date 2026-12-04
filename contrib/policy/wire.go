// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// seedFile is where the app's first policy is read from at start, relative to the working directory of the app.
const seedFile = "policy/seed.json"

// engine is the policy of one app: its population, its cache of compiled versions, and the seed it reads at start. Two apps of one process
// have two engines, so no app counts another's people.
type engine struct {
	mu    sync.Mutex
	pop   Population
	seed  string
	cache Cache
	seen  struct { // the head row the compiled version in force was last read for: id/row version
		key  string
		comp *Compiled
	}
}

// Option changes what [Options] wires.
type Option func(*engine)

// WithPopulation gives the app the function that lists the principals present: the lock-out test of an activation and of the seed counts
// them. It is called at every activation and never cached; one that reads through z0.ReaderFrom(ctx) reads in the transaction of the request.
// With none given, an error, an empty list or a list nobody in it can change from, nothing is activated and the seed is refused (fail closed).
func WithPopulation(f Population) Option { return func(e *engine) { e.pop = f } }

// WithSeedFile names the file the first policy is read from at start (default policy/seed.json), used only while the head and the trail are empty.
func WithSeedFile(path string) Option { return func(e *engine) { e.seed = path } }

func (e *engine) population() Population {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pop
}

// Options is the wiring of the engine into an app, for z0.New and z0.Run: `z0.Run(schemas, policy.Options(policy.WithPopulation(f))...)`.
// The active version rules every resource its tables name, over the resource's own Policy(); the head is read in the transaction of each
// request, and the seed and `policy force-activate` are server calls. Experimental.
func Options(opts ...Option) []z0.Option { return newEngine(opts...).options() }

func newEngine(opts ...Option) *engine {
	e := &engine{seed: seedFile}
	for _, o := range opts {
		o(e)
	}
	return e
}

func (e *engine) options() []z0.Option {
	return []z0.Option{z0.WithRules(e.rules), z0.WithMiddleware(e.carry), z0.WithStartup(e.startAndCheck), z0.WithForceActivate(e.force), z0.WithHighImpact(e.highImpact)}
}

// highImpact is what the Hook of the settings module asks (z0.HighImpactIn): under this engine the keys of the document in force are the high-impact
// ones. Nothing in force reads as high impact (everything is closed then, and a doubt must not apply a change); a resource the engine does not judge says nothing.
func (e *engine) highImpact(_ context.Context, rd z0.Reader, resource, key string) (high, governed bool, err error) {
	if _, ok := judged(resource); !ok {
		return false, false, nil
	}
	_, comp, err := e.inForce(rd)
	if err != nil {
		return false, true, err
	}
	if comp == nil {
		return true, true, nil
	}
	base, _, _ := strings.Cut(key, "@")
	return slices.Contains(comp.HighImpact, base), true, nil
}

// carry puts the engine in the context of every request, for the Hooks (see engineKey).
func (e *engine) carry(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(withEngine(r.Context(), e)))
	})
}

// rules is the Rule of a resource: the four of the module are judged by the meta rows of the version in force, never by a table; every other is
// judged by the compiled version in force. While none is in force, or the head names what cannot be read, every resource is closed, whatever its
// own Go Policy() says (the way in is the seed or `policy force-activate`); once one is in force a resource no table of it names is closed too.
// The Go Policy() of a resource rules only in an app that does not wire the engine.
func (e *engine) rules(resource string) z0.Rule {
	if _, ours := plurals[resource]; ours {
		return rule
	}
	return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
		req.Resource = resource
		if _, isDecider := deciders[resource]; isDecider && z0.Governing(ctx) {
			if _, ok := judged(resource); !ok { // the Hook of that module asked: the engine does not judge its moves here, so the Hook keeps its own check
				return z0.Decision{}, z0.ErrUngoverned
			}
		}
		if !z0.Governing(ctx) { // a decision move of another module (the confirm of a setting) is judged by the meta rows and the deny rows of the tables, never allowed by a table
			if d, ok, err := e.decide(ctx, rd, resource, req); ok || err != nil {
				return d, err
			}
		}
		id, comp, err := e.inForce(rd)
		switch {
		case err != nil:
			return z0.Deny(), err
		case comp == nil:
			if !z0.Governing(ctx) {
				slog.InfoContext(ctx, "policy: refused: no version is in force, or the head cannot be read", "resource", resource, "op", req.Op, "move", req.Move, "version", id)
			}
			return z0.Deny(), nil
		case !comp.Governs(resource): // every resource is the engine's: no table means closed, never the Go Policy()
			if !z0.Governing(ctx) {
				slog.InfoContext(ctx, "policy: refused: no table of the version in force governs this resource", "resource", resource, "op", req.Op, "move", req.Move, "version", id, "reason", "ungoverned")
			}
			return z0.Deny(), nil
		case z0.Governing(ctx): // asked only whether the engine rules the resource: no decision, no log
			return z0.Deny(), nil
		}
		d, tr, err := comp.DecideWith(req, CredentialFrom(ctx))
		if len(tr.Audit) > 0 {
			slog.InfoContext(ctx, "policy: audit rows would deny", "resource", resource, "op", req.Op, "move", req.Move, "version", id, "rows", tr.Audit)
		}
		if req.Actor == "" && !req.Anonymous && len(tr.Allow) > 0 && len(tr.Deny) == 0 { // what the start check of an app with no sign-in found: the rows that let nobody in
			slog.InfoContext(ctx, "policy: a request with no user is let in", "resource", resource, "op", req.Op, "move", req.Move, "version", id, "allow", tr.Allow)
		}
		if len(tr.Allow) == 0 || len(tr.Deny) > 0 { // the answer is a refusal whatever the records: say which rows decided, never a value
			slog.InfoContext(ctx, "policy: refused", "resource", resource, "op", req.Op, "move", req.Move, "version", id, "allow", tr.Allow, "deny", tr.Deny)
		}
		return d, err
	}
}

// inForce reads the head in the transaction of the request and gives the compiled version it names. A nil Compiled is no version in force or a
// head that cannot be read (a version not in force, a document of a schema this code does not read): closed. Only an error of the database is
// an error. The version row (up to 256 KB of document) is read only when the head moved: the version in force changes only with a write of the
// head (an activation, the seed, force-activate, which bumps its version), so a head seen again with the same row version names the same
// compiled version. ponytail: a hand edit of the status of the version in force that leaves the head alone is seen at the next head write.
func (e *engine) inForce(rd z0.Reader) (id string, comp *Compiled, err error) {
	rows, err := rd.List("policy_head", 1)
	if err != nil || len(rows) == 0 {
		return "", nil, err
	}
	id = str(rows[0], "active_id")
	if id == "" {
		return "", nil, nil
	}
	key := id + "/" + fmt.Sprint(rows[0]["version"])
	e.mu.Lock()
	if e.seen.key == key {
		c := e.seen.comp
		e.mu.Unlock()
		return id, c, nil
	}
	e.mu.Unlock()
	v, ok, err := rd.Get("policy_version", id)
	if err != nil || !ok || v["status"] != StatusActive {
		return id, nil, err
	}
	comp, err = e.cache.Get(id, func() (*Compiled, error) {
		raw, err := json.Marshal(v["document"])
		if err != nil {
			return nil, err
		}
		doc, err := ParseDocument(raw)
		if err != nil || doc.Schema != 1 {
			return nil, errors.New("the document is not read")
		}
		runningMu.Lock()
		cat := running
		runningMu.Unlock()
		if cat == nil {
			return nil, errors.New("no catalogue")
		}
		return Compile(doc, cat, str(v, "catalogue_hash")), nil
	})
	if err != nil { // a document this code cannot read or no catalogue: closed, not a fault of the database
		slog.Warn("policy: the version in force cannot be compiled: every resource is closed", "version", id, "error", err.Error())
		return id, nil, nil
	}
	e.mu.Lock()
	e.seen.key, e.seen.comp = key, comp
	e.mu.Unlock()
	return id, comp, nil
}

// startAndCheck is the seed, then the refusal of an app whose settings resource would be read with no reveal row in force.
func (e *engine) startAndCheck(ctx context.Context, tx pgx.Tx) error {
	if err := e.start(ctx, tx); err != nil {
		return err
	}
	if !holds(runningCatalogue(), "setting") || testAllowFirstParty["setting"] {
		return nil
	}
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT v.document FROM policy_head h JOIN policy_versions v ON v.id = h.active_id`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // nothing in force: every resource is closed, the settings too
	}
	if err != nil {
		return err
	}
	if doc, err := ParseDocument(raw); err == nil && !hasReveal(doc.Tables) {
		return errors.New("policy: the app holds the settings resource and the version in force has no row that hides a redacted setting from a token without settings:reveal: add a deny row on setting with the cells `redacted eq true` and `scopes lacks settings:reveal` (as in contrib/policy/testdata/examples/settings-approval.json); the rows must hide the value themselves, and the own filter of the module stays in force besides")
	}
	return nil
}

// start is the seed: while the head and the trail are empty, the document of the seed file (when there is one) is put in force as the system.
// Anything already in force, or no file, leaves everything as it is and reads nothing.
func (e *engine) start(ctx context.Context, tx pgx.Tx) error {
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM policy_head WHERE active_id IS NOT NULL) OR EXISTS (SELECT 1 FROM policy_activations)`).Scan(&used); err != nil {
		return err
	}
	if used { // every start says who may change the policy now, read from the version in force (the admins change, the seed file does not)
		var active []byte
		if err := tx.QueryRow(ctx, `SELECT v.document FROM policy_head h JOIN policy_versions v ON v.id = h.active_id`).Scan(&active); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sayWho(active, "the policy in force")
		return nil
	}
	doc, err := os.ReadFile(e.seed)
	if errors.Is(err, os.ErrNotExist) {
		abs, _ := filepath.Abs(e.seed)
		slog.Warn("policy: the engine is wired and no version is in force: every resource is closed, even one with a Go Policy(); put a seed at "+abs+" and restart", "seed", abs)
		return nil
	}
	if err != nil {
		return err
	}
	if err := Seed(withEngine(ctx, e), tx, doc, "the first policy, from "+e.seed); err != nil {
		return fmt.Errorf("policy: the seed %s: %w", e.seed, err)
	}
	sayWho(doc, "the first policy is in force")
	return nil
}

// sayWho logs who may change the policy: the admins of the meta rows of the document, or every person when it names none. A document that cannot
// be read says nothing (the engine refuses it elsewhere).
func sayWho(doc []byte, what string) {
	d, err := ParseDocument(doc)
	switch {
	case err != nil:
	case d.Meta.Who == nil:
		slog.Warn("policy: " + what + "; the policy can be changed by: EVERY person who signs in (the meta rows name no admins)")
	default:
		slog.Info("policy: " + what + "; the policy can be changed by: " + strings.Join(d.Meta.Who, ", ") + "; add admins through a policy change approved by one of them")
	}
}

// force is `policy force-activate`: the break glass of the operator, outside the API. The head is moved to an existing checked or retired
// version, with no approval and no lock-out test (that is its use: the day nobody can decide), one trail row of kind break_glass, in the
// one SERIALIZABLE transaction the core gives; the version in force is retired. It reads and returns only ids and digests of documents.
func (e *engine) force(ctx context.Context, tx pgx.Tx, version, reason string) (z0.OperatorEntry, error) {
	var id, status, digest, document string
	err := tx.QueryRow(ctx, `SELECT id::text, status, digest, document::text FROM policy_versions WHERE deleted_at IS NULL AND (id::text = $1 OR number::text = $1) FOR UPDATE`, version).Scan(&id, &status, &digest, &document)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return z0.OperatorEntry{}, fmt.Errorf("no version %q (give its id or its number)", version)
	case err != nil:
		return z0.OperatorEntry{}, err
	case status != StatusChecked && status != StatusRetired:
		return z0.OperatorEntry{}, fmt.Errorf("version %q is %s: only a checked or a retired version can be put in force", version, status)
	}
	if err := checkDocument(document); err != nil { // no lock-out test (break glass), but never a document that closes everything at once
		return z0.OperatorEntry{}, fmt.Errorf("version %q cannot be put in force: %w", version, err)
	}
	var headID, from, fromDigest *string
	err = tx.QueryRow(ctx, `SELECT h.id::text, h.active_id::text, v.digest FROM policy_head h LEFT JOIN policy_versions v ON v.id = h.active_id WHERE h.deleted_at IS NULL FOR UPDATE OF h`).Scan(&headID, &from, &fromDigest)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return z0.OperatorEntry{}, err
	}
	if from != nil && *from == id {
		return z0.OperatorEntry{}, fmt.Errorf("version %q is already in force", version)
	}
	if from != nil {
		if _, err := tx.Exec(ctx, `UPDATE policy_versions SET status = 'retired' WHERE id = $1::uuid`, *from); err != nil {
			return z0.OperatorEntry{}, err
		}
	}
	if status == StatusRetired { // the edges of status: a retired version goes back to checked first
		if _, err := tx.Exec(ctx, `UPDATE policy_versions SET status = 'checked' WHERE id = $1::uuid`, id); err != nil {
			return z0.OperatorEntry{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE policy_versions SET status = 'active' WHERE id = $1::uuid`, id); err != nil {
		return z0.OperatorEntry{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, policy_version_id, from_version_id, actor_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), 'break_glass', $2, $1::uuid, $3::uuid, 'system')`, id, reason, from); err != nil {
		return z0.OperatorEntry{}, err
	}
	if headID != nil {
		_, err = tx.Exec(ctx, `UPDATE policy_head SET active_id = $1::uuid, previous_id = $2::uuid, version = version + 1 WHERE id = $3::uuid`, id, from, *headID)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1::uuid)`, id)
	}
	if err != nil {
		return z0.OperatorEntry{}, err
	}
	e2 := z0.OperatorEntry{Action: "policy.force_activate", Key: id, NewDigest: digest}
	if fromDigest != nil {
		e2.OldDigest = *fromDigest
	}
	return e2, nil
}

// checkDocument is the document of a version as the running catalogue reads it: it parses (schema 1) and passes Validate.
func checkDocument(document string) error {
	doc, err := ParseDocument([]byte(document))
	if err != nil {
		return err
	}
	runningMu.Lock()
	cat := running
	runningMu.Unlock()
	if cat == nil {
		return errors.New("no catalogue: build the schemas with policy.Schemas")
	}
	return doc.Validate(cat)
}
