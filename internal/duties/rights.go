// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package duties

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Match by identity, including arguments. A builder may use the name for another routine.
const functions = `(p.oid=to_regprocedure('public.z0_mask(uuid[])')
 OR 'audits'=ANY($1::text[]) AND p.oid=to_regprocedure('public.z0_audit()')
 OR 'z0_outbox'=ANY($1::text[]) AND p.oid=to_regprocedure('public.z0_outbox_revision()'))`

var right = regexp.MustCompile(`([A-Z]+)(?: \(([^)]*)\))?`)

// acl compares grants with ts. With nil it reports only other logins.
// Every chain into the installer or control has a last grant.
// Law: Duties.switch_role
func (i Installation) acl(ctx context.Context, tx pgx.Tx, ts []Table) ([]string, error) {
	want := map[string]bool{}
	for _, t := range ts {
		for role, rights := range map[string]string{i.Business: "SELECT, " + t.Business, i.Control: "SELECT, " + t.Control, i.Migrator: t.Migrator} {
			for _, m := range right.FindAllStringSubmatch(rights, -1) {
				for _, col := range strings.Split(m[2], ", ") {
					want[strings.TrimSpace(role+": "+m[1]+" on "+t.Name+" "+col)] = true
				}
			}
		}
	}
	rows, err := tx.Query(ctx, `WITH closed AS (
 SELECT oid,relname::text,coalesce(relacl,acldefault('r',relowner)) AS relacl FROM pg_class WHERE relnamespace='public'::regnamespace AND relname=ANY($1::text[])
 ), rights(rel,att,obj,col,acl) AS (
 SELECT relname,'',format('public.%I',relname), '',relacl FROM closed
 UNION ALL SELECT relname,attname::text,format('public.%I',relname),format(' (%I)',attname),attacl FROM closed JOIN pg_attribute ON attrelid=oid
 UNION ALL SELECT '','','FUNCTION '||p.oid::regprocedure::text,'',proacl FROM pg_proc p WHERE `+functions+`
 UNION ALL SELECT '','','SCHEMA public','',nspacl FROM pg_namespace WHERE nspname='public'
 ), grants AS (
 SELECT rel,att,obj,col,grantee,privilege_type,is_grantable FROM rights,aclexplode(acl)
 WHERE obj<>'SCHEMA public' OR privilege_type='CREATE'
 )
 SELECT privilege_type='SELECT' AND NOT is_grantable AND grantee<>0 AS reading,
 format('REVOKE %s%s ON %s FROM %s;',privilege_type,col,obj,coalesce(quote_ident(r.rolname),'PUBLIC')) AS remedy,
 rtrim(format('%s: %s on %s %s', r.rolname,privilege_type,rel,att)) || CASE WHEN is_grantable THEN ' WITH GRANT OPTION' ELSE '' END,
 coalesce(r.rolname=ANY($2::text[]),false)
 FROM grants LEFT JOIN pg_roles r ON r.oid=grantee
 WHERE (obj<>'SCHEMA public' OR r.rolname<>'pg_database_owner') AND (rel<>'' OR grantee<>0) AND r.rolname IS DISTINCT FROM $3 AND (rel<>'' OR NOT coalesce(r.rolname=ANY($2::text[]),false))
 UNION ALL SELECT false,CASE WHEN parent.rolname=$3 AND a.admin_option AND NOT a.inherit_option AND NOT a.set_option
 THEN format('ADMIN only: %I on %I',child.rolname,parent.rolname)
 ELSE format('REVOKE %I FROM %I; -- %s',parent.rolname,child.rolname,
 (SELECT string_agg(privilege_type||col||' ON '||obj,', ' ORDER BY obj,col,privilege_type) FROM grants WHERE grantee=parent.oid)) END,'',false
 FROM pg_auth_members a JOIN pg_roles parent ON parent.oid=roleid JOIN pg_roles child ON child.oid=member
 WHERE parent.rolname=ANY($2::text[]) AND NOT (child.rolname=ANY($2::text[]))
 ORDER BY 2`, Names(Tables(i.Audit, i.Outbox)), []string{i.Installer, i.Business, i.Control, i.Migrator}, i.Installer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var faults, notes []string
	for rows.Next() {
		var reading, ours bool
		var remedy, key string
		if err := rows.Scan(&reading, &remedy, &key, &ours); err != nil {
			return nil, err
		}
		if want[key] {
			delete(want, key)
		} else if ours {
			if ts != nil {
				faults = append(faults, strings.Replace(key, ": ", ": excess ", 1))
			}
		} else if strings.HasPrefix(remedy, "ADMIN only: ") {
			notes = append(notes, remedy)
		} else if reading {
			notes = append(notes, "extra read right: "+remedy)
		} else {
			faults = append(faults, remedy)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		faults = append(faults, strings.Replace(k, ": ", ": missing ", 1))
	}
	if len(faults) > 0 {
		return nil, errors.New(strings.Join(append(faults, notes...), "\n"))
	}
	return notes, nil
}

// Business checks declared storage from the catalogue, without executing a builder's code.
func Business(ctx context.Context, pool *pgxpool.Pool, tables []string) (faults, notes []string, err error) {
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "SET LOCAL search_path=pg_catalog"); e != nil {
			return e
		}
		i, _, e := Read(ctx, tx)
		if e != nil {
			return e
		}
		if notes, e = i.acl(ctx, tx, nil); e != nil {
			return e
		}
		rows, e := tx.Query(ctx, `SELECT format('public.%I has the wrong owner, expected %I',relname,$2::text)
 FROM pg_class WHERE relnamespace='public'::regnamespace AND relname=ANY($1::text[]) AND relowner<>$2::regrole
 UNION ALL SELECT format('%I: missing %s on public.%I',current_user,p,relname)
 FROM pg_class,unnest('{SELECT,INSERT,UPDATE,DELETE}'::text[]) p
 WHERE relnamespace='public'::regnamespace AND relname=ANY($1::text[]) AND NOT has_table_privilege(oid,p)`, tables, i.Migrator)
		if e != nil {
			return e
		}
		faults, e = pgx.CollectRows(rows, pgx.RowTo[string])
		return e
	})
	return
}
