-- +goose Up
-- Pre-upgrade evidence keeps its existing retention policy.
ALTER TABLE call_stats ADD COLUMN managed_history boolean NOT NULL DEFAULT false;
ALTER TABLE call_stats ALTER COLUMN managed_history SET DEFAULT true;
CREATE INDEX call_stats_managed_ts ON call_stats(ts) WHERE managed_history;

CREATE TABLE call_graph (
  session_id text NOT NULL,
  ts timestamptz NOT NULL,
  step smallint NOT NULL CHECK (step BETWEEN 1 AND 60),
  counters bigint[] NOT NULL,
  rtt double precision,
  path bytea,
  gaps integer NOT NULL DEFAULT 0,
  samples integer NOT NULL DEFAULT 1,
  rtt_min double precision,
  rtt_max double precision,
  rolled boolean NOT NULL DEFAULT false,
  PRIMARY KEY (session_id, ts)
);
CREATE INDEX call_graph_ts ON call_graph(ts);
CREATE INDEX call_graph_raw_ts ON call_graph(ts) WHERE NOT rolled;
CREATE INDEX call_graph_path_ts ON call_graph(ts) WHERE path IS NOT NULL;

-- +goose Down
DROP TABLE call_graph;
ALTER TABLE call_stats DROP COLUMN managed_history;
