-- the DDL of the FlowVersion and FlowTask fixtures of engine_flow_test.go (the fields of the flow module that the engine's rows read, and its moves)

CREATE TABLE "flow_versions" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "z0_writers" jsonb NULL,
  "definition" text NULL,
  "digest" text NULL,
  "status" text NOT NULL,
  "renewal" text NOT NULL,
  "adoption" text NOT NULL,
  "published_by" text NULL,
  "allow_list" jsonb NULL,
  "scopes" jsonb NULL,
  "adopted_from_authors" jsonb NULL,
  "authority_expires_at" timestamptz NULL,
  "high_impact" boolean NULL,
  PRIMARY KEY ("id")
);

CREATE TABLE "flow_tasks" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "status" text NOT NULL,
  "kind" text NOT NULL,
  "detail" jsonb NULL,
  "resolved_by" text NULL,
  "resolved_at" timestamptz NULL,
  PRIMARY KEY ("id")
);
