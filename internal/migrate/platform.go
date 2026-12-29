// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"encoding/json"
	"fmt"
	"slices"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/schema"
	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/model"
	trusted "github.com/agentum-cloud/z0/internal/platform"
)

// SplitDDL keeps the SQL of plugins out of the installer. Reject a reference in either direction.
// Law: Duties.crossing_key
func SplitDDL(rs []model.Resource, extra []model.Table, platform bool, installed ...string) (string, error) {
	realm, err := Realm(rs, extra...)
	if err != nil {
		return "", err
	}
	s := realm.Schemas[0]
	for _, t := range s.Tables {
		for _, k := range t.ForeignKeys {
			if duties.Closed(t.Name) != duties.Closed(k.RefTable.Name) {
				return "", fmt.Errorf("foreign key %s crosses the platform boundary", k.Symbol)
			}
		}
	}
	s.Tables = slices.DeleteFunc(s.Tables, func(t *schema.Table) bool {
		return duties.Closed(t.Name) != platform || slices.Contains(installed, t.Name)
	})
	_, outbox := s.Table(model.OutboxTable.Name)
	sql, err := render(s, outbox, platform)
	if err != nil || !platform {
		return sql, err
	}
	if _, ok := s.Table("audits"); ok {
		sql += trusted.AuditSQL()
		for _, r := range rs {
			if r.Name != model.ResDecision && r.Name != model.ResFlow {
				continue
			}
			var fields []string
			for _, f := range r.Fields {
				fields = append(fields, f.Name)
			}
			slices.Sort(fields)
			list, _ := json.Marshal(fields)
			sql += fmt.Sprintf(`CREATE OR REPLACE TRIGGER "%s_audit" AFTER INSERT OR UPDATE OR DELETE ON "public"."%s" FOR EACH ROW EXECUTE FUNCTION "public"."z0_audit"('%s','%s');`, r.Plural, r.Plural, r.Name, list) + "\n"
		}
	}
	return sql, nil
}

const platformFirst = "00000000000000_platform.sql"

// replayDir adds the platform to a disposable replay alone.
// Law: Duties.installer_names
func replayDir(dir migrate.Dir, platform string) (migrate.Dir, error) {
	if platform == "" {
		return dir, nil
	}
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	mem := new(migrate.MemDir)
	for _, f := range files {
		if err = mem.WriteFile(f.Name(), f.Bytes()); err != nil {
			return nil, err
		}
	}
	if err = mem.WriteFile(platformFirst, []byte(platform)); err != nil {
		return nil, err
	}
	sum, err := mem.Checksum()
	if err != nil {
		return nil, err
	}
	return mem, migrate.WriteSumFile(mem, sum)
}
