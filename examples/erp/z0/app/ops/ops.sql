-- The ops module's one SQL file (z0.Plugin.SQL, ops.Plugin): the values no writer chooses, which the database gives on every write, a
-- Hook's, a flow's and a raw one too. They are Generated fields of the schemas: a client that names one with another value is refused.

-- The unit price of a quote line and of a sales order line is the product's price in the catalogue when the line is written.
CREATE OR REPLACE FUNCTION ops_line_price() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.unit_price := (SELECT p.price FROM products p WHERE p.id = NEW.product_id);
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER quote_lines_price BEFORE INSERT OR UPDATE OF product_id ON quote_lines FOR EACH ROW EXECUTE FUNCTION ops_line_price();
CREATE OR REPLACE TRIGGER sales_order_lines_price BEFORE INSERT OR UPDATE OF product_id ON sales_order_lines FOR EACH ROW EXECUTE FUNCTION ops_line_price();

-- The total of a sales order is the sum of qty times unit price of its live lines: 0 when it is made, and again after each write of a line
-- (a soft delete is an update). The Part edge moves the order's version in the same transaction.
CREATE OR REPLACE FUNCTION ops_order_opens() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.total := 0;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER sales_orders_total BEFORE INSERT ON sales_orders FOR EACH ROW EXECUTE FUNCTION ops_order_opens();
CREATE OR REPLACE FUNCTION ops_order_total() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE sales_orders o SET total = (SELECT coalesce(sum(l.qty * l.unit_price), 0) FROM sales_order_lines l
                                      WHERE l.sales_order_id = o.id AND l.deleted_at IS NULL)
   WHERE o.id = NEW.sales_order_id;
  RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER sales_order_lines_total AFTER INSERT OR UPDATE ON sales_order_lines FOR EACH ROW EXECUTE FUNCTION ops_order_total();

-- The amount of a payment intent is the total of its order when the intent is made.
CREATE OR REPLACE FUNCTION ops_intent_amount() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.amount := (SELECT o.total FROM sales_orders o WHERE o.id = NEW.sales_order_id);
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER payment_intents_amount BEFORE INSERT ON payment_intents FOR EACH ROW EXECUTE FUNCTION ops_intent_amount();

-- The stock on hand of a level is the sum of its product's live moves, computed again on every write of the level (a move's Hook touches it).
CREATE OR REPLACE FUNCTION ops_on_hand() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.on_hand := (SELECT coalesce(sum(m.qty), 0) FROM stock_moves m WHERE m.product_id = NEW.product_id AND m.deleted_at IS NULL);
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER stock_levels_on_hand BEFORE INSERT OR UPDATE ON stock_levels FOR EACH ROW EXECUTE FUNCTION ops_on_hand();
