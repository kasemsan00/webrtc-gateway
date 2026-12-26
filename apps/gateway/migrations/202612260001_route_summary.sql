-- +goose Up
-- The summary is deliberately address-free. Only the existing SDP and
-- retention-managed rtpPath samples are allowed to contain endpoint addresses.
ALTER TABLE call_sessions
  ADD COLUMN media_rev bigint NOT NULL DEFAULT 0,
  ADD COLUMN media_summary jsonb;

-- An inventory change bumps the revision once. No synchronous mass update in PUT.
-- Index both the normal equality branch and the small stale/active tail.
CREATE INDEX idx_sessions_media_rev_route ON call_sessions
  (media_rev, (media_summary->>'route'), created_at DESC, session_id);

-- +goose StatementBegin
CREATE FUNCTION k2_route_brief(e jsonb) RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT jsonb_strip_nulls(jsonb_build_object(
    'route', e->'route', 'confidence', e->'confidence', 'code', e->'code',
    'asterisk', e->'asterisk',
    'audio', CASE WHEN e ? 'audio' THEN jsonb_build_object(
       'route', e#>'{audio,route}', 'confidence', e#>'{audio,confidence}', 'same', e#>'{audio,same}') END,
    'video', CASE WHEN e ? 'video' THEN jsonb_build_object(
       'route', e#>'{video,route}', 'confidence', e#>'{video,confidence}', 'same', e#>'{video,same}') END
 ))
$$;
-- +goose StatementEnd

-- Only refresh settled calls, after the independent async queues have drained.
-- Concurrent instances can share the work without waiting for call writers.
-- +goose StatementBegin
CREATE FUNCTION k2_refresh_route_summaries(batch_size integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE rev bigint; n integer;
BEGIN
 SELECT revision INTO rev FROM gateway_media_inventory WHERE singleton;
 WITH todo AS MATERIALIZED (
   SELECT c.session_id,c.direction,c.end_reason,c.meta->>'sipCode' code
   FROM call_sessions c
   WHERE c.media_rev < rev AND c.ended_at < now() - interval '15 seconds'
   ORDER BY c.media_rev, c.media_summary->>'route', c.created_at DESC, c.session_id
   LIMIT greatest(1,least(batch_size,256)) FOR UPDATE OF c SKIP LOCKED
 )
 UPDATE call_sessions c SET media_rev=rev,
   media_summary=k2_route_brief(k2_media_evidence(t.session_id,t.direction,t.end_reason,true,p.requested,p.actual,t.code))
 FROM todo t LEFT JOIN sip_call_profiles p USING(session_id)
 WHERE c.session_id=t.session_id;
 GET DIAGNOSTICS n = ROW_COUNT;
 RETURN n;
END $$;
-- +goose StatementEnd

-- Late changes to the identity of the call or its final SIP result make a cached
-- decision stale. A maintenance-only UPDATE does not fire this trigger.
-- +goose StatementBegin
CREATE FUNCTION k2_clear_route_summary() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.media_rev:=0;
 NEW.media_summary:=NULL;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER clear_route_summary BEFORE UPDATE OF direction, end_reason, ended_at, meta ON call_sessions
 FOR EACH ROW WHEN (OLD.media_rev>0 AND
 (OLD.direction,OLD.end_reason,OLD.ended_at,OLD.meta->>'sipCode') IS DISTINCT FROM
 (NEW.direction,NEW.end_reason,NEW.ended_at,NEW.meta->>'sipCode')) EXECUTE FUNCTION k2_clear_route_summary();

-- Keep the pending branch at revision zero indexable even on large databases.
-- The last arm is enabled only during a rebuild, using an index-min check.
-- Selecting directly from the disjoint arms lets pagination avoid constructing
-- and deduplicating an ID set for every matching session.
CREATE VIEW k2_route_listing AS
 SELECT cs.*,cs.media_summary AS evidence,cs.media_summary->>'route' AS filter_route
 FROM call_sessions cs WHERE cs.media_rev=(SELECT revision FROM gateway_media_inventory WHERE singleton)
 UNION ALL
 SELECT cs.*,
    k2_route_brief(k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,
      p.requested,p.actual,cs.meta->>'sipCode')) AS evidence,
    k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,
      p.requested,p.actual,cs.meta->>'sipCode')->>'route' AS filter_route
 FROM call_sessions cs LEFT JOIN sip_call_profiles p USING(session_id)
 WHERE cs.media_rev=0
 UNION ALL
 SELECT cs.*,
    k2_route_brief(k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,
      p.requested,p.actual,cs.meta->>'sipCode')) AS evidence,
    k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,
      p.requested,p.actual,cs.meta->>'sipCode')->>'route' AS filter_route
 FROM call_sessions cs LEFT JOIN sip_call_profiles p USING(session_id)
 WHERE cs.media_rev>0 AND cs.media_rev < (SELECT revision FROM gateway_media_inventory WHERE singleton)
   AND (SELECT min(media_rev) FROM call_sessions WHERE media_rev>0)
       < (SELECT revision FROM gateway_media_inventory WHERE singleton);

