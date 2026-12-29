-- +goose Up
-- Keep saved lists intact for an administrator choosing manual operation.
-- Automatic mode ignores every rule, including rows from previous releases.
ALTER TABLE gateway_queue_numbers
    ADD COLUMN detection text NOT NULL DEFAULT 'automatic' CHECK (detection IN ('automatic', 'manual', 'disabled')),
    ADD COLUMN video_timing boolean NOT NULL DEFAULT true,
    ADD COLUMN adaptive_audio boolean NOT NULL DEFAULT true,
    ADD COLUMN agent_keyframe boolean NOT NULL DEFAULT true,
    ADD COLUMN monitor boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE gateway_queue_numbers
    DROP COLUMN monitor, DROP COLUMN agent_keyframe, DROP COLUMN adaptive_audio,
    DROP COLUMN video_timing, DROP COLUMN detection;
