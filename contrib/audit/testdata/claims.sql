
-- what "z0 ddl" prints for the resource Claim of sight_test.go, and the trigger that gives its label a value

CREATE TABLE "claims" (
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
  "title" text NOT NULL,
  "note" text NULL,
  "memo" text NULL,
  "salary" bigint NULL,
  "level" bigint NOT NULL,
  "flagged" boolean NOT NULL,
  "data" jsonb NULL,
  "label" text NULL,
  "pin" text NULL,
  "status" text NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "claims_pin_sealed" CHECK (("pin" COLLATE "C") ~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'::text)
);

CREATE INDEX "claims_created_at_id_idx" ON "claims" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "claims_updated_at_id_idx" ON "claims" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE FUNCTION claim_label() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.label := NEW.title || '/' || NEW.status; RETURN NEW; END $$;

CREATE TRIGGER claim_label BEFORE INSERT OR UPDATE ON "claims" FOR EACH ROW EXECUTE FUNCTION claim_label();