-- Late inserts are unusual. A delayed async record must make a previously
-- settled summary eligible for repair. No per-packet trigger is involved.
-- +goose StatementBegin
CREATE FUNCTION k2_late_route_input() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE call_sessions SET media_summary=NULL,media_rev=0
 WHERE session_id=NEW.session_id AND media_rev>0;
 RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER late_route_profile AFTER INSERT ON sip_call_profiles
 FOR EACH ROW EXECUTE FUNCTION k2_late_route_input();
CREATE TRIGGER late_route_sdp AFTER INSERT ON call_payloads
 FOR EACH ROW WHEN (NEW.kind IN ('sip_sdp_offer','sip_sdp_answer')
 AND NEW.ts < statement_timestamp()-interval '10 seconds')
 EXECUTE FUNCTION k2_late_route_input();
CREATE TRIGGER late_route_sample AFTER INSERT ON call_stats
 FOR EACH ROW WHEN (NEW.ts < statement_timestamp()-interval '10 seconds'
 AND NEW.data ? 'rtpPath') EXECUTE FUNCTION k2_late_route_input();

-- A retention job can remove the original path, payload or report after the
-- summary is stored. Keep its label without resurrecting expired addresses.
-- +goose StatementBegin
CREATE FUNCTION k2_route_review(brief jsonb, raw_data jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
 IF brief IS NOT NULL AND brief IS DISTINCT FROM k2_route_brief(raw_data) THEN
    RETURN brief || '{"retained":true}'::jsonb;
 END IF;
 RETURN raw_data;
END $$;
-- +goose StatementEnd
CREATE VIEW k2_route_details AS
 SELECT r.session_id,r.configured,r.audio,r.video,r.requested,r.actual,r.reason,
   k2_route_review(CASE WHEN c.media_rev=(SELECT revision FROM gateway_media_inventory WHERE singleton)
                  THEN c.media_summary END,r.evidence) AS evidence
 FROM k2_session_routes r JOIN call_sessions c USING(session_id);

-- +goose Down
DROP VIEW k2_route_details;
DROP FUNCTION k2_route_review(jsonb,jsonb);
DROP TRIGGER late_route_sample ON call_stats;
DROP TRIGGER late_route_sdp ON call_payloads;
DROP TRIGGER late_route_profile ON sip_call_profiles;
DROP FUNCTION k2_late_route_input();
DROP VIEW k2_route_listing;
DROP TRIGGER clear_route_summary ON call_sessions;
DROP FUNCTION k2_clear_route_summary();
DROP FUNCTION k2_refresh_route_summaries(integer);
DROP FUNCTION k2_route_brief(jsonb);
DROP INDEX idx_sessions_media_rev_route;
ALTER TABLE call_sessions DROP COLUMN media_summary, DROP COLUMN media_rev;
