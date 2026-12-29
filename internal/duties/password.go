// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package duties

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/secure/precis"
)

// PostgreSQL logs role statements even on errors. Send only the SCRAM verifier.
func verifier(password string) (string, error) {
	if normalized, err := precis.OpaqueString.String(password); err == nil {
		password = normalized
	}
	var salt [16]byte
	rand.Read(salt[:])
	const rounds = 4096
	key, err := pbkdf2.Key(sha256.New, password, salt[:], rounds, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(label string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(label))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	encode := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", rounds, encode(salt[:]), encode(stored[:]), encode(mac("Server Key"))), nil
}

// RolePassword sets a new or existing login password without putting it in a statement.
func RolePassword(ctx context.Context, tx pgx.Tx, role, password string, create bool) error {
	secret, err := verifier(password)
	if err != nil {
		return err
	}
	sql := "ALTER ROLE " + ident(role)
	if create {
		sql = "CREATE ROLE " + ident(role) + " LOGIN"
	}
	_, err = tx.Exec(ctx, sql+" PASSWORD '"+secret+"'")
	return err
}
