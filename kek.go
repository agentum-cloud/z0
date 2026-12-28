// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// WithKeyEncryptionKey is the key encryption key (KEK) of the app: 32 bytes that seal every [FieldBuilder.Secret] value at rest (AES-256-GCM,
// a fresh nonce for each write, bound to the resource, the field and the record id, so a value copied to another record or field does not
// open there). previous are other keys of 32 bytes that only open: what one of them sealed is still read, and every write seals under
// current. Rotate the key by deploying the new one as a previous key on every instance (a rolling deploy needs it: an instance that lacks
// it cannot open what another sealed), then as current with the old one as previous, then running `<app> rewrap` ([App.Rewrap]) until it reports
// 0 values left, then dropping previous (docs/schema.md, "Secret").
//
// The KEK is an option of the app and nothing else: in development the app reads it from its environment (an .env file kept out of git), in
// production from the platform's secret manager. It is never a setting, a row, a log line or an error text, and z0 keeps no copy of it outside
// the process. An app needs one when it runs a resource that declares a Secret field (its own or a plugin's) or serves the settings resource
// ([Plugin].SettingsResource): the start refuses without it, naming the reason. New and Run refuse (exit 2) a key that is not 32 bytes and a
// second WithKeyEncryptionKey.
// Law: Sealed.dump_opens_nothing
func WithKeyEncryptionKey(current []byte, previous ...[]byte) Option {
	return func(c *config) {
		c.kekGiven++
		c.keys, c.kekErr = model.NewKeys(current, previous...)
	}
}

// fallbackKeys are the keys of an app no WithKeyEncryptionKey gives one: none. The tests of this package set a key of their own
// (export_test.go), so each app they make with a Secret field starts, and take it away where they test an app with none.
var fallbackKeys *model.Keys

// kekFault is the fault of the options WithKeyEncryptionKey gave.
func (c config) kekFault() error {
	switch {
	case c.kekGiven > 1:
		return errors.New("WithKeyEncryptionKey is given more than once: an app has one current key, and its previous ones in the same option")
	case c.kekErr != nil:
		return fmt.Errorf("WithKeyEncryptionKey: %w", c.kekErr)
	}
	return nil
}

// kekNeed is why the app cannot start without a key encryption key, nil when it can: it runs a resource that declares a Secret field (core's
// approval_request aside, which seals only what one of the two others puts in it, and holds NULL otherwise), or it serves the settings
// resource, whose Redacted and undeclared values an approval keeps sealed.
// Law: Sealed.no_kek_fails_closed
func (c config) kekNeed(rs []model.Resource) error {
	if c.keys != nil || c.tune.of().noKEKCheck.Load() {
		return nil
	}
	for _, r := range rs {
		if r.Unstored || r.Name == model.ResApprovalRequest {
			continue
		}
		if fs := r.SealedFields(); len(fs) > 0 {
			return fmt.Errorf("the resource %s declares the Secret field %s, which is sealed at rest: give the app its key encryption key (WithKeyEncryptionKey)", r.Name, fs[0].Name)
		}
	}
	if s, ok := c.settingsResource(rs); ok {
		return fmt.Errorf("the app serves the settings resource %s, whose hidden values an approval keeps sealed: give the app its key encryption key (WithKeyEncryptionKey)", s.Name)
	}
	return nil
}

// startPins is the pins of Z0_SETTINGS, after the key encryption key the resources need (kekNeed): both are faults of a start that serves, not of
// the declarations, so ddl and migrate, which seal nothing, run without the key.
func (c config) startPins(rs []model.Resource, getenv func(string) string) (pinSet, error) {
	if err := c.kekNeed(rs); err != nil {
		return nil, err
	}
	return c.pinsOf(getenv("Z0_SETTINGS"))
}

// Rewrap seals again, under the current key of [WithKeyEncryptionKey], every Secret value that one of its previous keys sealed: every field of
// every resource the app runs (a plugin's and core's own), every record, deleted ones included. Each value is opened and sealed again at its
// own address; the update sets that column alone and only where it still holds what was read, so it moves no version, writes no event and no
// audit row, and a write that changed the value meanwhile keeps it. It returns how many values it sealed again. A value that opens under no key
// given (another key, or a value moved from another record or field by SQL) is left as it is, and the error names each such address, never a
// value: drop no previous key until a rewrap returns no error. Run it only once every instance holds the current key: an instance that seals
// under an older one while it runs leaves values the current key alone cannot open.
func (a *App) Rewrap(ctx context.Context) (int, error) {
	s, ok := a.store.(*postgres.Store)
	if !ok {
		return 0, fmt.Errorf("rewrap needs the PostgreSQL store, not %T", a.store)
	}
	return rewrap(ctx, s)
}

func rewrap(ctx context.Context, s *postgres.Store) (int, error) {
	n, unopened, err := s.Rewrap(ctx)
	if err != nil {
		return n, err
	}
	if len(unopened) > 0 {
		return n, fmt.Errorf("rewrap: %d values open under no key given, left as they are: %s", len(unopened), strings.Join(unopened, ", "))
	}
	return n, nil
}

// rewrapCommand is `<app> rewrap`: the Rewrap of the store the environment names, and the count on stdout. It seals and does nothing else: no App is made, so
// no plugin is bound or started, nothing of the first tables or of the owners is written, no message is delivered, no run of a flow goes on and nothing is purged.
// Whoever has the database of somebody else changes its key before anything in it acts.
func rewrapCommand(ctx context.Context, rs []model.Resource, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	refused := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	if err := c.check(rs); err != nil {
		return refused(err)
	}
	if _, _, err := guardEnv(getenv); err != nil {
		return refused(err)
	}
	if _, err := c.startPins(rs, getenv); err != nil {
		return refused(wrongSetup(err))
	}
	s, _, closeStore, err := checkedStore(ctx, c.judged(c.folded(rs)), getenv, stderr, c)
	if err != nil {
		return refused(err)
	}
	defer closeStore()
	n, err := rewrap(ctx, s)
	_, _ = fmt.Fprintf(stdout, "rewrap: %d values sealed again under the current key\n", n)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	return 0
}
