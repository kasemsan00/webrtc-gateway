-- +goose Up
CREATE TABLE gateway_keyframe_policy (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    mode text NOT NULL DEFAULT 'fixed2' CHECK (mode IN ('fixed2','fixed5','adaptive')),
    revision bigint NOT NULL DEFAULT 1
);
INSERT INTO gateway_keyframe_policy DEFAULT VALUES;
-- +goose Down
DROP TABLE gateway_keyframe_policy;
