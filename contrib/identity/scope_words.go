// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// scopeWords says the scopes of the provider itself in words. They reach nothing in the application (Page.Reaches).
var scopeWords = map[string]string{"openid": "know who you are", "email": "see your email address", "offline_access": "stay connected when you are away"}

// The order in which a page says what is asked: who the person is, what is read, tried and saved as a draft, and last what changes something.
const (
	rankWho = iota
	rankRead
	rankTry
	rankDraft
	rankStay
	rankChange
	rankForce
)

// scopeUse is what a scope of the application lets: a phrase about the records of resource, which is "" for the rules and the flows, for every application has
// those and their words name nothing of it.
type scopeUse struct {
	resource, phrase, description string
	rank                          int
}

// runBy are the resources that an application is run by, as a person calls them. A rule and its versions are one thing to them, and so are a flow and its versions.
var runBy = map[string]string{"decision": "rules", "decision_version": "rules", "flow": "flows", "flow_version": "flows"}

// Keep the issuer subset. An old grant can still name a scope no longer offered.
func scopeUses(defs map[string]platform.ScopeDefinition, supported []string, app string) map[string]scopeUse {
	uses := map[string]scopeUse{}
	for _, code := range supported {
		d, ok := defs[code]
		if !ok || d.Operation == "" && d.Description == "" {
			continue
		}
		if what, core := runBy[d.Resource]; core && d.Operation != "" {
			uses[code] = runUse(d.Operation, what, app)
			continue
		}
		u := scopeUse{resource: d.Resource, description: d.Description, rank: rankChange}
		if d.Operation != "" {
			u.phrase = operationLabel(d)
			if op := z0.Op(d.Operation); op == z0.OpList || op == z0.OpGet {
				u.rank = rankRead
			}
		}
		uses[code] = u
	}
	return uses
}

// runUse is what the operation name does to the rules or the flows of app. What is made of either counts for nothing until it is put in force, which is an
// operation of its own.
func runUse(name, what, app string) scopeUse {
	switch z0.Op(name) {
	case z0.OpGet, z0.OpList:
		return scopeUse{phrase: "read the " + what + " of " + app, rank: rankRead}
	case z0.OpCreate:
		return scopeUse{phrase: "write drafts of " + what + " for " + app, rank: rankDraft}
	case z0.OpDelete, z0.OpRestore, z0.OpErase, z0.OpUpdate:
		verb := map[z0.Op]string{z0.OpDelete: "delete", z0.OpRestore: "restore", z0.OpErase: "permanently delete", z0.OpUpdate: "replace"}
		return scopeUse{phrase: verb[z0.Op(name)] + " the " + what + " of " + app, rank: rankChange}
	case "requirements":
		return scopeUse{phrase: "check what flows need in " + app, rank: rankTry}
	case "evaluate", "preview":
		return scopeUse{phrase: "try the " + what + " of " + app, rank: rankTry}
	case "activate":
		decides := map[string]string{"rules": "who may do what in " + app, "flows": "what " + app + " does by itself"}
		return scopeUse{phrase: "put " + what + " in force, which decides " + decides[what], rank: rankForce}
	}
	return scopeUse{phrase: "change the " + what + " of " + app, rank: rankChange}
}

// draftsAlone says that scopes let a program save rules or flows and do nothing else to them: whatever it saves waits for somebody who puts it in force.
func (m *Identity) draftsAlone(scopes []string) string {
	var rules, flows bool
	for _, s := range scopes {
		use, known := m.uses[s]
		if !known || use.resource != "" {
			continue
		}
		if use.rank > rankDraft {
			return ""
		}
		if use.rank == rankDraft {
			switch s {
			case "flows:create", "flow_versions:create":
				flows = true
			case "decisions:create", "decision_versions:create":
				rules = true
			}
		}
	}
	switch {
	case rules && flows:
		return "a rule or a flow"
	case flows:
		return "a flow"
	case rules:
		return "a rule"
	}
	return ""
}

// The schema gives both names, including irregular plurals. Comments belong
// to documentation and can be entire sentences.
func operationLabel(d platform.ScopeDefinition) string {
	singular := spaced(d.Resource)
	switch z0.Op(d.Operation) {
	case z0.OpList:
		return "List " + spaced(d.Plural)
	case z0.OpGet:
		return "View " + singular
	case z0.OpCreate:
		return "Create " + singular
	case z0.OpUpdate:
		return "Replace " + singular
	case z0.OpPatch:
		return "Edit " + singular
	case z0.OpDelete:
		return "Delete " + singular
	case z0.OpRestore:
		return "Restore " + singular
	case z0.OpErase:
		return "Permanently delete " + singular
	}
	words := spaced(d.Operation)
	r, n := utf8.DecodeRuneInString(words)
	return string(unicode.ToUpper(r)) + words[n:] + " " + singular
}

func spaced(name string) string {
	parts := strings.Split(name, "_")
	for i, p := range parts {
		switch p {
		case "api", "mcp":
			parts[i] = strings.ToUpper(p)
		case "oauth":
			parts[i] = "OAuth"
		}
	}
	return strings.Join(parts, " ")
}

// visible uses one decision per owner for this viewer, including refusals.
func (m *Identity) visible(ctx context.Context, who z0.Principal, may map[string]bool, code string) scopeUse {
	if phrase, ok := scopeWords[code]; ok {
		u := scopeUse{phrase: phrase, rank: rankWho}
		if code == "offline_access" {
			u.rank = rankStay
		}
		return u
	}
	u, known := m.uses[code]
	if !known {
		return scopeUse{rank: rankChange}
	}
	if r := u.resource; r != "" {
		if _, asked := may[r]; !asked {
			may[r] = m.permits(ctx, z0.Request{Resource: r, Op: z0.OpList}, who, "the name of a resource")
		}
		if !may[r] {
			u.phrase, u.description = "", ""
		}
	}
	return u
}

func (m *Identity) describeScopes(ctx context.Context, who z0.Principal, yield func(string, string, string)) {
	may := map[string]bool{}
	codes := m.declaredScopes()
	slices.Sort(codes)
	for _, code := range slices.Compact(codes) {
		u := m.visible(ctx, who, may, code)
		yield(code, u.phrase, u.description)
	}
}

// Group only the framework's fixed explanations of rules and flows. Separate
// application codes even when their wording happens to be identical.
func (m *Identity) inWords(ctx context.Context, who z0.Principal, may map[string]bool, scopes []string) (says, names []string) {
	type line struct {
		phrase, exact string
		rank          int
	}
	var lines []line
	groups := map[string]int{}
	seen := map[string]bool{}
	for _, code := range scopes {
		if seen[code] {
			continue
		}
		seen[code] = true
		u := m.visible(ctx, who, may, code)
		phrase := cmp.Or(u.phrase, u.description, code)
		if u.description != "" && u.phrase != "" {
			phrase += " — " + u.description
		}
		if u.resource == "" && u.phrase != "" {
			if i, ok := groups[phrase]; ok {
				lines[i].exact += " " + code
				continue
			}
			groups[phrase] = len(lines)
		}
		lines = append(lines, line{phrase, code, u.rank})
	}
	slices.SortStableFunc(lines, func(a, b line) int { return cmp.Compare(a.rank, b.rank) })
	for _, l := range lines {
		says = append(says, l.phrase)
		names = append(names, l.exact)
	}
	return says, names
}
