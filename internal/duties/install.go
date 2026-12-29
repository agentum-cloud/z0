// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package duties

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

var roleName = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")

// Install runs only the DDL compiled into the program. Passwords never enter a diagnostic.
// Law: Duties.installer_names
func Install(ctx context.Context, getenv func(string) string, ddl func(...string) (string, error), audit, outbox bool) error {
	cfg, err := pgx.ParseConfig(getenv("Z0_INSTALLER_DATABASE_URL"))
	if err != nil || getenv("Z0_INSTALLER_DATABASE_URL") == "" {
		return errors.New("set Z0_INSTALLER_DATABASE_URL for the installer")
	}
	cfg.RuntimeParams["search_path"] = "pg_catalog"
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("cannot connect as the installer")
	}
	defer func() { _ = db.Close(ctx) }()
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return errors.New("cannot begin platform installation")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET LOCAL search_path=pg_catalog; SET LOCAL lock_timeout='5s'; SET LOCAL standard_conforming_strings=on"); err != nil {
		return err
	}
	old, who, err := Read(ctx, tx)
	if err != nil {
		return err
	}
	if old.ID != "" {
		if who != old.Installer {
			return errors.New("public.z0_installation: wrong installer")
		}
		if err := old.extend(ctx, tx, ddl, audit, outbox); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	i := Installation{Installer: who, Database: old.Database, Audit: audit, Outbox: outbox}
	var owner bool
	if err = tx.QueryRow(ctx, `SELECT datdba=current_user::regrole FROM pg_database WHERE datname=current_database()`).Scan(&owner); err != nil {
		return err
	}
	if !owner || !roleName.MatchString(who) {
		return errors.New("the installer must own the database and have a simple lower-case role name")
	}
	if sql, e := ddl(); e != nil {
		return e
	} else if _, err := tx.Exec(ctx, sql); err != nil {
		return fmt.Errorf("platform tables: %w", err)
	}
	var create bool
	if err := tx.QueryRow(ctx, "SELECT rolcreaterole OR rolsuper FROM pg_roles WHERE rolname=current_user").Scan(&create); err != nil {
		return err
	}
	if !create {
		return errors.New("the installer needs CREATEROLE")
	}
	// The roles are local to this installation. Never take an existing login's rights on trust.
	for _, r := range []struct {
		env, url string
		name     *string
	}{
		{"DATABASE_URL", getenv("DATABASE_URL"), &i.Business},
		{"Z0_CONTROL_DATABASE_URL", getenv("Z0_CONTROL_DATABASE_URL"), &i.Control},
		{"Z0_MIGRATOR_DATABASE_URL", getenv("Z0_MIGRATOR_DATABASE_URL"), &i.Migrator},
	} {
		v, e := pgx.ParseConfig(r.url)
		if e != nil || r.url == "" || v.Password == "" || v.Database != cfg.Database || !roleName.MatchString(v.User) {
			return fmt.Errorf("set %s with a new lower-case login and password for this database", r.env)
		}
		*r.name = v.User
		var used bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_roles WHERE rolname=$1)", v.User).Scan(&used); err != nil {
			return err
		}
		if used {
			return fmt.Errorf("%s already exists: use a new role for %s", v.User, r.env)
		}
		if err = RolePassword(ctx, tx, v.User, v.Password, true); err != nil {
			return fmt.Errorf("cannot create the login for %s (use a new role)", r.env)
		}
	}
	if err := i.grants(ctx, tx); err != nil {
		return err
	}
	if err = i.Check(ctx, tx, false); err != nil {
		return err
	}
	// Law: Duties.rollback
	if _, err = tx.Exec(ctx, `INSERT INTO "public"."z0_installation" (installer,migrator,business,control,structure) SELECT current_user,$2,$3,$4,`+structure, Names(Tables(audit, outbox)), i.Migrator, i.Business, i.Control); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Error hides connection parameters even on authentication and network failures.
func Error(err error) error {
	if e, ok := errors.AsType[*pgconn.PgError](err); ok {
		return fmt.Errorf("platform: %s (%s)", e.Message, e.Code)
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return errors.New("platform: connection failed")
	}
	return err
}

