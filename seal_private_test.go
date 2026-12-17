// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SealBin is a Private resource with a sealed Secret: the plugin that declares it writes and reads its rows with its own SQL, the value going
// through Tx.Seal and Tx.Open (ruling 1 of 18.8-P1b: identity's TOTP secret on its table mfa).
type SealBin struct{ Schema }

func (SealBin) Private() bool { return true }
func (SealBin) Fields() []Field {
	return []Field{String("secret").MaxLen(200).Optional().Secret(), String("label").MaxLen(40).Optional()}
}

// coffer is an app with the plugin boxer, which declares SealBin, and the plugin other, over pool (a scratch database when nil), with
// the key encryption keys of more (testKEK when none); it answers the app, the two handlers and the pool.
func coffer(t *testing.T, pool *pgxpool.Pool, more ...Option) (*App, Handler, Handler, *pgxpool.Pool) {
	t.Helper()
	boxer, boxerOpt := WithPlugin(Plugin{Name: "boxer", Schemas: []Interface{SealBin{}}})
	other, otherOpt := WithPlugin(Plugin{Name: "other"})
	schemas := []Interface{Dept{}}
	opts := append(append(allowTables(Dept{}), boxerOpt, otherOpt, withTuning(tuneOf(t))), more...)
	if pool == nil {
		var err error
		if pool, err = pgxpool.New(t.Context(), pgDB(t, schemas, opts...)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
	}
	a, err := New(schemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, boxer, other, pool
}

// put seals value for the row id as h and inserts the row with the module's own SQL, in one Do.
func putBox(t *testing.T, a *App, h Handler, id, value string) error {
	t.Helper()
	return Do(a.Context(t.Context()), AsHandler(h), func(tx Tx) error {
		s, err := tx.Seal("seal_bin", "secret", id, value)
		if err != nil {
			return err
		}
		_, err = tx.SQL().Exec(tx.Context(), `INSERT INTO seal_bins (id, secret) VALUES ($1, $2)`, id, s)
		return err
	})
}

// openBox reads the stored seal of row id and opens it as auth.
func openBox(t *testing.T, a *App, auth Authority, id string) (string, error) {
	t.Helper()
	var plain string
	err := Do(a.Context(t.Context()), auth, func(tx Tx) error {
		var stored string
		if err := tx.SQL().QueryRow(tx.Context(), `SELECT secret FROM seal_bins WHERE id = $1`, id).Scan(&stored); err != nil {
			return err
		}
		var err error
		plain, err = tx.Open("seal_bin", "secret", id, stored)
		return err
	})
	return plain, err
}

// Go-must of ruling 1: the plugin that declares a Private resource seals and opens its Secret through core, in a Do as its handler, with the app's
// key and the store's format (its address the AAD): the value round-trips; another plugin's handler, a Do as a principal, a field that is no
// Secret and a resource that is not Private are refused; a seal moved to another row does not open (Sealed.moved_row_refused); the column holds no
// clear value (Sealed.dump_opens_nothing); App.Rewrap seals it again under a new key, and the new key alone opens it.
// Law: Sealed.moved_row_refused
// Law: Sealed.dump_opens_nothing
// Law: Sealed.rewrap_complete
func TestSealAndOpenAreThePrivateOwnersAlone(t *testing.T) {
	t.Parallel()
	const plain = "TOTP-SEED-0461"
	a, boxer, other, pool := coffer(t, nil)
	id := model.NewID()
	if err := putBox(t, a, boxer, id, plain); err != nil {
		t.Fatalf("the owner's seal and insert: %v", err)
	}
	if got, err := openBox(t, a, AsHandler(boxer), id); err != nil || got != plain {
		t.Fatalf("the owner's open: %q %v", got, err)
	}
	stored := rawText(t, pool, "seal_bins", "secret", id)
	if strings.Contains(stored, plain) || len(stored) < 40 {
		t.Errorf("the column holds %q", stored)
	}
	for name, auth := range map[string]Authority{"another plugin": AsHandler(other), "a principal": As(Principal{Actor: "n-ann", Kind: KindPerson})} {
		if got, err := openBox(t, a, auth, id); err == nil || got != "" {
			t.Errorf("%s opened the seal: %q %v", name, got, err)
		}
	}
	if err := putBox(t, a, other, model.NewID(), "x"); err == nil {
		t.Error("another plugin sealed a value")
	}
	for name, fn := range map[string]func(tx Tx) error{
		"a field that is no Secret": func(tx Tx) error { _, err := tx.Seal("seal_bin", "label", id, "x"); return err },
		"a resource not Private":    func(tx Tx) error { _, err := tx.Seal("dept", "name", id, "x"); return err },
		"no resource":               func(tx Tx) error { _, err := tx.Open("vault", "secret", id, stored); return err },
	} {
		if err := Do(a.Context(t.Context()), AsHandler(boxer), fn); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	moved := model.NewID()
	execSQL(t, pool, `INSERT INTO seal_bins (id, secret) VALUES ($1, $2)`, moved, stored)
	if got, err := openBox(t, a, AsHandler(boxer), moved); err == nil || strings.Contains(err.Error(), plain) {
		t.Errorf("a seal moved to another row opened: %q %v", got, err)
	}
	execSQL(t, pool, `DELETE FROM seal_bins WHERE id = $1`, moved)
	rotated, boxer2, _, _ := coffer(t, pool, WithKeyEncryptionKey(kekB, testKEK))
	if n, err := rotated.Rewrap(t.Context()); n != 1 || err != nil {
		t.Fatalf("the rewrap: %d %v, want the one value", n, err)
	}
	onlyB, err := model.NewKeys(kekB)
	if err != nil {
		t.Fatal(err)
	}
	if p, cur, err := onlyB.Open("seal_bin", "secret", id, rawText(t, pool, "seal_bins", "secret", id)); err != nil || !cur || !jsonEq(json.RawMessage(p), `"`+plain+`"`) {
		t.Errorf("after the rewrap the new key alone: %q %v %v", p, cur, err)
	}
	if got, err := openBox(t, rotated, AsHandler(boxer2), id); err != nil || got != plain {
		t.Errorf("the owner's open after the rewrap: %q %v", got, err)
	}
}

// An app's own Private resource with a sealed Secret has no code that may seal it (Tx.Seal is a plugin's handler's): New refuses it, naming the
// resource and the field; the same resource declared by a plugin starts.
func TestAnAppsPrivateSecretIsRefusedAndAPluginsStarts(t *testing.T) {
	t.Parallel()
	_, err := pgNew(t, []Interface{Dept{}, SealBin{}}, allowTables(Dept{})...)
	for _, want := range []string{`resource "seal_bin" is Private with the Secret field secret`, "Tx.Seal"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("an app's Private resource with a Secret: %v, want %q", err, want)
		}
	}
	coffer(t, nil)
}
