// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// stamped are the fields of a version that the server writes: the publisher, what it may call and whether that is high impact. A body never
// sets them; the publish move writes them and renew writes the ones that hold the authority; nothing else changes them.
var stamped = []string{"published_by", "published_via", "published_kind", "published_token_kind", "published_scopes", "published_at", "published_request", "authority_expires_at", "allow_list", "connections", "scopes", "high_impact", "digest", "adopted_from_id", "adopted_from_authors"}

// connections is what the connections a version names are now: for each, in name order, its id and a hash of its adapter and its non-secret config (the
// secret is left out: rotating it is legitimate). A connection that is gone has the name alone.
func connections(ctx context.Context, p *plan) ([]any, error) {
	out := []any{}
	for _, name := range p.conns {
		rs, err := z0.ReaderFrom(ctx).List("flow_connection", 1, z0.Eq("name", name))
		if err != nil {
			return nil, err
		}
		if len(rs) == 0 {
			out = append(out, map[string]any{"name": name})
			continue
		}
		b, _ := json.Marshal(map[string]any{"adapter": rs[0]["adapter"], "config": rs[0]["config"]})
		sum := sha256.Sum256(b)
		out = append(out, map[string]any{"name": name, "id": str(rs[0], "id"), "hash": hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// connectionsChanged refuses a version whose connections are not what they were when it was published: another adapter, other config, a row deleted and
// made again under the name. A changed connection needs a new version (adopt, publish, activate); a new secret does not.
func connectionsChanged(ctx context.Context, p *plan, old map[string]any) error {
	now, err := connections(ctx, p)
	if err != nil {
		return err
	}
	was, _ := old["connections"].([]any)
	if was == nil {
		was = []any{}
	}
	if equal(was, now) {
		return nil
	}
	named := map[string]bool{}
	for _, l := range [][]any{was, now} {
		for _, x := range l {
			m, _ := x.(map[string]any)
			n := str(m, "name")
			if !named[n] && !equal(find(was, n), find(now, n)) {
				return z0.FieldError{Field: "/connections", Code: "catalogue_changed", Detail: "the connection " + n + " is not what it was when the version was published: a changed connection needs a new version (adopt, publish, activate)"}
			}
			named[n] = true
		}
	}
	return catalogueChanged()
}

func find(l []any, name string) any {
	for _, x := range l {
		if m, _ := x.(map[string]any); str(m, "name") == name {
			return m
		}
	}
	return nil
}

// Hook keeps the stamps out of every body, validates the definition, makes the digest, and runs the moves: publish and renew stamp the
// publisher from the principal of the request, activate confirms the digest and moves the head, adopt makes a version of the adopter's. Who
// may publish, activate, renew or adopt is the policy engine's to say; with no engine that judges flow_version they are refused.
func (FlowVersion) Hook() z0.Hook { return versionHook }

func serverField(at string) error {
	return z0.FieldError{Field: "/" + at, Code: "server_field", Detail: "set by the server, never by a body"}
}

func equal(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func governed(ctx context.Context, move string) error {
	if !z0.Governed(ctx, "flow_version") {
		return fmt.Errorf("not_governed: no policy engine judges flow_version, so %s is refused (install contrib/policy and put a table for it in force)", move)
	}
	return nil
}

func versionHook(ctx context.Context, req z0.Request, rec map[string]any) error {
	switch req.Op {
	case z0.OpDelete:
		if str(req.Old, "status") != StatusDraft {
			return errors.New("not_available: only a draft is deleted; retire a version instead")
		}
		return nil
	case z0.OpRestore:
		return nil
	}
	c, conf := current()
	if c == nil {
		return errors.New("flow: the app did not build its schemas with flow.Schemas, so a definition cannot be checked")
	}
	var errs []error
	for _, k := range stamped { // a body never sets a stamp: on a write to a record it leaves the stored value as it is
		if (req.Old == nil && rec[k] != nil) || (req.Old != nil && !equal(req.Old[k], rec[k])) {
			if (k == "adopted_from_id" || k == "adopted_from_authors") && req.Old == nil && adoptedFrom(req, rec) {
				continue
			}
			errs = append(errs, serverField(k))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if req.Op == z0.OpCreate {
		return versionCreate(ctx, c, rec)
	}
	if rec["confirm_digest"] != nil && req.Move != "activate" {
		return serverField("confirm_digest")
	}
	switch req.Move {
	case "publish":
		return publish(ctx, req, c, conf, rec)
	case "renew":
		return renew(ctx, req, c, conf, rec)
	case "activate":
		return activate(ctx, req, c, rec)
	case "adopt":
		return adopt(ctx, req, rec)
	case "retire":
		return retire(ctx, req)
	}
	return nil
}

// adoptedFrom says the create is the one an adopt move asks for, of the version the body names.
func adoptedFrom(req z0.Request, rec map[string]any) bool {
	o := req.Outer
	return o != nil && o.Resource == "flow_version" && o.Move == "adopt" && str(o.Old, "id") == str(rec, "adopted_from_id") && str(o.Old, "flow_id") == str(rec, "flow_id")
}

// definitionBytes is the stored definition as it is hashed and read.
func definitionBytes(rec map[string]any) ([]byte, error) { return json.Marshal(rec["definition"]) }

// validate runs the one validator against the catalogue now and the connections the store holds.
func validate(ctx context.Context, c *catalogue, rec map[string]any) (*plan, error) {
	b, err := definitionBytes(rec)
	if err != nil {
		return nil, z0.FieldError{Field: base, Code: faultSyntax, Detail: "not one JSON value"}
	}
	rd := z0.ReaderFrom(ctx)
	fs, p, err := check(b, c, func(name string) (bool, error) {
		rs, err := rd.List("flow_connection", 1, z0.Eq("name", name))
		return len(rs) > 0, err
	})
	if err != nil {
		return nil, err
	}
	if len(fs) > 0 {
		errs := make([]error, len(fs))
		for i, f := range fs {
			errs[i] = f
		}
		return nil, errors.Join(errs...)
	}
	return p, nil
}

func versionCreate(ctx context.Context, c *catalogue, rec map[string]any) error {
	if rec["confirm_digest"] != nil {
		return serverField("confirm_digest")
	}
	if _, err := validate(ctx, c, rec); err != nil {
		return err
	}
	b, _ := definitionBytes(rec)
	sum := sha256.Sum256(b)
	rec["digest"] = hex.EncodeToString(sum[:])
	return nil
}

// stamps are what the publisher's principal and the catalogue make of a plan: the allow-list, whether it is high impact, and the scopes of the
// principal that the targets need.
func stampsOf(p *plan, scopes []string) (allow []any, high bool, kept []any) {
	allow, kept = []any{}, []any{}
	var need []string
	for _, o := range p.ops {
		allow = append(allow, o.Resource+"."+o.Name)
		high = high || o.Effect == z0.EffectHighImpact
		if o.Scope != "" && z0.HoldsScope(scopes, o.Scope) && !slices.Contains(need, o.Scope) {
			need = append(need, o.Scope)
		}
	}
	slices.Sort(need)
	for _, s := range need {
		kept = append(kept, s)
	}
	return allow, high, kept
}

func principal(ctx context.Context) (z0.Principal, error) {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok {
		return p, errors.New("no_principal: a request with no principal does not publish, activate, renew or adopt")
	}
	return p, nil
}

func scopeList(ss []string) []any {
	out := make([]any, 0, len(ss))
	for _, s := range ss {
		out = append(out, s)
	}
	return out
}

func ttl(ctx context.Context, conf config) time.Duration {
	d := authorityTTL.Get(ctx)
	if d == authorityTTL.Default && conf.ttl > 0 {
		d = conf.ttl // no override of the setting: the option of the module is the default
	}
	return d
}

// stampAuthority writes what holds the publisher's authority: the token it came with, the request, and when it ends.
func stampAuthority(ctx context.Context, req z0.Request, conf config, rec map[string]any, p z0.Principal, scopes []any) {
	tk, _ := p.Claims["token_kind"].(string)
	rec["published_via"], rec["published_kind"], rec["published_token_kind"] = orNil(p.Via), string(p.Kind), orNil(tk)
	rec["published_scopes"] = scopeList(p.Scopes)
	rec["scopes"] = scopes
	rec["published_request"] = orNil(req.ID)
	rec["authority_expires_at"] = req.At.Add(ttl(ctx, conf)).UTC().Format(time.RFC3339Nano)
}

func publish(ctx context.Context, req z0.Request, c *catalogue, conf config, rec map[string]any) error {
	if err := governed(ctx, "publish"); err != nil {
		return err
	}
	pr, err := principal(ctx)
	if err != nil {
		return err
	}
	p, err := validate(ctx, c, rec)
	if err != nil {
		return err
	}
	allow, high, scopes := stampsOf(p, pr.Scopes)
	conns, err := connections(ctx, p)
	if err != nil {
		return err
	}
	rec["connections"] = conns
	rec["published_by"] = pr.Actor
	rec["published_at"] = req.At.UTC().Format(time.RFC3339Nano)
	rec["allow_list"], rec["high_impact"] = allow, high
	stampAuthority(ctx, req, conf, rec, pr, scopes)
	return nil
}

// changed says what the catalogue now makes of the stored definition is not what was stamped.
func changed(p *plan, old map[string]any) bool {
	allow, high, _ := stampsOf(p, nil)
	return !equal(allow, old["allow_list"]) || high != (old["high_impact"] == true)
}

// expired says the authority a version was published with has ended at the instant at.
func expired(old map[string]any, at time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, str(old, "authority_expires_at"))
	return err == nil && !at.Before(t)
}

// stale says the catalogue now makes of a stored version something other than what was stamped: other targets, another impact or other scopes
// from the scopes the publisher held.
func stale(p *plan, old map[string]any) bool {
	pub, _ := old["published_scopes"].([]any)
	held := make([]string, 0, len(pub))
	for _, s := range pub {
		held = append(held, fmt.Sprint(s))
	}
	_, _, scopes := stampsOf(p, held)
	return changed(p, old) || !equal(scopes, old["scopes"])
}

// within is the scopes of a stored list that the scopes held still hold.
func within(stored any, held []string) []any {
	out := []any{}
	list, _ := stored.([]any)
	for _, x := range list {
		if z0.HoldsScope(held, fmt.Sprint(x)) {
			out = append(out, x)
		}
	}
	return out
}

func catalogueChanged() error {
	return z0.FieldError{Field: base, Code: "catalogue_changed", Detail: "a control the version calls was removed or became high impact: publish a new version"}
}

func renew(ctx context.Context, req z0.Request, c *catalogue, conf config, rec map[string]any) error {
	if err := governed(ctx, "renew"); err != nil {
		return err
	}
	if str(req.Old, "status") != StatusActive {
		return errors.New("not_available: only an active version is renewed")
	}
	pr, err := principal(ctx)
	if err != nil {
		return err
	}
	if pr.Actor != str(req.Old, "published_by") {
		return errors.New("not_publisher: only who published the version renews it; to take it over, adopt it")
	}
	p, err := validate(ctx, c, rec)
	if err != nil {
		return err
	}
	if changed(p, req.Old) {
		return catalogueChanged()
	}
	if err := connectionsChanged(ctx, p, req.Old); err != nil {
		return err
	}
	// A renewal never widens: the scopes the publication holds are what they were within what the fresh token still holds, and the scopes a run may
	// use are what the allow-list needs of those, so a scope the publisher regained since never joins a flow that is already active (a wider flow is a
	// new version), and a later activation of the version still finds the scopes it recomputes.
	held := within(req.Old["published_scopes"], pr.Scopes)
	names := make([]string, len(held))
	for i, x := range held {
		names[i] = fmt.Sprint(x)
	}
	_, _, scopes := stampsOf(p, names)
	stampAuthority(ctx, req, conf, rec, pr, scopes)
	rec["published_scopes"] = held
	rec["renewal"] = map[string]string{"a": "b"}[str(req.Old, "renewal")]
	if rec["renewal"] == "" {
		rec["renewal"] = "a"
	}
	return nil
}

func activate(ctx context.Context, req z0.Request, c *catalogue, rec map[string]any) error {
	if err := governed(ctx, "activate"); err != nil {
		return err
	}
	if rec["confirm_digest"] != req.Old["digest"] || rec["confirm_digest"] == nil {
		return z0.FieldError{Field: "/confirm_digest", Code: "digest_mismatch", Detail: "the digest of the definition you read: " + str(req.Old, "digest")}
	}
	rec["confirm_digest"] = nil
	p, err := validate(ctx, c, rec)
	if err != nil {
		return err
	}
	if stale(p, req.Old) {
		return catalogueChanged()
	}
	if err := connectionsChanged(ctx, p, req.Old); err != nil {
		return err
	}
	if expired(req.Old, req.At) {
		return z0.FieldError{Field: "/authority_expires_at", Code: "authority_expired", Detail: "the publisher's authority ended: renew it, or adopt the version"}
	}
	flowID, id := str(req.Old, "flow_id"), str(req.Old, "id")
	f, ok, err := z0.ReaderFrom(ctx).Get("flow", flowID)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("not_available: the flow of this version is gone")
	}
	w := z0.WriterFrom(ctx)
	if prev := str(f, "active_version_id"); prev != "" && prev != id {
		if err := w.Patch("flow_version", prev, map[string]any{"status": StatusRetired}); err != nil {
			return err
		}
	}
	return w.Patch("flow", flowID, map[string]any{"active_version_id": id})
}

// retire frees the head when a client retires the version that holds it; the retire a later activation makes goes on with its own write of the head.
func retire(ctx context.Context, req z0.Request) error {
	if req.Outer != nil {
		return nil
	}
	flowID := str(req.Old, "flow_id")
	f, ok, err := z0.ReaderFrom(ctx).Get("flow", flowID)
	if err != nil || !ok || str(f, "active_version_id") != str(req.Old, "id") {
		return err
	}
	return z0.WriterFrom(ctx).Patch("flow", flowID, map[string]any{"active_version_id": nil})
}

// adopt is a move of the version taken: the engine judged it on that version (Old is the version, high_impact and all), so it is the version this
// request may take. It makes a draft of the same flow with the same definition and adopted_from set; its adopter publishes it with their own stamps.
// The only write to the version taken is the flip of adoption (core refuses a move that changes nothing).
func adopt(ctx context.Context, req z0.Request, rec map[string]any) error {
	if err := governed(ctx, "adopt"); err != nil {
		return err
	}
	if _, err := principal(ctx); err != nil {
		return err
	}
	if st := str(req.Old, "status"); st != StatusPublished && st != StatusActive {
		return errors.New("not_available: only a published or an active version is adopted")
	}
	rec["adoption"] = map[string]string{"a": "b"}[str(req.Old, "adoption")]
	if rec["adoption"] == "" {
		rec["adoption"] = "a"
	}
	_, err := z0.WriterFrom(ctx).Create("flow_version", map[string]any{"flow_id": req.Old["flow_id"], "definition": req.Old["definition"], "reason": "adopted from " + str(req.Old, "id"),
		"adopted_from_id": req.Old["id"], "adopted_from_authors": authorsOf(req)})
	return err
}

// authorsOf are every writer of the version an adopt takes, its moves included (publisher, activator, earlier adopters), as the core recorded them,
// and the list it carries itself when it is a copy, so the chain of adoptions keeps everyone. It fails closed: someone who approved the source cannot
// approve its copy. The field name and the {actor, via} shape are a contract with contrib/policy (flowWriters), which reads them; change both together. The copy's own writers are the adopter alone; the policy engine reads this
// list as well, so the activation of the copy is apart from the authors of its source too. Sorted and without repeats: the same each time.
func authorsOf(req z0.Request) []any {
	set := map[[2]string]bool{}
	for _, w := range req.Writers {
		set[[2]string{w.Actor, w.Via}] = true
	}
	old, _ := req.Old["adopted_from_authors"].([]any)
	for _, x := range old {
		m, _ := x.(map[string]any)
		set[[2]string{str(m, "actor"), str(m, "via")}] = true
	}
	keys := make([][2]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b [2]string) int { return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1]) })
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		m := map[string]any{"actor": k[0]}
		if k[1] != "" {
			m["via"] = k[1]
		}
		out = append(out, m)
	}
	return out
}