// Law: Duties.object_owner
func (i Installation) grants(ctx context.Context, tx pgx.Tx) error {
	var err error
	m, b, c, inst := ident(i.Migrator), ident(i.Business), ident(i.Control), ident(i.Installer)
	run := func(sql string) error { _, e := tx.Exec(ctx, sql); return e }
	if err = run("GRANT " + m + " TO " + inst + " WITH SET TRUE, INHERIT TRUE; ALTER SCHEMA public OWNER TO " + inst + "; REVOKE CREATE ON SCHEMA public FROM PUBLIC; GRANT CREATE ON DATABASE " + ident(i.Database) + " TO " + m + "; GRANT CREATE, USAGE ON SCHEMA public TO " + m + "; GRANT USAGE ON SCHEMA public TO " + b + "," + c + "; ALTER DEFAULT PRIVILEGES FOR ROLE " + m + " GRANT SELECT,INSERT,UPDATE,DELETE ON TABLES TO " + b + "; ALTER DEFAULT PRIVILEGES FOR ROLE " + m + " GRANT USAGE,SELECT ON SEQUENCES TO " + b + "; ALTER DEFAULT PRIVILEGES FOR ROLE " + m + " GRANT USAGE ON SCHEMAS TO " + b); err != nil {
		return err
	}
	if err = run(Columns() + policies(b, c)); err != nil {
		return fmt.Errorf("platform policies: %w", err)
	}
	return i.grantTables(ctx, tx, Tables(i.Audit, i.Outbox))
}

func (i Installation) grantTables(ctx context.Context, tx pgx.Tx, ts []Table) error {
	var err error
	m, b, c := ident(i.Migrator), ident(i.Business), ident(i.Control)
	run := func(sql string) error { _, e := tx.Exec(ctx, sql); return e }
	if slices.Contains(Names(ts), "audits") {
		if err = run(auditPolicies(b, c, m) + platform.AuditSQL() + `REVOKE EXECUTE ON FUNCTION "public"."z0_audit"() FROM PUBLIC; GRANT EXECUTE ON FUNCTION "public"."z0_audit"() TO ` + m); err != nil {
			return err
		}
	}
	if slices.Contains(Names(ts), "z0_outbox") {
		if err = run("REVOKE EXECUTE ON FUNCTION public.z0_outbox_revision() FROM PUBLIC"); err != nil {
			return err
		}
	}
	for _, t := range ts {
		table := `"public".` + ident(t.Name)
		if err = run("REVOKE ALL ON " + table + " FROM PUBLIC"); err != nil {
			return err
		}
		// A migration writes the business trail through the invoker.
		// Law: Duties.migration_trail
		if t.Migrator != "" {
			if err = run("GRANT " + t.Migrator + " ON " + table + " TO " + m); err != nil {
				return err
			}
		}
		for login, rights := range map[string]string{b: t.Business, c: t.Control} {
			if rights != "" {
				rights = ", " + rights
			}
			if err = run("GRANT SELECT" + rights + " ON " + table + " TO " + login); err != nil {
				return err
			}
		}
	}
	return nil
}

// Verify the installed definitions first. Only tables absent from the inventory can be new.
// Law: Duties.installer_names
func (i Installation) extend(ctx context.Context, tx pgx.Tx, ddl func(...string) (string, error), audit, outbox bool) error {
	var inventory []string
	if err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT jsonb_object_keys(structure)) FROM "public"."z0_installation" FOR UPDATE`).Scan(&inventory); err != nil {
		return err
	}
	var prior, added []Table
	for _, t := range Tables(i.Audit || audit, i.Outbox || outbox) {
		if slices.Contains(inventory, t.Name) {
			prior = append(prior, t)
		} else {
			added = append(added, t)
		}
	}
	if err := i.checkTables(ctx, tx, true, prior); err != nil {
		return err
	}
	if len(added) == 0 {
		return nil
	}
	sql, err := ddl(inventory...)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, sql); err != nil {
		return fmt.Errorf("new platform tables: %w", err)
	}
	i.Audit = i.Audit || audit
	i.Outbox = i.Outbox || outbox
	if err = i.grantTables(ctx, tx, added); err != nil {
		return err
	}
	if err = i.Check(ctx, tx, false); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE "public"."z0_installation" SET structure=`+structure, Names(Tables(i.Audit, i.Outbox)))
	return err
}
