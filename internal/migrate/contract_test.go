// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// docs/stability.md section 2 promises these by literal: a column type per field type, the columns of the two internal tables,
// the foreign key that deletes nothing. The text is written here by hand and no golden accepts a change (no Z0_UPDATE).

func TestTheColumnTypePerFieldType(t *testing.T) {
	t.Parallel()
	str := func(n string, ty model.Type) model.Field { return model.Field{Name: n, Type: ty, MaxLength: 50} }
	realm, err := migrate.Realm([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{str("name", model.String)}},
		{Name: "thing", Plural: "things", Fields: []model.Field{
			str("a_string", model.String), {Name: "b_int", Type: model.Int}, {Name: "c_bool", Type: model.Bool}, {Name: "d_time", Type: model.Time},
			str("e_email", model.Email), str("f_phone", model.Phone), str("g_url", model.URL), str("h_domain", model.Domain), {Name: "i_text", Type: model.Text},
			{Name: "j_date", Type: model.Date}, {Name: "k_decimal", Type: model.Decimal, Precision: 12, Scale: 2}, {Name: "l_ip", Type: model.IP},
			{Name: "m_cidr", Type: model.CIDR}, {Name: "n_enum", Type: model.String, MaxLength: 5, Enum: []string{"a", "b"}, Optional: true}, {Name: "customer_id", Type: model.Ref, Target: "customer"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cols, _, _ := shape(realm.Schemas[0], "things")
	want := "a_string text NOT NULL|b_int bigint NOT NULL|c_bool boolean NOT NULL|d_time timestamptz NOT NULL|e_email text NOT NULL|f_phone text NOT NULL|g_url text NOT NULL|h_domain text NOT NULL|i_text text NOT NULL|j_date date NOT NULL|k_decimal numeric(12,2) NOT NULL|l_ip inet NOT NULL|m_cidr cidr NOT NULL|n_enum text NULL|customer_id uuid NOT NULL"
	if got := strings.Join(cols[10:], "|"); got != want {
		t.Errorf("the columns of the field types:\n%s\nwant\n%s", got, want)
	}
}

func TestTheInternalTablesAreWhatTheDocsListAndTheForeignKeyDeletesNothing(t *testing.T) {
	t.Parallel()
	realm, err := migrate.Realm(edges, model.OutboxTable, model.OutboxInstancesTable, model.OwnerTable, model.KnownTable)
	if err != nil {
		t.Fatal(err)
	}
	if cols, idx, pk := shape(realm.Schemas[0], "z0_outbox_instances"); strings.Join(cols, "|") != "id uuid NOT NULL|handlers text[] NOT NULL|beat_at timestamptz NOT NULL" || pk != "id " || len(idx) != 0 {
		t.Errorf("z0_outbox_instances: %s, primary key %q, indexes %v", strings.Join(cols, "|"), pk, idx)
	}
	const wantOwner = "id uuid NOT NULL|owners text NOT NULL|owners_key text NOT NULL|at timestamptz NOT NULL|request_id text NULL|ids text NOT NULL"
	if cols, idx, pk := shape(realm.Schemas[0], "z0_owner"); strings.Join(cols, "|") != wantOwner || pk != "id " || strings.Join(idx, "|") != "z0_owner_owners_key (owners_key) unique" {
		t.Errorf("z0_owner: %s, primary key %q, indexes %v", strings.Join(cols, "|"), pk, idx)
	}
	if cols, idx, pk := shape(realm.Schemas[0], "z0_known"); strings.Join(cols, "|") != "resource text NOT NULL" || pk != "resource " || len(idx) != 0 {
		t.Errorf("z0_known: %s, primary key %q, indexes %v", strings.Join(cols, "|"), pk, idx)
	}
	cols, idx, pk := shape(realm.Schemas[0], "z0_outbox")
	const wantOutbox = "id uuid NOT NULL|handler text NOT NULL|resource text NOT NULL|record_id uuid NOT NULL|op text NOT NULL|version bigint NOT NULL|actor text NULL|created_at timestamptz NOT NULL|status text NOT NULL|attempts integer NOT NULL|due_at timestamptz NOT NULL|claimed_by text NULL|claimed_until timestamptz NULL|last_error text NULL|action text NULL|request_id text NULL|tags text[] NULL|internal_by text NULL|kind text NULL|via text NULL|message_id uuid NOT NULL|revision bigint NOT NULL"
	if got := strings.Join(cols, "|"); got != wantOutbox || pk != "id handler " {
		t.Errorf("z0_outbox:\n%s\nwant\n%s\nprimary key %q", got, wantOutbox, pk)
	}
	doc, err := os.ReadFile("../../docs/stability.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("the table, its %d columns", len(cols)); !strings.Contains(string(doc), want) { // the page says what the table has
		t.Errorf("docs/stability.md does not say %q of z0_outbox", want)
	}
	if got := strings.Join(idx, "|"); got != "z0_outbox_due_idx (handler, due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]))|z0_outbox_message_id_key (message_id) unique" {
		t.Errorf("z0_outbox indexes: %s", got)
	}
	cols, _, pk = shape(realm.Schemas[0], "z0_idempotency")
	const wantKeys = "actor text NOT NULL|key text NOT NULL|fingerprint bytea NOT NULL|value bytea NOT NULL|created_at timestamptz NOT NULL"
	if got := strings.Join(cols, "|"); got != wantKeys || pk != "actor key " {
		t.Errorf("z0_idempotency:\n%s\nwant\n%s\nprimary key %q", got, wantKeys, pk)
	}
	ddl, err := migrate.DDL(edges)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ddl, `FOREIGN KEY ("customer_id") REFERENCES "customers" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION`) || strings.Contains(ddl, "CASCADE") {
		t.Errorf("a foreign key is NO ACTION, never CASCADE:\n%s", ddl)
	}
}
