-- Only the isolated, opt-in route lab creates this marker.
BEGIN;
DO $$ BEGIN IF NOT EXISTS (SELECT FROM route_lab_only WHERE enabled) THEN RAISE EXCEPTION 'not a route lab'; END IF; END $$;
TRUNCATE call_sessions,call_stats,call_payloads,sip_call_profiles;
ALTER TABLE call_sessions ALTER COLUMN from_uri SET DEFAULT '', ALTER COLUMN to_uri SET DEFAULT '', ALTER COLUMN sip_call_id SET DEFAULT '', ALTER COLUMN end_reason SET DEFAULT '', ALTER COLUMN rtp_audio_port SET DEFAULT 0, ALTER COLUMN rtp_video_port SET DEFAULT 0, ALTER COLUMN rtcp_audio_port SET DEFAULT 0, ALTER COLUMN rtcp_video_port SET DEFAULT 0, ALTER COLUMN sip_opus_pt SET DEFAULT 111;
UPDATE gateway_media_inventory SET revision=2,entries='[{"name":"PBX","ip":"192.0.2.1","role":"pbx","start":10000,"end":14999},{"name":"RTPengine","ip":"192.0.2.1","role":"relay","start":15000,"end":19999}]';
INSERT INTO call_sessions(session_id,direction,created_at,ended_at,final_state) SELECT 'closed-'||i,'outbound',now()-interval '1 hour'-i*interval '1 second',now()-interval '10 min','ended' FROM generate_series(1,1780) i;
INSERT INTO call_payloads(session_id,kind,body_text) SELECT 'closed-'||i,'sip_sdp_answer',E'v=0\ns=Asterisk PBX\nc=IN IP4 192.0.2.1\nm=audio 12000 RTP/AVP 111\nm=video 12002 RTP/AVP 102' FROM generate_series(4,1780) i;
INSERT INTO sip_call_profiles(session_id,configured,audio,video,requested,actual) SELECT 'closed-'||i,'AVP','AVP','AVP','auto','direct' FROM generate_series(5,610) i;
DO $$ BEGIN WHILE k2_refresh_route_summaries(256)>0 LOOP END LOOP; END $$;
ANALYZE call_sessions;
ANALYZE call_payloads;
ANALYZE sip_call_profiles;
ANALYZE call_stats;
COMMIT;
