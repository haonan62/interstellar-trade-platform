-- Colonies compare their records by number and sum of trades. The sums exist
-- already (net_claims, net_obligations); count the trades behind them.
UPDATE colonies c
SET doc = jsonb_set(c.doc, '{peer_dealings}', n.dealings)
FROM (
    SELECT p.colony_id,
           jsonb_object_agg(p.peer, jsonb_build_object(
               'claims', p.claims, 'obligations', p.obligations,
               'received', '{"count": 0, "sum": 0}'::jsonb, 'made', '{"count": 0, "sum": 0}'::jsonb)) AS dealings
    FROM (
        SELECT colony_id,
               CASE WHEN colony_id = seller_colony_id THEN buyer_colony_id ELSE seller_colony_id END AS peer,
               count(*) FILTER (WHERE colony_id = seller_colony_id) AS claims,
               count(*) FILTER (WHERE colony_id <> seller_colony_id) AS obligations
        FROM trade_records
        WHERE (colony_id = seller_colony_id AND status = 'credited')
           OR (colony_id <> seller_colony_id AND status = 'settled')
        GROUP BY 1, 2
    ) p
    GROUP BY p.colony_id
) n
WHERE c.id = n.colony_id;
