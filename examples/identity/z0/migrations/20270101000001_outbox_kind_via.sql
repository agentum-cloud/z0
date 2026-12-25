-- The principal's kind and Via of the event a write left (Event.Kind, Event.Via): two nullable columns of the outbox, which are in the DDL of every
-- app that registers a handler. "z0 migrate diff" makes the same columns, so they are added only when they are not there.
ALTER TABLE public.z0_outbox ADD COLUMN IF NOT EXISTS kind text NULL, ADD COLUMN IF NOT EXISTS via text NULL;
