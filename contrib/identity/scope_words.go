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
	resource, phrase string
	rank             int
}

// runBy are the resources that an application is run by, as a person calls them. A rule and its versions are one thing to them, and so are a flow and its versions.
var runBy = map[string]string{"decision": "rules", "decision_version": "rules", "flow": "flows", "flow_version": "flows"}

// scopeUses are the scopes of the operations of schemas in words. A resource is called by its Comment, which is the title of its list in z0 UI, where that can
// be one, else by its plural.
func scopeUses(schemas []z0.Interface, app string) (map[string]scopeUse, error) {
	ops, err := z0.Operations(schemas)
	if err != nil {
		return nil, err
	}
	comments := map[string]string{}
	for _, s := range schemas {
		if c, ok := s.(interface{ Comment() string }); ok {
			comments[z0.ResourceName(s)] = c.Comment()
		}
	}
	uses := map[string]scopeUse{}
	for _, o := range ops {
		plural, _, of := strings.Cut(o.Scope, ":")
		switch what, core := runBy[o.Resource]; {
		case !of || o.Resource == "":
		case core:
			uses[o.Scope] = runUse(o.Name, what, app)
		default:
			use := scopeUse{o.Resource, scopePhrase(o.Name, "your "+cmp.Or(titleIn(comments[o.Resource]), spaced(plural))), rankChange}
			if op := z0.Op(o.Name); op == z0.OpGet || op == z0.OpList {
				use.rank = rankRead
			}
			uses[o.Scope] = use
		}
	}
	return uses, nil
}

// runUse is what the operation name does to the rules or the flows of app. What is made of either counts for nothing until it is put in force, which is an
// operation of its own.
func runUse(name, what, app string) scopeUse {
	switch z0.Op(name) {
	case z0.OpGet, z0.OpList:
		return scopeUse{"", "read the " + what + " of " + app, rankRead}
	case z0.OpCreate:
		return scopeUse{"", "write drafts of " + what + " for " + app, rankDraft}
	case "requirements":
		return scopeUse{"", "check what flows need in " + app, rankTry}
	case "evaluate":
		return scopeUse{"", "try the " + what + " of " + app, rankTry}
	case "activate":
		decides := map[string]string{"rules": "who may do what in " + app, "flows": "what " + app + " does by itself"}
		return scopeUse{"", "put " + what + " in force, which decides " + decides[what], rankForce}
	}
	return scopeUse{"", scopePhrase(name, "the "+what+" of "+app), rankChange}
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

// scopePhrase is what the operation name does to records, "your invoices": an action of the application by its name, as the button of it says.
func scopePhrase(name, records string) string {
	switch z0.Op(name) {
	case z0.OpGet, z0.OpList:
		return "read " + records
	case z0.OpCreate:
		return "create " + records
	case z0.OpUpdate, z0.OpPatch:
		return "change " + records
	case z0.OpDelete:
		return "delete " + records
	case z0.OpRestore:
		return "bring back " + records + " that were deleted"
	case z0.OpErase:
		return "erase " + records + " for good"
	}
	words := spaced(name)
	r, n := utf8.DecodeRuneInString(words)
	return "use “" + string(unicode.ToUpper(r)) + words[n:] + "” on " + records
}

func spaced(name string) string { return strings.ReplaceAll(name, "_", " ") }

// maxTitle is the longest Comment that is taken for a title.
const maxTitle = 60

// titleless are the words that no title of a list begins with.
var titleless = map[string]bool{"a": true, "an": true, "the": true, "your": true}

// titleIn is the Comment of a resource as it stands behind "your" ("Invoices" is "invoices", "IT tickets" stays); "" for one that is no title of a list: a
// sentence, a long text, or one that begins with an article ("A memo of the team") or with "your".
func titleIn(comment string) string {
	comment = strings.TrimSpace(comment)
	first, _, _ := strings.Cut(comment, " ")
	if utf8.RuneCountInString(comment) > maxTitle || strings.HasSuffix(comment, ".") || titleless[strings.ToLower(first)] {
		return ""
	}
	r, n := utf8.DecodeRuneInString(comment)
	if next, _ := utf8.DecodeRuneInString(comment[n:]); n == 0 || unicode.IsUpper(next) {
		return comment
	}
	return string(unicode.ToLower(r)) + comment[n:]
}

// inWords says to who what scopes let, each thing once ("read your invoices"), what changes something last, and in names the exact scopes behind each ("invoices:list
// invoices:read"). A scope that nothing explains stays as it is, and so does one of a resource that who may not list: they are told no name that the application
// would not show them.
// may keeps the answer for each resource, so that a page that says many lists asks once: a new map for each page.
func (m *Identity) inWords(ctx context.Context, who z0.Principal, may map[string]bool, scopes []string) (says, names []string) {
	exact, rank := map[string][]string{}, map[string]int{} // of each thing that is said
	for _, s := range scopes {
		phrase, known := scopeWords[s]
		at := rankWho
		if s == "offline_access" {
			at = rankStay
		}
		if !known {
			use, ours := m.uses[s]
			if phrase, known, at = use.phrase, ours, use.rank; !ours {
				at = rankChange
			}
			if use.resource != "" {
				if _, asked := may[use.resource]; !asked {
					may[use.resource] = m.permits(ctx, z0.Request{Resource: use.resource, Op: z0.OpList}, who, "the name of a resource")
				}
				known = may[use.resource]
			}
		}
		if !known {
			phrase = s // (a scope holds no space, so it is no phrase)
		}
		if exact[phrase] = append(exact[phrase], s); len(exact[phrase]) == 1 {
			says, rank[phrase] = append(says, phrase), at
		}
	}
	slices.SortStableFunc(says, func(a, b string) int { return cmp.Compare(rank[a], rank[b]) })
	for _, phrase := range says {
		names = append(names, strings.Join(slices.Compact(exact[phrase]), " "))
	}
	return says, names
}
