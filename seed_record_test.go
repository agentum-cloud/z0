// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A seed record ({"name", "resource", "record"}, G7 P2b) is a first record of a resource a plugin declares: made once at the first install, in
// the declaration's transaction, as the Handler of that plugin, and judged by the app's own seed tables.

// seedBadge is a resource of the plugin badger below.
type seedBadge struct{ Schema }

func (seedBadge) Fields() []Field { return []Field{String("code").MaxLen(20).Unique()} }

const (
	badgerCreates = `{"key":"badger-creates","when":{"all":[{"field":"$request.handler","eq":"badger"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	badgeRecord   = `{"name":"first-badge","resource":"seed_badge","record":{"code":"A-1"}}`
)

func badgeTable(rows ...string) string {
	return `{"name":"badges","resource":"seed_badge","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
}

// badgerOpts are the options of an app with the plugin badger (it declares seedBadge) and the seed entries given, each a JSON object.
func badgerOpts(entries ...string) []Option {
	_, plug := WithPlugin(Plugin{Name: "badger", Schemas: []Interface{seedBadge{}}})
	return []Option{plug, WithSeed([]byte("[" + strings.Join(entries, ",") + "]"))}
}

// startOn starts an app of schemas on the database u with opts and closes it at once, and gives its error.
func startOn(t *testing.T, u string, schemas []Interface, opts []Option) error {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a, err := New(schemas, append(slices.Clone(opts), WithPool(pool))...)
	if err == nil {
		a.Close()
	}
	return err
}

func badgeCodes(t *testing.T, u string) []string {
	t.Helper()
	c, err := pgx.Connect(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	rows, err := c.Query(context.Background(), `SELECT code FROM seed_badges WHERE deleted_at IS NULL ORDER BY code`)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return codes
}

// Go test 1: the record is made at the first install, as the plugin (the table of the seed admits $request.handler = badger), and a later start does not
// make it again: a change made since stands, and a record deleted since stays deleted.
func TestASeedRecordIsMadeAtTheFirstInstallOnly(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}}
	opts := badgerOpts(badgeTable(badgerCreates), badgeRecord)
	u := pgDB(t, schemas, opts...)
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatal(err)
	}
	if got := badgeCodes(t, u); len(got) != 1 || got[0] != "A-1" {
		t.Fatalf("after the first install: %v, want [A-1]", got)
	}
	c, err := pgx.Connect(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if _, err := c.Exec(context.Background(), `UPDATE seed_badges SET code = 'B-2'`); err != nil {
		t.Fatal(err)
	}
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatal(err)
	}
	if got := badgeCodes(t, u); len(got) != 1 || got[0] != "B-2" {
		t.Errorf("after the second start: %v, want the record as it was left, [B-2]", got)
	}
	if _, err := c.Exec(context.Background(), `UPDATE seed_badges SET deleted_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatal(err)
	}
	if got := badgeCodes(t, u); len(got) != 0 {
		t.Errorf("a deleted seed record came back at a later start: %v", got)
	}
}

// Go test 2: an entry that holds a record and a table is refused (exit 2) by every command that reads the seed, and so is a record of a resource that
// no plugin declares (an app's own, core's, or none).
func TestASeedRecordIsRefusedWhenItsEntryOrItsResourceIsWrong(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}, Lobby{}}
	both := `{"name":"first-badge","resource":"seed_badge","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[]},"record":{"code":"A-1"}}`
	notObject := `{"name":"first-badge","resource":"seed_badge","record":[1]}`
	twice := `{"name":"first-badge","resource":"seed_badge","record":{"code":"A-2"}}`
	for name, c := range map[string]struct {
		entries []string
		want    string
	}{
		"a record and a table":       {[]string{both}, "a record has a name, a resource and a record"},
		"a record that is no object": {[]string{notObject}, "a record has a name, a resource and a record"},
		"a name given twice":         {[]string{badgeTable(badgerCreates), badgeRecord, twice}, "given twice"},
		"an app's own resource":      {[]string{`{"name":"x","resource":"lobby","record":{"title":"t"}}`}, "no plugin of the app declares it"},
		"an unknown resource":        {[]string{`{"name":"x","resource":"nothing","record":{}}`}, "no plugin of the app declares it"},
	} {
		opts := badgerOpts(c.entries...)
		for _, args := range [][]string{{"serve"}, {"ddl"}, {"init", "--owner", "ann"}} {
			var o, e syncBuffer
			if code := run(context.Background(), args, pgEnv(t, schemas), nil, &o, &e, schemas, opts...); code != 2 || !strings.Contains(e.String(), c.want) {
				t.Errorf("%s, %v: exit %d, %q, want 2 and %q", name, args, code, e.String(), c.want)
			}
		}
	}
}

// Go test 3: a record the seed tables refuse (no row for the plugin's create, or a row that refuses the values) stops the first install, names the
// entry, and leaves no decision and no record behind; the seed tables judge it, never the tables in force.
func TestASeedRecordTheSeedTablesRefuseStopsTheInstall(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}}
	for name, rows := range map[string][]string{
		"no row":       nil,
		"another one":  {`{"key":"other","when":{"field":"$request.handler","eq":"badger"},"then":{"effect":"deny"}}`},
		"a row's data": {`{"key":"only-b","when":{"all":[{"field":"$request.handler","eq":"badger"},{"field":"$request.action","eq":"create"},{"field":"code","eq":"B-1"}]},"then":{"effect":"allow"}}`},
	} {
		opts := badgerOpts(badgeTable(rows...), badgeRecord)
		u := pgDB(t, schemas, opts...)
		err := startOn(t, u, schemas, opts)
		if err == nil || !strings.Contains(err.Error(), "first-badge") || !strings.Contains(err.Error(), "seed_badge") {
			t.Errorf("%s: err = %v, want the install refused naming the entry first-badge of seed_badge", name, err)
		}
		if got := badgeCodes(t, u); len(got) != 0 {
			t.Errorf("%s: the refused install left %v", name, got)
		}
	}
}

