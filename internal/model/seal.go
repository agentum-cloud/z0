// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// A Secret field is sealed at rest: its column holds the seal of the value, never the value. The seal is AES-256-GCM under
// the current key encryption key (KEK) of the app, a fresh random 96-bit nonce for each seal, and as additional data the address of the value:
// the resource, the field and the record id. The column holds the text base64(version, nonce, sealed box). The store seals in the write and
// opens in the read, inside core: the code that owns the resource (its Hook, its plugin's Match and Do, the app's for its own resources) sees
// the plain text, any other code's raw read leaves it out (OpenedBy, Unopened), and an answer never holds it (Hide). A Digest field (z0's, or one
// the Hook sets) and the previous digest of one are cut as a Secret is but not sealed: they are compared, never read back, and SQL looks them up.

// KEKLen is the length of a key encryption key: AES-256.
const KEKLen = 32

// sealV1 is the first byte of a seal: the version of its format.
const sealV1 = 1

// sealShape is the pattern of every stored seal (Seal): the base64 of sealV1 (A, then one of the 16 letters from Q to f, which begin with its last two
// bits), the nonce and the box, at least the 40 characters that an empty value has. The CHECK of a sealed column holds it (SealedCheck), so no plain text
// passes for a seal by accident: only a text that is itself such a base64 does. The database reads the ranges in the collation "C", whose order is that of
// ASCII, so they are the same letters in every database.
const sealShape = `^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$`

// SealedCheck is the CHECK of the column of the sealed field of r: NULL, or the shape of a seal. A migration that adds it over plain text fails, and PostgreSQL's
// refusal names the constraint and no value. A CHECK is compared by its name alone, so another shape needs another name.
func (r Resource) SealedCheck(field string) Check {
	return Check{indexName(r.Plural + "_" + field + "_sealed"), `(("` + field + `" COLLATE "C") ~ '` + sealShape + `'::text)`}
}

// ErrNoKEK is the refusal of a write that would seal a value when the app holds no key encryption key: the write stores nothing (fail closed).
// Law: Sealed.no_kek_fails_closed
var ErrNoKEK = errors.New("z0: a Secret value cannot be sealed: the app has no key encryption key (WithKeyEncryptionKey)")

// SealError is a stored value that opens under no key encryption key given, with the AAD of the address it is read at (another key, or a seal
// moved from another address): the operation fails. It names the address, never the value.
// Law: Sealed.moved_row_refused
type SealError struct{ Resource, Field, ID string }

func (e *SealError) Error() string {
	return fmt.Sprintf("z0: the Secret %s of the %s record %s does not open with any key encryption key given (another key, or a value moved from another record or field)", e.Field, e.Resource, e.ID)
}

// Keys are the key encryption keys of an app: Current seals and opens, each of Previous only opens (a rotation: the new key as previous
// everywhere, then as current with the old one previous, rewrap, then drop the old one). A nil *Keys is an app with none. They are an option of the app, never a setting, a row, a log
// line or an error text.
type Keys struct {
	current  cipher.AEAD
	previous []cipher.AEAD
}

// NewKeys checks the keys (each KEKLen bytes, current given) and makes their ciphers.
func NewKeys(current []byte, previous ...[]byte) (*Keys, error) {
	k := &Keys{}
	var err error
	if k.current, err = aead(current); err != nil {
		return nil, errors.New("the key encryption key is not 32 bytes")
	}
	for i, p := range previous {
		g, err := aead(p)
		if err != nil {
			return nil, fmt.Errorf("previous key encryption key %d is not 32 bytes", i+1)
		}
		k.previous = append(k.previous, g)
	}
	return k, nil
}

