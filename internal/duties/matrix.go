// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package duties defines the database rights of a protected installation.
package duties

import (
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Table gives the runtime rights beyond SELECT and all rights of the migrator. No runtime owns a table.
// Law: Duties.sql_safe
type Table struct {
	Name, Business, Control, Migrator string
}

// Law: Duties.migration_trail
const trailWrite = "INSERT, UPDATE (changes)"

const write = "INSERT, UPDATE, DELETE"

func Tables(audit, outbox bool) []Table {
	var ts []Table
	for _, r := range model.ClosedResources() {
		if model.IsDefinition(r) {
			ts = append(ts, Table{r + "s", "", write, ""})
		}
	}
	ts = append(ts,
		Table{"z0_owner", "", "INSERT, UPDATE (ids)", ""}, Table{"z0_known", "", "INSERT", ""},
		Table{"z0_installation", "", "", ""}, Table{"z0_platform_flows", "", "INSERT", ""},
		Table{"z0_flow_triggers", "INSERT, UPDATE (decided_at, version_id, record_id, run_id)", "UPDATE (decided_at, version_id, record_id, run_id)", ""},
		Table{"flow_runs", write, "UPDATE (input)", ""}, Table{"flow_scans", write, "UPDATE", ""},
		Table{"flow_steps", write, "UPDATE (outcome)", ""}, Table{"flow_waits", write, "", ""},
		Table{"approval_requests", write, write, ""}, Table{"approvals", write, write, ""},
		Table{"z0_idempotency", "INSERT, DELETE", "INSERT, DELETE", ""})
	if audit {
		ts = append(ts, Table{"audits", trailWrite, write, trailWrite})
	}
	if outbox {
		ts = append(ts, Table{"z0_outbox", "INSERT, DELETE, UPDATE (status, attempts, due_at, claimed_by, claimed_until, last_error)", "INSERT", ""}, Table{"outbox_messages", "", "", ""})
	}
	return ts
}

func Names(ts []Table) []string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
	}
	return names
}

func Closed(name string) bool {
	return slices.ContainsFunc(Tables(true, true), func(t Table) bool { return t.Name == name })
}

// Law: Duties.targets
func Columns() string {
	return strings.ReplaceAll(columns, "$resources", "'"+strings.Join(model.ClosedResources(), "','")+"'")
}

const columns = `
CREATE TABLE "public"."z0_installation" (
 one boolean PRIMARY KEY DEFAULT true CHECK(one), id uuid NOT NULL DEFAULT gen_random_uuid(),
 installer name NOT NULL, migrator name NOT NULL, business name NOT NULL, control name NOT NULL,
 structure jsonb NOT NULL);
CREATE TABLE "public"."z0_platform_flows" (
 module text, slot text, generation bigint, flow_id uuid NOT NULL UNIQUE REFERENCES "public"."flows"(id),
 PRIMARY KEY(module,slot,generation));
ALTER TABLE "public"."approval_requests" ADD control boolean NOT NULL
 GENERATED ALWAYS AS (coalesce(resource,'') IN ($resources)) STORED;
ALTER TABLE "public"."z0_idempotency" ADD control boolean NOT NULL DEFAULT false;
`

// Policies apply to both the stored row and its replacement. A vote has no label of its own.
// Law: Duties.vote_from_outside
func policies(b, c string) string {
	sql := `
ALTER TABLE "public"."approval_requests" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "public"."approvals" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "public"."z0_idempotency" ENABLE ROW LEVEL SECURITY;
CREATE POLICY c ON "public"."approval_requests" TO $ctl USING (true);
CREATE POLICY r ON "public"."approval_requests" FOR SELECT TO $biz USING (true);
CREATE POLICY b ON "public"."approval_requests" TO $biz USING (NOT control) WITH CHECK (NOT control);
CREATE POLICY c ON "public"."approvals" TO $ctl USING (true);
CREATE POLICY r ON "public"."approvals" FOR SELECT TO $biz USING (true);
CREATE POLICY b ON "public"."approvals" TO $biz USING
 (EXISTS (SELECT FROM "public"."approval_requests" q WHERE q.id=approval_request_id AND NOT q.control));
CREATE POLICY c ON "public"."z0_idempotency" TO $ctl USING (control);
CREATE POLICY b ON "public"."z0_idempotency" TO $biz USING (NOT control);
CREATE FUNCTION "public"."z0_mask"(ids uuid[]) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $f$
` + maskRequests + ` $f$;
REVOKE ALL ON FUNCTION "public"."z0_mask"(uuid[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "public"."z0_mask"(uuid[]) TO $biz,$ctl;
`
	return strings.NewReplacer("$biz", b, "$ctl", c).Replace(sql)
}

const maskRequests = ` UPDATE "public"."approval_requests" SET input = CASE WHEN jsonb_typeof(input) = 'object' THEN
 (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(input) k) ELSE '{}'::jsonb END, reason = NULL
 WHERE id = ANY(ids);
 UPDATE "public"."approvals" SET reason = NULL WHERE reason IS NOT NULL AND approval_request_id = ANY(ids)`

// Law: Duties.closed_trail
func auditPolicies(b, c, m string) string {
	sql := `
ALTER TABLE "public"."audits" ENABLE ROW LEVEL SECURITY;
CREATE POLICY r ON "public"."audits" FOR SELECT TO $biz USING (true);
CREATE POLICY c ON "public"."audits" TO $ctl USING (true);
CREATE POLICY b ON "public"."audits" TO $biz,$mig
 USING (resource NOT IN ($resources)) WITH CHECK (resource NOT IN ($resources));
`
	return strings.NewReplacer("$biz", b, "$ctl", c, "$mig", m, "$resources", "'"+strings.Join(model.ClosedResources(), "','")+"'").Replace(sql)
}
