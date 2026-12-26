ALTER TABLE cards ALTER COLUMN balance SET DEFAULT 0;
DO $do$ BEGIN
  CREATE FUNCTION card_balance() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
    UPDATE cards SET balance = balance + NEW.points WHERE id = NEW.card_id;
    RETURN NULL;
  END $$;
  CREATE TRIGGER point_moves_balance AFTER INSERT ON point_moves FOR EACH ROW EXECUTE FUNCTION card_balance();
  UPDATE cards c SET balance = (SELECT coalesce(sum(points), 0) FROM point_moves WHERE card_id = c.id AND deleted_at IS NULL);
END $do$;
