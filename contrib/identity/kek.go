// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// The key encryption key of the module seals the second factors' secrets (the private table identity.mfa) until story P1b declares them a
// Secret field of core and deletes this file. The private signing keys are core's: private_enc is a Secret field, sealed by core with the app's
// key encryption key (z0.WithKeyEncryptionKey), and core's rewrap seals it again.

// WithKeyEncryptionKey is the 32-byte key that seals the TOTP secrets of the second factors at rest (AES-256-GCM). Without it a second factor
// cannot be set up (503 mfa_unavailable). Keep it out of the database and out of the backups of it (an environment variable, a file, a secret
// manager). It is not the app's key encryption key (z0.WithKeyEncryptionKey), which seals the private signing keys.
// To change it, give the old one to [WithPreviousKeyEncryptionKeys] and start the app: the start seals again what the old one sealed (docs/identity.md, "Changing the key encryption key").
func WithKeyEncryptionKey(key []byte) Option {
	return func(o *options) { o.kek = slices.Clone(key) }
}

// WithPreviousKeyEncryptionKeys are key encryption keys of 32 bytes that only open: what one of them sealed is still read, and everything
// new is sealed with the key of [WithKeyEncryptionKey], which they need. Drop them once the start has sealed everything again (the log line "identity: rewrap at the start" says how many rows it did).
func WithPreviousKeyEncryptionKeys(keys ...[]byte) Option {
	return func(o *options) {
		for _, k := range keys {
			o.previousKEKs = append(o.previousKEKs, slices.Clone(k))
		}
	}
}

func isKEK(k []byte) bool  { return len(k) == 32 }
func notKEK(k []byte) bool { return !isKEK(k) }

// errNoKEK is a seal or an open with no key encryption key of the module.
var errNoKEK = errors.New("identity: the module has no key encryption key (WithKeyEncryptionKey)")

// seal and open: AES-256-GCM, a random nonce for each row, and the user id and "totp" as additional data, so a sealed secret moved to another
// row does not open. The first byte is the version of the format. seal uses the current key encryption key; open tries it and then the
// previous ones (the authentication tag tells which one sealed, so a row names no key).
const sealV1 = 1

func (m *Module) seal(name, kind string, plain []byte) (string, error) {
	g, err := gcm(m.opt.kek)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize(), g.NonceSize()+1+len(plain)+g.Overhead())
	_, _ = rand.Read(nonce) // never fails (Go 1.24)
	out := append([]byte{sealV1}, nonce...)
	out = g.Seal(out, nonce, plain, []byte(name+"\x00"+kind))
	return base64.StdEncoding.EncodeToString(out), nil
}

func (m *Module) open(name, kind, sealed string) ([]byte, error) {
	g, err := gcm(m.opt.kek)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < 1+g.NonceSize()+g.Overhead() || raw[0] != sealV1 {
		return nil, errors.New("identity: a sealed secret is not sealed as this module seals it")
	}
	nonce, box, aad := raw[1:1+g.NonceSize()], raw[1+g.NonceSize():], []byte(name+"\x00"+kind)
	plain, err := g.Open(nil, nonce, box, aad)
	for i := 0; err != nil && i < len(m.opt.previousKEKs); i++ {
		if g, err = gcm(m.opt.previousKEKs[i]); err == nil {
			plain, err = g.Open(nil, nonce, box, aad)
		}
	}
	if err != nil {
		return nil, errors.New("identity: a sealed secret does not open with any key encryption key given (wrong key, or the row was moved)")
	}
	return plain, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errNoKEK
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// rewrapBatch is how many rows one transaction of rewrap reads and seals again.
const rewrapBatch = 100

// readMFA and writeMFA are the sealed rows of the second factors, every row of them (an unconfirmed factor too): read takes the user id the
// batch before ended at and answers the id and the sealed value; write replaces the value only where it is still the one that was read.
const (
	readMFA  = `SELECT user_id::text, sealed FROM identity.mfa WHERE user_id > $1::uuid ORDER BY user_id LIMIT $2`
	writeMFA = `UPDATE identity.mfa SET sealed = $3 WHERE user_id = $1::uuid AND sealed = $2`
)

type sealedRow struct{ ID, Sealed string }

// rewrap seals every second factor secret that one of the previous key encryption keys of the module ([WithPreviousKeyEncryptionKeys]) sealed
// again, under its current one ([WithKeyEncryptionKey]), in SERIALIZABLE batches; a row that the current key already opens is left alone. It
// returns how many rows it sealed again and the rows that open with no key given (another key, or a row copied from another place), which it
// does not touch. Nothing left to do is (0, none). The start of the app runs it when a previous key is given (a job: its writes are retried for
// startupBudget); run it only when every running module holds the current key: a module that has only an older key would go on sealing under
// it, and could not open what rewrap wrote. It is no public method: a TOTP secret is credential material.
func (m *Module) rewrap(ctx context.Context) (resealed int, unopened []string, err error) {
	if !isKEK(m.opt.kek) || slices.ContainsFunc(m.opt.previousKEKs, notKEK) {
		return 0, nil, errors.New("identity: a key encryption key is 32 bytes")
	}
	current := &Module{opt: options{kek: m.opt.kek}}
	var there bool
	if err := m.pool.QueryRow(ctx, `SELECT to_regclass('identity.mfa') IS NOT NULL`).Scan(&there); err != nil || !there {
		return 0, nil, err
	}
	for after, more := "00000000-0000-0000-0000-000000000000", true; more; {
		var rows []sealedRow
		var n int
		var bad []string
		err = m.serializableWithin(ctx, startupBudget, false, func(tx pgx.Tx) error {
			n, bad = 0, nil
			rs, err := tx.Query(ctx, readMFA, after, rewrapBatch)
			if err != nil {
				return err
			}
			if rows, err = pgx.CollectRows(rs, pgx.RowToStructByPos[sealedRow]); err != nil {
				return err
			}
			for _, r := range rows {
				if _, err := current.open(r.ID, "totp", r.Sealed); err == nil {
					continue
				}
				plain, err := m.open(r.ID, "totp", r.Sealed)
				if err != nil {
					bad = append(bad, "identity.mfa user "+r.ID)
					continue
				}
				sealed, err := m.seal(r.ID, "totp", plain)
				if err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, writeMFA, r.ID, r.Sealed, sealed)
				if err != nil {
					return err
				}
				n += int(tag.RowsAffected())
			}
			return nil
		})
		if err != nil {
			return resealed, unopened, fmt.Errorf("identity: rewrap: %w", err)
		}
		resealed, unopened = resealed+n, append(unopened, bad...)
		if more = len(rows) == rewrapBatch; more {
			after = rows[len(rows)-1].ID
		}
	}
	return resealed, unopened, nil
}
