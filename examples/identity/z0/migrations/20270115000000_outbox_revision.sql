-- The revision of a row of the outbox: written at 1, and every UPDATE of the row raises it by one (the trigger z0_outbox_revision), whatever the
-- statement sets, so the version of outbox_message (the revision) never repeats on a row: the stamp an approval of a retry or a discard binds.
-- "z0 migrate diff" makes the same column, view, function and trigger. The default fills the rows that are there.
ALTER TABLE public.z0_outbox ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 1;
CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, revision AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox;
CREATE OR REPLACE FUNCTION z0_outbox_revision() RETURNS trigger LANGUAGE plpgsql AS
  'BEGIN NEW.revision := OLD.revision + 1; RETURN NEW; END';
CREATE OR REPLACE TRIGGER z0_outbox_revision BEFORE UPDATE ON z0_outbox FOR EACH ROW EXECUTE FUNCTION z0_outbox_revision();
