// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
)

// scopeWords says the scopes of the provider itself in words.
var scopeWords = map[string]string{"openid": "know who you are", "email": "see your email address", "offline_access": "stay connected when you are away"}

// scopeUse is what a scope of the application lets: a phrase about the records of resource.
type scopeUse struct{ resource, phrase string }

// scopeUses are the scopes of the operations of schemas in words. A resource is called by its Comment, which is the title of its list in z0 UI, where that can
// be one, else by its plural.
func scopeUses(schemas []z0.Interface) (map[string]scopeUse, error) {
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
		if plural, _, of := strings.Cut(o.Scope, ":"); of && o.Resource != "" {
			uses[o.Scope] = scopeUse{o.Resource, scopePhrase(o.Name, "your "+cmp.Or(titleIn(comments[o.Resource]), spaced(plural)))}
		}
	}
	return uses, nil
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

// inWords says to who what scopes let, each thing once with its scopes behind it: "read your invoices (invoices:list invoices:read)". A scope that nothing explains
// stays as it is, and so does one of a resource that who may not list: they are told no name that the application would not show them.
// may keeps the answer for each resource, so that a page that says many lists asks once: a new map for each page.
func (m *Identity) inWords(ctx context.Context, who z0.Principal, may map[string]bool, scopes []string) []string {
	names := map[string][]string{} // the scopes of each phrase
	var said []string              // the phrases, in the order of the scopes
	for _, s := range scopes {
		phrase, known := scopeWords[s]
		if use, ours := m.uses[s]; !known && ours {
			if _, asked := may[use.resource]; !asked {
				may[use.resource] = m.permits(ctx, z0.Request{Resource: use.resource, Op: z0.OpList}, who, "the name of a resource")
			}
			phrase, known = use.phrase, may[use.resource]
		}
		if !known {
			said = append(said, s)
			continue
		}
		if names[phrase] = append(names[phrase], s); len(names[phrase]) == 1 {
			said = append(said, phrase)
		}
	}
	for i, phrase := range said {
		if of := names[phrase]; of != nil { // (a scope holds no space, so none is a phrase)
			said[i] = phrase + " (" + strings.Join(of, " ") + ")"
		}
	}
	return said
}
