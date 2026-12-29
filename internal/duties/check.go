// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package duties

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Installation struct {
	ID, Installer, Migrator, Business, Control, Database string
	Audit, Outbox                                        bool
}

// Only an absent relation permits one login. An empty marker or an unreadable one stops the start.
// Law: Duties.no_downgrade
func Read(ctx context.Context, tx pgx.Tx) (Installation, string, error) {
	var i Installation
	var login string
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname='z0_installation'),current_user,current_database()`).Scan(&exists, &login, &i.Database); err != nil {
		return i, "", errors.New("cannot check public.z0_installation")
	}
	if exists {
		if err := tx.QueryRow(ctx, `SELECT id::text,installer,migrator,business,control,structure ? 'audits',structure ? 'z0_outbox' FROM "public"."z0_installation"`).Scan(&i.ID, &i.Installer, &i.Migrator, &i.Business, &i.Control, &i.Audit, &i.Outbox); err != nil {
			return i, "", errors.New("cannot read public.z0_installation")
		}
	}
	return i, login, nil
}

func inspect(ctx context.Context, p *pgxpool.Pool, control bool) (i Installation, err error) {
	err = pgx.BeginTxFunc(ctx, p, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "SET LOCAL search_path=pg_catalog"); e != nil {
			return errors.New("cannot set the database search path")
		}
		var who string
		i, who, err = Read(ctx, tx)
		if err != nil || i.ID == "" {
			return err
		}
		if control && who != i.Control || !control && who != i.Business {
			return errors.New("public.z0_installation: wrong runtime login")
		}
		return i.Check(ctx, tx, true)
	})
	return
}

// Law: Duties.absent_stops
func Pair(ctx context.Context, b, c *pgxpool.Pool) (bool, error) {
	i, err := inspect(ctx, b, false)
	if err != nil {
		return i.ID != "", err
	}
	if c == nil {
		if i.ID != "" {
			return true, errors.New("Z0_CONTROL_DATABASE_URL or the control pool is missing")
		}
		return false, nil
	}
	if i.ID == "" {
		return false, errors.New("Z0_CONTROL_DATABASE_URL or a control pool was given without public.z0_installation")
	}
	other, err := inspect(ctx, c, true)
	if err != nil {
		if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "28P01" {
			return true, errors.New("control login: password authentication failed")
		}
		if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
			return true, errors.New("control login: connection failed")
		}
		return true, fmt.Errorf("control login: %w", err)
	}
	if other != i {
		return true, errors.New("the runtime pools do not name the same database and installation")
	}
	return true, nil
}

// Keep the server's spelling of the expressions, independent of object OIDs.
// Law: Duties.builder_refused
const structure = `(SELECT jsonb_object_agg(n,v) FROM (
 SELECT c.relname::text n,jsonb_build_array(c.relrowsecurity,c.relforcerowsecurity,
 (SELECT jsonb_agg(jsonb_build_array(polname,polcmd,polpermissive,
 (SELECT array_agg(pg_get_userbyid(r) ORDER BY r) FROM unnest(polroles) r),
 pg_get_expr(polqual,polrelid),pg_get_expr(polwithcheck,polrelid)) ORDER BY polname)
 FROM pg_policy WHERE polrelid=c.oid),
 (SELECT jsonb_agg(jsonb_build_array(attname,attgenerated,pg_get_expr(adbin,adrelid)) ORDER BY attname)
 FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
 WHERE attrelid=c.oid AND attnum>0 AND NOT attisdropped),
 (SELECT jsonb_agg(jsonb_build_array(tgenabled,pg_get_triggerdef(oid)) ORDER BY tgname) FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal),
 (SELECT jsonb_agg(pg_get_indexdef(indexrelid) ORDER BY pg_get_indexdef(indexrelid)) FROM pg_index WHERE indrelid=c.oid),
 (SELECT jsonb_agg(pg_get_constraintdef(oid) ORDER BY conname) FROM pg_constraint WHERE conrelid=c.oid),
 CASE WHEN relkind='v' THEN pg_get_viewdef(c.oid) END) v
 FROM pg_class c WHERE relnamespace='public'::regnamespace AND relname=ANY($1::text[])
 UNION ALL SELECT proname::text,jsonb_build_array(prosecdef,proconfig,prosrc,pg_get_userbyid(proowner))
 FROM pg_proc p WHERE ` + functions + `
 ) objects)`

// Check compares effective rights (including PUBLIC), column rights, ownership and role membership.
// Law: Duties.switch_role
func (i Installation) Check(ctx context.Context, tx pgx.Tx, marked bool) error {
	return i.checkTables(ctx, tx, marked, Tables(i.Audit, i.Outbox))
}

func (i Installation) checkTables(ctx context.Context, tx pgx.Tx, marked bool, ts []Table) error {
	names := Names(ts)
	var faults []error
	if _, e := i.acl(ctx, tx, ts); e != nil {
		faults = append(faults, e)
	}
	report := func(s string) { faults = append(faults, errors.New(s)) }
	rows, err := tx.Query(ctx, `SELECT rolname||' has unsafe role rights or membership' FROM pg_roles r
 WHERE rolname=ANY($2::text[]) AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls OR NOT rolcanlogin OR
 EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid) OR EXISTS (SELECT FROM pg_database WHERE datdba=r.oid)
 OR rolname<>$3 AND (has_database_privilege(oid,current_database(),'CREATE') OR has_schema_privilege(oid,'public','CREATE')
 OR EXISTS (SELECT FROM pg_class WHERE relowner=r.oid) OR EXISTS (SELECT FROM pg_proc WHERE proowner=r.oid)))
 UNION ALL SELECT 'database has the wrong owner' FROM pg_database WHERE datname=current_database() AND pg_get_userbyid(datdba)<>$4
 UNION ALL SELECT $3::text||' lacks CREATE on database or schema public' WHERE NOT has_database_privilege($3,current_database(),'CREATE') OR NOT has_schema_privilege($3,'public','CREATE')
 UNION ALL SELECT rolname||' lacks USAGE on public' FROM pg_roles WHERE rolname=ANY($2::text[]) AND NOT has_schema_privilege(oid,'public','USAGE')
 UNION ALL SELECT n||CASE WHEN relname IS NULL THEN ' is missing' ELSE ' has the wrong owner' END FROM unnest($1::text[]) n
 LEFT JOIN pg_class ON relnamespace='public'::regnamespace AND relname=n WHERE relowner IS DISTINCT FROM $4::regrole
 UNION ALL SELECT p.proname||' has unsafe owner, path or execute rights' FROM pg_proc p WHERE pronamespace='public'::regnamespace
 AND `+functions+`
 AND (proowner<>$4::regrole OR prosecdef<>(proname='z0_mask') OR proname<>'z0_outbox_revision' AND proconfig IS DISTINCT FROM ARRAY['search_path=pg_catalog, pg_temp']
 OR EXISTS(SELECT FROM pg_roles r WHERE rolname=ANY($2::text[]) AND
 has_function_privilege(r.oid,p.oid,'EXECUTE')<>(proname='z0_mask' AND rolname<>$3 OR proname='z0_audit' AND rolname=$3)))
 UNION ALL SELECT 'public has the wrong owner'  FROM pg_namespace WHERE nspname='public' AND pg_get_userbyid(nspowner)<>$4
 UNION ALL SELECT 'foreign key crosses the platform boundary: '||conname FROM pg_constraint k
 JOIN pg_class a ON a.oid=k.conrelid JOIN pg_class b ON b.oid=k.confrelid WHERE contype='f' AND
 (a.relnamespace='public'::regnamespace AND a.relname=ANY($1::text[]))<>(b.relnamespace='public'::regnamespace AND b.relname=ANY($1::text[]))
 UNION ALL SELECT nspname||'.'||relname||' gives control business rights' FROM pg_class JOIN pg_namespace n ON n.oid=relnamespace
 WHERE nspname !~ '^pg_' AND nspname<>'information_schema' AND relkind IN ('r','v','S','p','m','f') AND NOT(nspname='public' AND relname=ANY($1::text[]))
 AND NOT EXISTS(SELECT FROM pg_depend WHERE classid='pg_class'::regclass AND objid=pg_class.oid AND deptype='e')
 AND (EXISTS(SELECT FROM aclexplode(relacl) WHERE grantee=$5::regrole)
 OR EXISTS(SELECT FROM pg_attribute,aclexplode(attacl) WHERE attrelid=pg_class.oid AND grantee=$5::regrole))
 UNION ALL SELECT 'unsafe default grant' FROM pg_default_acl d,aclexplode(defaclacl) a WHERE defaclrole IN ($3::regrole,$4::regrole)
 AND defaclobjtype='r' AND (grantee=0 OR grantee=$5::regrole)
 `, names, []string{i.Business, i.Control, i.Migrator}, i.Migrator, i.Installer, i.Control)
	if err != nil {
		return err
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, v := range got {
		report(v)
	}
	if marked {
		rows, err = tx.Query(ctx, `SELECT k FROM "public"."z0_installation",LATERAL (SELECT `+structure+` AS now) s,
 LATERAL jsonb_object_keys(structure || s.now) k WHERE structure->k IS DISTINCT FROM s.now->k`, names)
		if err != nil {
			return err
		}
		changed, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, n := range changed {
			report("platform definition changed: " + n)
		}
	}
	return errors.Join(faults...)
}
