BEGIN;
DROP INDEX z0_outbox_due_idx;
ALTER TABLE z0_outbox DROP CONSTRAINT z0_outbox_pkey, ADD COLUMN handler text, ADD COLUMN tags text[], ADD COLUMN message_id uuid NOT NULL DEFAULT gen_random_uuid(), ADD COLUMN enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp();
INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, last_error, action, request_id)
  SELECT id, '<handler>', resource, record_id, op, version, actor, created_at, CASE status WHEN 'dead' THEN 'dead' ELSE 'pending' END,
         CASE status WHEN 'dead' THEN attempts ELSE 0 END, now(), last_error, action, request_id
  FROM z0_outbox WHERE handler IS NULL AND status <> 'delivered';
-- repeat the INSERT for each other handler, then:
DELETE FROM z0_outbox WHERE handler IS NULL;
ALTER TABLE z0_outbox ALTER COLUMN handler SET NOT NULL, ADD PRIMARY KEY (id, handler);
CREATE UNIQUE INDEX z0_outbox_message_id_key ON z0_outbox (message_id);
CREATE INDEX z0_outbox_due_idx ON z0_outbox (handler, due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, (attempts * 4 + CASE status WHEN 'pending' THEN 1 WHEN 'claimed' THEN 2 WHEN 'dead' THEN 3 ELSE 4 END)::bigint AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox;
COMMIT;