func aead(key []byte) (cipher.AEAD, error) {
	if len(key) != KEKLen {
		return nil, errors.New("not 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// AAD is the additional data of the seal at an address: the UTF-8 of resource NUL field NUL id. A name holds no NUL (ident) and the id is
// canonical (lower case, hyphenated), so two addresses never share one.
// Law: Sealed.enc_inj
func AAD(resource, field, id string) []byte {
	return []byte(resource + "\x00" + field + "\x00" + id)
}

// Seal is the stored form of the plain text at the address: the version byte, a fresh nonce and the sealed box under the current key, in base64.
// A nil k is ErrNoKEK.
func (k *Keys) Seal(resource, field, id string, plain []byte) (string, error) {
	if k == nil {
		return "", ErrNoKEK
	}
	g := k.current
	out := make([]byte, 1+g.NonceSize(), 1+g.NonceSize()+len(plain)+g.Overhead())
	out[0] = sealV1
	// crypto/rand.Read never fails (Go 1.24)
	_, _ = rand.Read(out[1:])
	out = g.Seal(out, out[1:], plain, AAD(resource, field, id)) // #nosec G407 -- the nonce out[1:] is fresh from crypto/rand.Read above
	return base64.StdEncoding.EncodeToString(out), nil
}

// Open is the plain text of the stored form at the address, opened with the current key and then each previous one, each with the address's
// AAD; current says the current key opened it. A value that opens under none is a *SealError.
func (k *Keys) Open(resource, field, id, stored string) (plain []byte, current bool, err error) {
	fail := &SealError{Resource: resource, Field: field, ID: id}
	if k == nil {
		return nil, false, fail
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	n := k.current.NonceSize()
	if err != nil || len(raw) < 1+n+k.current.Overhead() || raw[0] != sealV1 {
		return nil, false, fail
	}
	nonce, box, aad := raw[1:1+n], raw[1+n:], AAD(resource, field, id)
	for i, g := range append([]cipher.AEAD{k.current}, k.previous...) {
		if plain, err := g.Open(nil, nonce, box, aad); err == nil {
			return plain, i == 0, nil
		}
	}
	return nil, false, fail
}

// SealValue is the stored form of v, a Record value of a Secret field (a string, a json.Number, a bool, a JSON value), at the address: the
// seal of its JSON.
func (k *Keys) SealValue(resource, field, id string, v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return k.Seal(resource, field, id, b)
}

// OpenValue is the Record value the stored form at the address holds: the way back of SealValue.
func (k *Keys) OpenValue(resource, field, id, stored string) (any, error) {
	b, _, err := k.Open(resource, field, id, stored)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, &SealError{Resource: resource, Field: field, ID: id}
	}
	return v, nil
}

// Sealed says the field's column holds the seal of its value: a Secret field that is no Digest (z0's or the Hook's) and no previous digest of one
// (those are cut as a Secret is, stored as their digest, and looked up by SQL).
// Law: Sealed.dump_opens_nothing
func (f Field) Sealed() bool { return f.Secret && !f.Digest && !f.HookDigest && f.PreviousOf == "" }

// OpenedBy says the code of by reads the plain text of the sealed Secrets of r in a raw read (a Hook's or a Match's Reader, a Do's Tx.Get and
// Tx.List). by is the plugins that code is of (CodeFrom): the Owners of a Hook's resource (a Hook is its resource's), a handler's Name (a Match's,
// a Do of AsHandler), the plugin whose code started a Do of As, none for the app's own code. It opens r when it shares a plugin with r.Owners,
// or when both are none: the app reads its own. Core's resources are CoreOwner's, which a Hook of core's alone is of; core's checks read
// through the store.
func (r Resource) OpenedBy(by []string) bool {
	if len(r.Owners) == 0 {
		return len(by) == 0
	}
	return slices.ContainsFunc(by, func(o string) bool { return slices.Contains(r.Owners, o) })
}

type codeKey struct{}

const (
	// CoreOwner is the owner of the Only entry {res, activate} of a Digest resource (Resource.Only): the write the activate's route makes,
	// marked by the engine on that record alone. No handler Name can be it (a Name is [a-z][a-z0-9_]*), and no Request.Handler ever is.
	CoreOwner = "z0:core"
	// NoOwner is the code mark of core's own code that owns no resource, such as the verifier given to WithAuth: its raw reads open no sealed
	// value, the app's, a plugin's or core's. Core's own handlers (the flow driver, the retention pass) carry their own handler name, which no
	// resource lists as its owner, with the same effect.
	NoOwner = "z0:none"
)

// WithCode marks ctx as the context of the code of owner: a plugin's name, CoreOwner, NoOwner, or "" for the app's own code. It is
// its own key, not the actor's Handler (the request's $request.handler), so an authority that clears the mark of a request ([Unmarked], z0.As)
// leaves it. Only code of z0 calls it, at each point where it hands a context (or a Tx) to code: it sets the mark again there, whatever
// mark the context it derives from carried, and no public function takes it off.
// Law: Sealed.as_code_decides
func WithCode(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, codeKey{}, owner)
}

// CodeFrom is the code mark of ctx: the owner whose code runs under it, "" for the app's own code and for a context that was never marked.
func CodeFrom(ctx context.Context) string {
	s, _ := ctx.Value(codeKey{}).(string)
	return s
}

// Unopened is rec without the sealed Secret fields of r: what the raw read of code that does not own r gets (OpenedBy), as a get leaves them
// out. It returns rec itself when it holds none, else a copy.
// Law: Secret.outputs_independent_of_secrets
func Unopened(r Resource, rec Record) Record {
	var out Record
	for _, f := range r.Fields {
		if _, has := rec[f.Name]; f.Sealed() && has {
			if out == nil {
				out = maps.Clone(rec)
			}
			delete(out, f.Name)
		}
	}
	if out == nil {
		return rec
	}
	return out
}

// SealedFields are the fields of r whose columns hold seals.
func (r Resource) SealedFields() []Field {
	var out []Field
	for _, f := range r.Fields {
		if f.Sealed() {
			out = append(out, f)
		}
	}
	return out
}
