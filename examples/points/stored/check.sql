SELECT c.id, c.balance, coalesce(sum(m.points), 0) AS sum_of_moves
  FROM cards c LEFT JOIN point_moves m ON m.card_id = c.id AND m.deleted_at IS NULL
 GROUP BY c.id
HAVING c.balance IS DISTINCT FROM coalesce(sum(m.points), 0);