// Go test 4 (G7 review M1): the maker of a seed record is the plugin that declares the resource in Schemas, and no other. A plugin whose Handler
// only Needs an app's own resource, with a row in the seed that admits it, does not become the author of a record of that resource: the start is refused.
func TestAPluginThatOnlyNeedsAResourceIsNotItsSeedMaker(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}}
	readerCreates := `{"key":"reader-creates","when":{"all":[{"field":"$request.handler","eq":"reader"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	table := `{"name":"mailings","resource":"mailing","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + readerCreates + `]}}`
	_, reader := WithPlugin(Plugin{Name: "reader", Handler: Handler{Needs: []Need{{Resource: "mailing", Op: OpCreate}}}})
	opts := []Option{reader, WithSeed([]byte("[" + table + `,{"name":"first","resource":"mailing","record":{"title":"t"}}]`))}
	err := startOn(t, pgDB(t, schemas, opts...), schemas, opts)
	if err == nil || !strings.Contains(err.Error(), "no plugin of the app declares it") || !strings.Contains(err.Error(), "first") {
		t.Errorf("err = %v, want the record of an app's own resource refused, naming the entry, though a plugin Needs the resource", err)
	}
}

// seedVault is a resource of the plugin vaulter below: a label and a Secret pin.
type seedVault struct{ Schema }

func (seedVault) Fields() []Field {
	return []Field{String("label").MaxLen(20), String("pin").MaxLen(20).Secret().Optional()}
}

// Go test 5 (G7 review M2): a seed record that carries a value for a Secret field is refused at start (exit 2) naming the entry and the field, so no secret
// sits in the seed document; the same record without it installs.
func TestASeedRecordNamesNoSecretField(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}}
	vaultCreates := `{"key":"vaulter-creates","when":{"all":[{"field":"$request.handler","eq":"vaulter"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	table := `{"name":"vaults","resource":"seed_vault","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + vaultCreates + `]}}`
	optsWith := func(record string) []Option {
		_, plug := WithPlugin(Plugin{Name: "vaulter", Schemas: []Interface{seedVault{}}})
		return []Option{plug, WithSeed([]byte("[" + table + `,{"name":"first-vault","resource":"seed_vault","record":` + record + `}]`))}
	}
	bad := optsWith(`{"label":"a","pin":"1234-plain"}`)
	for _, args := range [][]string{{"ddl"}, {"init", "--owner", "ann"}} {
		var o, e syncBuffer
		if code := run(context.Background(), args, pgEnv(t, schemas), nil, &o, &e, schemas, bad...); code != 2 || !strings.Contains(e.String(), "first-vault") || !strings.Contains(e.String(), `"pin"`) {
			t.Errorf("%v: exit %d, %q, want 2 naming the entry first-vault and the field pin", args, code, e.String())
		}
	}
	good := optsWith(`{"label":"a"}`)
	if err := startOn(t, pgDB(t, schemas, good...), schemas, good); err != nil {
		t.Errorf("the record without the secret: %v", err)
	}
}

// Go test 6 (G7 review M1): the same type in the app's list and in a plugin's Schemas is one resource: the app's, with no second declaration; the plugin is
// still the maker of its records.
func TestAPluginSchemaTheAppListsItselfIsOneResource(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}, seedBadge{}}
	opts := badgerOpts(badgeTable(badgerCreates), badgeRecord)
	u := pgDB(t, schemas, opts...)
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatalf("the same type in both lists: %v", err)
	}
	if got := badgeCodes(t, u); len(got) != 1 || got[0] != "A-1" {
		t.Errorf("the record of a resource the app lists too: %v, want [A-1]", got)
	}
}

// Go test 7 (G7 review L7): a later start names each seed record as first-install data that it does not make again, so a record added by a later release
// is not skipped silently.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestALaterStartSaysItDoesNotMakeEachSeedRecordAgain(t *testing.T) {
	schemas := []Interface{Mailing{}}
	opts := badgerOpts(badgeTable(badgerCreates), badgeRecord)
	u := pgDB(t, schemas, opts...)
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatal(err)
	}
	if out := logs.String(); !strings.Contains(out, "first-install data") || !strings.Contains(out, "first-badge") {
		t.Errorf("the later start logged %q, want a line naming the record first-badge as first-install data", out)
	}
}
