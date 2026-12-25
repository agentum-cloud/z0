-- One active and one next key for each algorithm: the rule SigningKey declares (Unique("alg", "status") limited to the live keys, deferred). A
-- database that z0 migrate diff made for this version already holds the declared constraint signing_keys_alg_status_key when the file
-- 20261213000000 adds the hand one, signing_keys_one_live: two equal constraints, and the next migrate diff would plan the drop of one of
-- them. This file drops the hand one when the declared one is there and says the same (the rule stays, once). A database without the declared
-- one keeps the hand one: z0 migrate check finds it by its columns and predicate, and so does the start of the module.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_constraint d JOIN pg_constraint h ON h.conrelid = d.conrelid
             WHERE d.conrelid = 'public.signing_keys'::regclass AND d.contype = 'x' AND h.contype = 'x'
               AND d.conname = 'signing_keys_alg_status_key' AND h.conname = 'signing_keys_one_live'
               AND pg_get_constraintdef(d.oid) = pg_get_constraintdef(h.oid)) THEN
    ALTER TABLE public.signing_keys DROP CONSTRAINT signing_keys_one_live;
  END IF;
END
$$;
