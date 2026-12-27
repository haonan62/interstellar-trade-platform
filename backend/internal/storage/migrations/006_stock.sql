-- Goods a colony keeps books of. Rows of their own, like accounts: the colony
-- document is rewritten by almost every trade and must not grow with the users.
CREATE TABLE asset_types (
    colony_id        text   NOT NULL REFERENCES colonies (id), -- whose books
    origin_colony_id text   NOT NULL,                          -- may live on another server
    code             text   NOT NULL,
    name             text   NOT NULL,
    unit             text   NOT NULL,
    added            bigint NOT NULL CHECK (added >= 0),
    removed          bigint NOT NULL CHECK (removed >= 0),
    received         bigint NOT NULL CHECK (received >= 0),
    sent             bigint NOT NULL CHECK (sent >= 0),
    locked           bigint NOT NULL CHECK (locked >= 0),      -- for offers
    colony_held      bigint NOT NULL CHECK (colony_held >= 0), -- waiting to be assigned
    created_at       text   NOT NULL,
    PRIMARY KEY (colony_id, origin_colony_id, code),
    CHECK (locked + colony_held <= added - removed + received - sent)
);

CREATE TABLE stock (
    colony_id        text   NOT NULL,
    user_id          text   NOT NULL REFERENCES users (id),
    origin_colony_id text   NOT NULL,
    code             text   NOT NULL,
    quantity         bigint NOT NULL CHECK (quantity >= 0),
    PRIMARY KEY (colony_id, user_id, origin_colony_id, code),
    FOREIGN KEY (colony_id, origin_colony_id, code) REFERENCES asset_types (colony_id, origin_colony_id, code)
);

-- For the sweep that releases the goods of expired offers.
CREATE INDEX trade_records_locked_idx ON trade_records ((doc->>'settle_by')) WHERE status = 'expired' AND doc->'goods_locked' = 'true';
