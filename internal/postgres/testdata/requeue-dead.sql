UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now(), claimed_by = NULL, claimed_until = NULL WHERE status = 'dead' AND last_error IS DISTINCT FROM 'match_failed';
