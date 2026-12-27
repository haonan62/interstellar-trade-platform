-- A buyer colony now records its obligation when it imports the settlement.
-- Before, the seller colony wrote it when crediting, so settlements still in
-- transit are already counted: take them out, the import will add them.
UPDATE colonies c
SET doc = jsonb_set(c.doc, '{net_obligations}',
                    COALESCE(NULLIF(c.doc->'net_obligations', 'null'::jsonb), '{}'::jsonb) || fix.obligations)
FROM (
    SELECT p.buyer_colony_id,
           jsonb_object_agg(p.seller_colony_id,
                            COALESCE((b.doc->'net_obligations'->>p.seller_colony_id)::bigint, 0) - p.amount) AS obligations
    FROM (
        SELECT buyer_colony_id, seller_colony_id, sum((doc->>'price')::bigint)::bigint AS amount
        FROM trades
        WHERE status = 'settlement_pending_export'
        GROUP BY buyer_colony_id, seller_colony_id
    ) p
    JOIN colonies b ON b.id = p.buyer_colony_id
    GROUP BY p.buyer_colony_id
) fix
WHERE c.id = fix.buyer_colony_id;
