ALTER TABLE cards ALTER COLUMN balance SET DEFAULT 0;
CREATE FUNCTION card_balance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE cards SET balance = balance + NEW.points WHERE id = NEW.card_id;
  RETURN NULL;
END $$;
-- in one transaction, and the trigger first: no move is made until the sums are
CREATE TRIGGER point_moves_balance AFTER INSERT ON point_moves FOR EACH ROW EXECUTE FUNCTION card_balance();
UPDATE cards c SET balance = (SELECT coalesce(sum(m.points), 0) FROM point_moves m WHERE m.card_id = c.id AND m.deleted_at IS NULL);
