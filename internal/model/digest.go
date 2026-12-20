// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"sync"
	"time"
)

// A Digest field (z0.String(name).Digest(prefix)) holds only the digest of a value that z0 generates: lowercase hex SHA-256 of the whole
// value, prefix and body (64 characters). The value is shown once, in the answer of the operation that generates it (a create by a person with
// no Via, or the activate of a pending record), through a Holder that the REST row of that operation (or a Do's write) puts in the context.

const (
	// DigestLen is the length of the stored digest: hex of 32 bytes.
	DigestLen = 64
	// MaxHint is the most characters of the value a hint field may show (a hint of 6 gives away 36 of the 256 bits).
	MaxHint = 16
	// DigestTTL is how long a pending record may be activated after its create.
	DigestTTL = 24 * time.Hour
	// DigestBodyBytes is the random bytes of a value; its text is 43 characters of base64url.
	DigestBodyBytes = 32
	// ActivateAction is the name of the core move that makes the value of a pending record.
	ActivateAction = "activate"
	// RegenerateAction is the name of the core move that makes a new value of an active record, keeping the old digest for a window.
	RegenerateAction = "regenerate"
	// CoreOwner is the owner of the Only entry {res, activate} of a Digest resource (Resource.Only): the write the activate's route makes,
	// marked by the engine on that record alone. No handler Name can be it (a Name is [a-z][a-z0-9_]*), and no Request.Handler ever is.
	CoreOwner = "z0:core"
)

// DigestPattern is the Pattern of a Digest the Hook sets (Field.HookDigest): lowercase hex of 32 bytes, as DigestHex makes it.
const DigestPattern = "[0-9a-f]{64}"

// DigestPrefix is what a prefix of a Digest field must match.
var DigestPrefix = regexp.MustCompile(`^[A-Za-z0-9_]{0,16}$`)

// DigestHex is the stored form of a value: lowercase hex SHA-256 of the whole text.
func DigestHex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// NewDigestValue draws a value for f: its prefix and 32 bytes of crypto/rand in base64url without padding.
func NewDigestValue(f Field) (string, error) {
	var b [DigestBodyBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("z0: the random source failed: %w", err)
	}
	return f.DigestPrefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// DigestField is the Digest field of r; a resource has at most one.
func (r Resource) DigestField() (Field, bool) {
	for _, f := range r.Fields {
		if f.Digest {
			return f, true
		}
	}
	return Field{}, false
}

// HintField is the field that holds the first characters of the value of the Digest field d, if the resource declares one.
func (r Resource) HintField(d Field) (Field, bool) {
	for _, f := range r.Fields {
		if f.Hint == d.Name {
			return f, true
		}
	}
	return Field{}, false
}

// PreviousField is the field that holds the digest the Digest field d had before its last regenerate, if the resource declares one; it has
// the Window setting.
func (r Resource) PreviousField(d Field) (Field, bool) {
	for _, f := range r.Fields {
		if f.PreviousOf == d.Name {
			return f, true
		}
	}
	return Field{}, false
}

// UntilField is the field that holds the instant after which the previous digest of d opens nothing, if the resource declares one.
func (r Resource) UntilField(d Field) (Field, bool) {
	for _, f := range r.Fields {
		if f.UntilOf == d.Name {
			return f, true
		}
	}
	return Field{}, false
}

// InWindow says a pending record can still be activated at the instant at: strictly before its created_at and DigestTTL. The column is
// NOT NULL and written as TimeText, so every stored record has a stamp that parses.
func InWindow(rec Record, at time.Time) bool {
	born, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(rec["created_at"]))
	return at.Before(born.Add(DigestTTL))
}

// Persons says the principal that acts is known, of kind person, and no other principal acts for it (no Via) and no module code (no
// Handler): the one rule of who is shown a value. Via holds the ids of the principals behind the write, whose kinds core does not know, so a
// person via anyone, a person included, is not shown (a positive check, never "has no agent"); a handler acting for a person is a service
// via a person in SecretDigest, not the person.
func (a Actor) Persons() bool {
	return !a.Anonymous && a.ID != "" && a.Kind == KindPerson && a.Via == "" && a.Handler == ""
}

// NoPrincipal says nobody acts: no id, no kind (a request that is not signed in).
func (a Actor) NoPrincipal() bool { return a.ID == "" && a.Kind == KindUnknown }

// Holder takes the values a request made and may show once. The REST row of a create (or an activate) of a resource with a Digest field
// puts one in the context; the engine takes it and strips it from the context it passes on, so no Hook, Writer or queue sees it.
type Holder struct {
	mu   sync.Mutex
	vals map[string]string
}

type holderKey struct{}

// WithHolder returns a context that carries h.
func WithHolder(ctx context.Context, h *Holder) context.Context {
	return context.WithValue(ctx, holderKey{}, h)
}

// HolderFrom is the holder ctx carries, nil for none.
func HolderFrom(ctx context.Context) *Holder {
	h, _ := ctx.Value(holderKey{}).(*Holder)
	return h
}

// WithoutHolder is ctx with no holder: what the engine hands to everything it calls.
func WithoutHolder(ctx context.Context) context.Context {
	if HolderFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, holderKey{}, (*Holder)(nil))
}

// Reset forgets the values of an attempt: every attempt of a retried write starts empty.
func (h *Holder) Reset() {
	h.mu.Lock()
	h.vals = nil
	h.mu.Unlock()
}

// Set keeps the value the attempt made for field.
func (h *Holder) Set(field, value string) {
	h.mu.Lock()
	if h.vals == nil {
		h.vals = map[string]string{}
	}
	h.vals[field] = value
	h.mu.Unlock()
}

// Values is a copy of what was kept, nil for none.
func (h *Holder) Values() map[string]string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.vals) == 0 {
		return nil
	}
	return maps.Clone(h.vals)
}
