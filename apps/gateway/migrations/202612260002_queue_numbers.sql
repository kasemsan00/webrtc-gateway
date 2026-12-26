-- +goose Up
CREATE TABLE gateway_queue_numbers (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    rules jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(rules) = 'array' AND jsonb_array_length(rules) <= 256)
);
INSERT INTO gateway_queue_numbers DEFAULT VALUES;

-- +goose Down
DROP TABLE gateway_queue_numbers;
