BEGIN;
DROP INDEX z0_outbox_due_idx;
ALTER TABLE z0_outbox DROP CONSTRAINT z0_outbox_pkey, ADD COLUMN handler text, ADD COLUMN tags text[];
INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, last_error, action, request_id)
  SELECT id, '<handler>', resource, record_id, op, version, actor, created_at, CASE status WHEN 'dead' THEN 'dead' ELSE 'pending' END,
         CASE status WHEN 'dead' THEN attempts ELSE 0 END, now(), last_error, action, request_id
  FROM z0_outbox WHERE handler IS NULL AND status <> 'delivered';
-- repeat the INSERT for each other handler, then:
DELETE FROM z0_outbox WHERE handler IS NULL;
ALTER TABLE z0_outbox ALTER COLUMN handler SET NOT NULL, ADD PRIMARY KEY (id, handler);
CREATE INDEX z0_outbox_due_idx ON z0_outbox (handler, due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
COMMIT;
