-- +goose Up
CREATE TABLE gateway_bandwidth_policy (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 revision bigint NOT NULL DEFAULT 1,
 settings jsonb
);
INSERT INTO gateway_bandwidth_policy DEFAULT VALUES;
-- +goose Down
DROP TABLE gateway_bandwidth_policy;
