// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// Kind is what kind of caller a principal is. The zero value is unknown: a principal that says nothing is never a person.
type Kind string

const (
	KindUnknown Kind = ""
	KindPerson  Kind = "person"
	KindAgent   Kind = "agent"
	KindService Kind = "service"
)

// rank orders the kinds: a person above an agent above a service above unknown and any other word, which rank alike (below any). A kind
// never rises.
func (k Kind) rank() int {
	switch k {
	case KindPerson:
		return 2
	case KindAgent:
		return 1
	case KindService:
		return 0
	}
	return -1
}

// NarrowKind is k, or ceiling when ceiling ranks lower: z0 only ever lowers a kind. A word that is not person, agent or service is
// unknown.
// Law: Kinds.kind_narrowing_only
func NarrowKind(k, ceiling Kind) Kind {
	if k.rank() < 0 || ceiling.rank() < 0 { // a ceiling that is no token's kind (a stray word) gives unknown, never k
		return KindUnknown
	}
	if ceiling.rank() < k.rank() {
		return ceiling
	}
	return k
}

// ParseKind is the one vocabulary of kinds for a module that reads one from text: "person", "agent" and "service" give their kinds and
// every other word is unknown. It never fails: an unrecognised word narrows to unknown and never widens.
func ParseKind(s string) Kind {
	return NarrowKind(Kind(s), KindPerson)
}
