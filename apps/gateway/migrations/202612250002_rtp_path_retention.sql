-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_call_stats_rtp_path_ts ON call_stats(ts) WHERE data ? 'rtpPath';
-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS idx_call_stats_rtp_path_ts;
