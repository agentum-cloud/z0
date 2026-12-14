-- The row of the outbox is a message of one handler with its own key, message_id, and the database's clock at the insert, enqueued_at; the view
-- outbox_messages shows the rows as the records of the core resource outbox_message. "z0 migrate diff" makes the same columns, index and view. The
-- defaults fill the rows that are there, and an older instance that still runs keeps writing (its inserts take them); the ADD COLUMN rewrites the table
-- under an exclusive lock, so every write of the app waits for its length.
ALTER TABLE public.z0_outbox ADD COLUMN IF NOT EXISTS message_id uuid NOT NULL DEFAULT gen_random_uuid(), ADD COLUMN IF NOT EXISTS enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp();
CREATE UNIQUE INDEX IF NOT EXISTS z0_outbox_message_id_key ON public.z0_outbox (message_id);
CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, (attempts * 4 + CASE status WHEN 'pending' THEN 1 WHEN 'claimed' THEN 2 WHEN 'dead' THEN 3 ELSE 4 END)::bigint AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox;
