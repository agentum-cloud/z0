// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	_ "embed" // seed.json
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

// Scope is the word the shipped rows ([Seed]) test: a token that carries it may write a theme and the pointer to the one in force. A
// person and an agent hold it alike; the kind of the caller is recorded with each write (the outbox row, Via), and the same Hook judges both.
const Scope = "ui:theme"

// The limits of a stored theme: a group holds at most the keys of the closed set, and the whole value at most maxTokens bytes encoded.
const (
	maxTokens = 16 << 10
	maxGroup  = 50
	maxVia    = 255 // the characters of set_via
)

// UITheme is one saved theme: a name and the tokens it changes (see package theme: light, dark and shared). It is a resource like any other
// (REST, OpenAPI, hypermedia, MCP, events, the permission table), added to the list an application gives z0.New or z0.Run. A record never
// changes once created (a new version is a new record), and the one the pointer [UIAppearance] names cannot be deleted. The Hook is the one
// door: every token must match the closed grammar of package theme, the merge of the tokens over Base and the default z0 ships must pass the
// contrast floor, and what falls under WCAG AA is written to warnings, which a client never sets.
type UITheme struct {
	z0.Schema
	// Base is the theme the application sets in code: the stored theme is merged over it, then over the default of z0. Nil is the default alone.
	// Make the value with [NewTheme], which checks it; the Hook checks it again at each write and refuses the write while it is unfit.
	Base theme.Theme
	// Fonts are the font families the application hosts besides Inter and JetBrains Mono: a stack may name them. Each name passes
	// [theme.CheckFont].
	Fonts []string
}

// Fields lists the fields of a theme.
func (UITheme) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(80).Title().Comment("What the theme is called."),
		z0.JSON("tokens").Comment("The tokens the theme changes: an object with light, dark and shared, each a map from a token name to its value. A token not named takes the application's value, then z0's. A value is checked against a closed grammar and answered in its normal form."),
		z0.JSON("warnings").HookSet().Comment("The pairs of the merged theme under WCAG AA (mode, token, on, ratio). Kept by the module; a client never sets it."),
	}
}

// kinds are the values of a kind of caller as the pointer records it.
var kinds = []string{"person", "agent", "service", "unknown"}

// author is who writes the pointer: the kind of the caller (unknown when z0 does not know) and the agent behind it. The theme needs no such
// field: core records created_kind and created_via on every record.
func author(req z0.Request) (kind, via string) {
	via = req.Via
	if r := []rune(via); len(r) > maxVia { // the name of an agent may be longer than the field: keep its first characters, never refuse the write
		via = string(r[:maxVia])
	}
	if k := string(req.Kind); slices.Contains(kinds, k) {
		return k, via
	}
	return "unknown", via
}

// Immutable: a theme is never edited; a change is a new theme and the pointer moves to it.
func (UITheme) Immutable() bool { return true }

// UIAppearance is the pointer to the theme in force: at most one live record for the application. Move it with a PATCH (the rollback is a
// PATCH to an older theme), delete it to go back to the default of the application. The theme it names cannot be deleted (409 referenced).
type UIAppearance struct{ z0.Schema }

// Fields lists the one field of the pointer besides its edge: the slot, which is always the application's.
func (UIAppearance) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("slot").Values("app").HookSet().Unique().Immutable().Comment("The place the pointer is for: the application, always. Kept by the module; a second live pointer is the 409 of the unique slot."),
		z0.Enum("set_kind").Values(kinds...).HookSet().Filter().Comment("The kind of caller that last wrote the pointer: person, agent, service or unknown. Kept by the module; a client never sets it."),
		z0.String("set_via").MaxLen(maxVia).HookSet().Comment("The agent that last wrote the pointer for the caller, empty when none; the first 255 characters when its name is longer. Kept by the module; a client never sets it."),
	}
}

// Edges names the theme in force.
func (UIAppearance) Edges() []z0.Edge {
	return []z0.Edge{z0.To("theme", UITheme{})}
}

// Options is what an application gives z0.Run next to the schemas: it names the scope of [Seed] to the policy.
func Options() []z0.Option { return []z0.Option{z0.WithDecisionTables(nil, Scope)} }

// NewTheme is the UITheme an application lists in its schemas. base is the application's own tokens, written in code, and fonts the families
// it hosts besides Inter and JetBrains Mono (see [theme.CheckFont]). Both are checked here, by the grammar and the contrast floor a stored
// theme meets (the merge of base over z0's default), so a bad base or a bad family name is an error when the application is built; the value
// returned holds the base in its normal form. A UITheme made some other way is not checked here: its Hook refuses every write, naming the base,
// while the base is unfit.
func NewTheme(base theme.Theme, fonts ...string) (UITheme, error) {
	t := UITheme{Base: base, Fonts: slices.Clone(fonts)}
	clean, err := t.checkBase()
	if err != nil {
		return UITheme{}, err
	}
	t.Base = clean
	return t, nil
}

// checkBase checks the application's own tokens: each family name of Fonts, the grammar on Base, and the floor on the merge of Base over the
// default. It returns Base in its normal form, and the errors joined (each names the base).
func (t UITheme) checkBase() (theme.Theme, error) {
	var errs []error
	for _, f := range t.Fonts {
		if err := theme.CheckFont(f); err != nil {
			errs = append(errs, fmt.Errorf("ui: the base theme: Fonts: %w", err))
		}
	}
	clean, problems := theme.Check(t.Base, t.Fonts...)
	for _, p := range problems {
		errs = append(errs, fmt.Errorf("ui: the base theme %s: %s", p.Path, p.Reason))
	}
	if len(errs) == 0 {
		for _, f := range theme.Contrast(theme.Merge(theme.Theme{}, clean, theme.Default())) {
			if f.Level == theme.Refuse {
				errs = append(errs, fmt.Errorf("ui: the base theme: %s", describe(f)))
			}
		}
	}
	return clean, errors.Join(errs...)
}

