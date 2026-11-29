-- Rows of z0_outbox as written by v0.1.0 (docs/outbox.md): a later version must still read them.
-- Never regenerate this file: a column added later has a default, and these rows stay as they are.
INSERT INTO z0_outbox (id, resource, record_id, op, version, actor, created_at, status, attempts, due_at, claimed_by, claimed_until, last_error) VALUES
 ('00000000-0000-4000-8000-000000000001', 'order', 'aaaaaaaa-0000-4000-8000-000000000001', 'create',  1, 'alice', '2026-11-28 11:00:00+00', 'pending',   0, '2026-11-28 11:00:00+00', NULL,  NULL,                     NULL),
 ('00000000-0000-4000-8000-000000000002', 'order', 'aaaaaaaa-0000-4000-8000-000000000002', 'patch',   2, NULL,    '2026-11-28 11:01:00+00', 'claimed',   1, '2026-11-28 11:01:00+00', 'old', '2026-11-28 11:02:00+00', NULL),
 ('00000000-0000-4000-8000-000000000003', 'order', 'aaaaaaaa-0000-4000-8000-000000000003', 'update',  3, 'bob',   '2026-11-28 11:03:00+00', 'claimed',   1, '2026-11-28 11:03:00+00', 'old', '2026-11-28 13:00:00+00', NULL),
 ('00000000-0000-4000-8000-000000000004', 'order', 'aaaaaaaa-0000-4000-8000-000000000004', 'delete',  4, 'alice', '2026-11-28 11:04:00+00', 'delivered', 1, '2026-11-28 11:04:00+00', NULL,  NULL,                     NULL),
 ('00000000-0000-4000-8000-000000000005', 'order', 'aaaaaaaa-0000-4000-8000-000000000005', 'restore', 5, 'alice', '2026-11-28 11:05:00+00', 'dead',     10, '2026-11-28 11:05:00+00', NULL, NULL,                     'boom');
