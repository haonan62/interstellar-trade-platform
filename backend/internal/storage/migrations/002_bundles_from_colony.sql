-- Listing a colony's exported bundles (GET /relay/bundles) filters on the source.
CREATE INDEX bundles_from_colony_idx ON bundles ((doc->>'from_colony_id'));
