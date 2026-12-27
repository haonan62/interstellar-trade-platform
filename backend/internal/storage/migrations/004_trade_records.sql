-- Each colony gets its own record of a trade. Before, both sides shared one row
-- and saw each other's changes at once. Same as splitTrades in upgrade.go.
-- A status this file does not know makes "status" NULL and aborts the migration.
CREATE TABLE trade_records (
    colony_id        text NOT NULL REFERENCES colonies (id),
    id               text NOT NULL,
    seller_user_id   text NOT NULL,
    buyer_user_id    text NOT NULL,
    seller_colony_id text NOT NULL,
    buyer_colony_id  text NOT NULL,
    status           text NOT NULL,
    created_at       text NOT NULL,
    expires_at       timestamptz,
    doc              jsonb NOT NULL,
    PRIMARY KEY (colony_id, id),
    CHECK (colony_id IN (seller_colony_id, buyer_colony_id))
);

-- What only the other side knew at that point is dropped from the record.
INSERT INTO trade_records
SELECT o.colony_id, t.id, t.seller_user_id, t.buyer_user_id, t.seller_colony_id, t.buyer_colony_id,
       o.status, t.created_at, t.expires_at,
       (t.doc - o.unknown::text[]) || jsonb_strip_nulls(jsonb_build_object(
           'colony_id', o.colony_id,
           'status', o.status,
           'seller_name', NULLIF(su.doc->>'display_name', ''),
           'buyer_name', NULLIF(bu.doc->>'display_name', ''),
           'seller_colony_name', NULLIF(sc.doc->>'name', ''),
           'buyer_colony_name', NULLIF(bc.doc->>'name', '')))
FROM trades t
CROSS JOIN LATERAL (
    SELECT t.seller_colony_id AS colony_id,
           CASE
               WHEN t.status IN ('offer_pending_export', 'offer_received', 'acceptance_pending_export') THEN 'offered'
               WHEN t.status IN ('settlement_pending_export', 'completed') THEN 'credited'
               WHEN t.status IN ('refund_pending_export', 'refunded') THEN 'refund_decided'
               WHEN t.status = 'cancelled' THEN 'withdrawn'
               WHEN t.status = 'expired' THEN 'expired'
           END AS status,
           CASE
               WHEN t.status = 'acceptance_pending_export' THEN '{accepted_at,acceptance_envelope_id,buyer_signature,cancel_envelope_id}'
               ELSE '{completed_at,refunded_at}'
           END AS unknown
    UNION ALL
    SELECT t.buyer_colony_id,
           CASE
               WHEN t.status = 'offer_received' THEN 'received'
               WHEN t.status IN ('acceptance_pending_export', 'settlement_pending_export', 'refund_pending_export') THEN 'accepted'
               WHEN t.status = 'completed' THEN 'settled'
               WHEN t.status = 'refunded' THEN 'refunded'
               WHEN t.status = 'cancelled' THEN 'withdrawn'
               WHEN t.status = 'expired' THEN 'expired'
           END,
           CASE
               WHEN t.status IN ('settlement_pending_export', 'refund_pending_export') THEN '{settled_at,settlement_envelope_id,refund_envelope_id}'
               ELSE '{}'
           END
    -- The buyer colony has no record of an offer it never imported.
    WHERE t.status <> 'offer_pending_export'
      AND (t.status NOT IN ('cancelled', 'expired')
           OR EXISTS (SELECT 1 FROM processed_envelopes p
                      WHERE p.colony_id = t.buyer_colony_id AND p.envelope_id = t.doc->>'offer_envelope_id'))
) o
JOIN colonies own ON own.id = o.colony_id
LEFT JOIN colonies sc ON sc.id = t.seller_colony_id
LEFT JOIN colonies bc ON bc.id = t.buyer_colony_id
LEFT JOIN users su ON su.id = t.seller_user_id
LEFT JOIN users bu ON bu.id = t.buyer_user_id;

DROP TABLE trades;

CREATE INDEX trade_records_id_idx ON trade_records (id);
CREATE INDEX trade_records_colony_idx ON trade_records (colony_id, created_at DESC, id DESC);
CREATE INDEX trade_records_due_idx ON trade_records (expires_at) WHERE status IN ('offered', 'received');

-- Buyers are addressed as username@colony, so every trusted peer needs a name.
UPDATE colonies c
SET doc = jsonb_set(c.doc, '{peer_names}', n.names || COALESCE(NULLIF(c.doc->'peer_names', 'null'::jsonb), '{}'::jsonb))
FROM (
    SELECT t.id, jsonb_object_agg(p.id, p.doc->>'name') AS names
    FROM colonies t
    CROSS JOIN LATERAL jsonb_object_keys(COALESCE(NULLIF(t.doc->'trusted_colonies', 'null'::jsonb), '{}'::jsonb)) AS k
    JOIN colonies p ON p.id = k
    GROUP BY t.id
) n
WHERE c.id = n.id;

-- Messages that cannot be applied yet. `json`, not `jsonb`: see 001_init.sql.
CREATE TABLE held_messages (
    ord          bigserial PRIMARY KEY,
    colony_id    text NOT NULL REFERENCES colonies (id),
    envelope_id  text NOT NULL,
    doc          json NOT NULL,
    UNIQUE (colony_id, envelope_id)
);