//go:embed seed.json
var seed []byte

// Seed returns the first permission tables of the two resources, for z0.WithSeed: a signed-in caller reads them; a person and an agent
// that hold [Scope] create and delete a theme and write the pointer (the theme the pointer names cannot be deleted: 409); a create is
// denied (403) while 50 live themes exist, the application's row (an immutable theme is never edited, so a loop would fill the store). An application that gives no seed
// has both resources closed; one that wants other rows writes its own tables and does not give this one.
func Seed() []byte { return slices.Clone(seed) }

// Hook checks the tokens of a new theme and fills warnings. A delete is not judged here (the permission table does, and the edge keeps a
// theme in force).
func (t UITheme) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete {
			return nil
		}
		base, err := t.checkBase() // the application's own tokens come first: while they are unfit no theme is judged on them
		if err != nil {
			return err
		}
		stored, errs := readTokens(rec["tokens"])
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		clean, problems := theme.Check(stored, t.Fonts...)
		for _, p := range problems {
			errs = append(errs, problemError(p))
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		var warns []any
		for _, f := range theme.Contrast(theme.Merge(clean, base, theme.Default())) {
			if f.Level == theme.Refuse {
				errs = append(errs, z0.FieldError{Field: "/tokens", Code: "below_floor", Detail: describe(f)})
				continue
			}
			warns = append(warns, map[string]any{
				"mode": string(f.Mode), "token": f.Token, "on": f.On,
				"ratio": json.Number(ratio(f.Ratio)), "need": json.Number(ratio(f.Need())),
			})
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		if warns == nil {
			warns = []any{}
		}
		rec["tokens"], rec["warnings"] = encode(clean), warns
		return nil
	}
}

// Hook records who moved the pointer: the kind of the caller and the agent behind it, at each write (a delete is the permission table's).
func (UIAppearance) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete {
			return nil
		}
		rec["slot"] = "app" // the one place there is: the unique index makes the pointer one for the application
		rec["set_kind"], rec["set_via"] = author(req)
		return nil
	}
}

// readTokens turns the JSON value of the field into a Theme. It checks the shape only (an object of objects of strings, the groups the
// theme has, at most maxGroup keys in each, at most maxTokens bytes); the value of each token is the grammar's.
func readTokens(v any) (theme.Theme, []error) {
	whole, ok := v.(map[string]any)
	if !ok {
		return theme.Theme{}, []error{z0.FieldError{Field: "/tokens", Code: "invalid_tokens", Detail: "tokens is an object with the members light, dark and shared"}}
	}
	if b, err := json.Marshal(whole); err != nil || len(b) > maxTokens {
		return theme.Theme{}, []error{z0.FieldError{Field: "/tokens", Code: "too_large", Detail: "tokens is larger than " + strconv.Itoa(maxTokens) + " bytes"}}
	}
	var out theme.Theme
	var errs []error
	for _, g := range sortedKeys(whole) {
		dst := map[string]*theme.Tokens{"light": &out.Light, "dark": &out.Dark, "shared": &out.Shared}[g]
		if dst == nil {
			errs = append(errs, fieldError("invalid_tokens", "a theme has the groups light, dark and shared, not "+strconv.Quote(g), g))
			continue
		}
		group, ok := whole[g].(map[string]any)
		switch {
		case !ok:
			errs = append(errs, fieldError("invalid_tokens", "a group is an object of token names and values", g))
			continue
		case len(group) > maxGroup:
			errs = append(errs, fieldError("too_many_tokens", "a group holds at most "+strconv.Itoa(maxGroup)+" tokens", g))
			continue
		}
		*dst = theme.Tokens{}
		for _, k := range sortedKeys(group) {
			s, ok := group[k].(string)
			if !ok {
				errs = append(errs, fieldError("invalid_token", "a value is a string", g, k))
				continue
			}
			(*dst)[k] = s
		}
	}
	return out, errs
}

// fieldError is the refusal of the member of the tokens named by parts (`light`, `primary`), as a JSON Pointer of the record: the name of a
// token that is no member of the closed set is the client's, so each part is escaped (RFC 6901).
func fieldError(code, detail string, parts ...string) z0.FieldError {
	esc := strings.NewReplacer("~", "~0", "/", "~1")
	field := "/tokens"
	for _, p := range parts {
		field += "/" + esc.Replace(p)
	}
	return z0.FieldError{Field: field, Code: code, Detail: detail}
}

// problemError is the refusal of a token the grammar refused: p.Path is `/group/token`, and the token is the client's text.
func problemError(p theme.Problem) z0.FieldError {
	group := strings.SplitN(strings.TrimPrefix(p.Path, "/"), "/", 2)[0]
	return fieldError("invalid_token", p.Reason, group, p.Token)
}

// encode is the theme as the JSON value the field holds: only the groups that have a token.
func encode(t theme.Theme) map[string]any {
	out := map[string]any{}
	for g, tk := range map[string]theme.Tokens{"light": t.Light, "dark": t.Dark, "shared": t.Shared} {
		if len(tk) == 0 {
			continue
		}
		m := make(map[string]any, len(tk))
		for k, v := range tk {
			m[k] = v
		}
		out[g] = m
	}
	return out
}

func describe(f theme.Finding) string {
	return fmt.Sprintf("%s mode: %s on %s is %s:1, under the floor of %s:1", f.Mode, f.Token, f.On, ratio(f.Ratio), ratio(f.Need()))
}

func ratio(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) }

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
