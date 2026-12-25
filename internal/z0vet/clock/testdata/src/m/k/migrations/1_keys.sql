-- the trigger takes the database's clock for not_before
CREATE FUNCTION keys_nb() RETURNS trigger AS $$
BEGIN
  NEW.not_before := greatest(NEW.not_before, clock_timestamp());
  RETURN NEW;
END $$ LANGUAGE plpgsql;
