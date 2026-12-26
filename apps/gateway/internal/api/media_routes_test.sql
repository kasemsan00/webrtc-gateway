-- Isolated regression fixtures. Run against the isolated migrated lab database.
BEGIN;
DO $$
DECLARE inv jsonb:='[{"ip":"192.0.2.1","role":"pbx","name":"PBX","start":10000,"end":19999},{"ip":"192.0.2.1","role":"relay","name":"Relay","start":30000,"end":39999}]';
p text:='192.0.2.1:12000'; r text:='192.0.2.1:30000';
BEGIN
 ASSERT k2_peer_sdp(E'c=IN IP4 192.0.2.1\r\nm=audio 12000 RTP/AVP 0\r\nm=video 30000 RTP/AVPF 96','audio')=p;
 ASSERT k2_peer_sdp(E'c=IN IP4 192.0.2.1\nm=video 0 RTP/AVP 0','video') IS NULL;
 ASSERT k2_peer_sdp(E'c=IN IP4 192.0.2.1\nm=audio 1 RTP/AVP 0\nm=video 123 RTP/AVP 96\nc=IN IP6 2001:db8::a','video')='[2001:db8::a]:123';
 ASSERT k2_media_track(p,p,p,'direct',inv,false)->>'confidence'='Verified';
 ASSERT k2_media_track(p,p,p,'pbx',inv,false)->>'route'='pbx';
 ASSERT k2_media_track(r,r,r,'relay',inv,false)->>'confidence'='Verified';
 ASSERT k2_media_track(r,r,r,'direct',inv,false)->>'route'='conflict';
 ASSERT k2_media_track(p,r,r,NULL,inv,false)->>'route'='conflict';
 ASSERT k2_media_track(p,p,p,NULL,'[]',true)->>'route'='matched';
 ASSERT k2_media_track(p,NULL,NULL,NULL,'[]',true)->>'route'='pbxsdp';
 ASSERT k2_media_track(p,p,p,NULL,inv,false)->>'route'='pbxpeer';
 ASSERT k2_media_track(r,r,r,NULL,inv,false)->>'route'='relay';
 ASSERT k2_media_evidence('none','outbound','sip_sdp_negotiation_failed',true,NULL,NULL,'488')->>'route'='failed';
 ASSERT k2_media_evidence('none','outbound',NULL,false,NULL,NULL,NULL)->>'route'='detecting';
 ASSERT k2_media_evidence('none','outbound','sip_invite_auth_failed',true,NULL,NULL,NULL)->>'route'='nomedia';
 ASSERT k2_media_evidence('none','inbound','sip_cancel_received',true,NULL,NULL,NULL)->>'route'='nomedia';
 ASSERT k2_media_evidence('none','inbound','ws_hangup',true,NULL,NULL,NULL)->>'route'='unknown';
 INSERT INTO call_sessions(session_id,direction,end_reason,ended_at,meta) VALUES ('test-in','inbound',NULL,now(),'{}'),('test-out','outbound',NULL,now(),'{}');
 INSERT INTO call_payloads(session_id,kind,body_text,ts) VALUES ('test-in','sip_sdp_offer',E's=Asterisk PBX 15\nc=IN IP4 192.0.2.1\nm=audio 12000 RTP/AVP 0',now()),('test-out','sip_sdp_answer',E'c=IN IP4 192.0.2.1\nm=audio 12000 RTP/AVP 0\nm=video 30000 RTP/AVP 96',now());
 ASSERT (SELECT filter_route='pbxsdp' FROM k2_session_routes WHERE session_id='test-in');
 UPDATE gateway_media_inventory SET entries=inv;
 ASSERT (SELECT filter_route='mixed' FROM k2_session_routes WHERE session_id='test-out');
 ASSERT NOT EXISTS (SELECT FROM k2_session_routes WHERE filter_route IS DISTINCT FROM evidence->>'route');
 -- A short call with a terminal-only path and a connected call must both
 -- remain searchable before the worker has started.
 INSERT INTO call_sessions(session_id,direction,ended_at) VALUES
 ('short','outbound',now()-interval '1 minute'),('running','outbound',NULL);
 INSERT INTO call_stats(session_id,data) VALUES ('short',jsonb_build_object(
    'terminalPath',true,'rtpPath',jsonb_build_object('peer',jsonb_build_array(p,r),'dest',jsonb_build_array(p,r))));
 ASSERT (SELECT filter_route='mixed' FROM k2_route_listing WHERE session_id='short');
 ASSERT k2_refresh_route_summaries(1)=1;
 ASSERT k2_refresh_route_summaries(20)=0;
 ASSERT (SELECT media_summary IS NULL FROM call_sessions WHERE session_id='running');
 ASSERT (SELECT media_summary::text NOT LIKE '%192.0.2.1%' AND media_summary->>'route'='mixed' FROM call_sessions WHERE session_id='short');
 UPDATE gateway_media_inventory SET entries='[]',revision=revision+1;
 ASSERT (SELECT filter_route='peer' FROM k2_route_listing WHERE session_id='short');
 ASSERT k2_refresh_route_summaries(20)=1;
 UPDATE call_sessions SET end_reason='sip_sdp_negotiation_failed',meta='{"sipCode":488}' WHERE session_id='short';
 ASSERT (SELECT media_rev=0 FROM call_sessions WHERE session_id='short');
 ASSERT (SELECT filter_route='failed' FROM k2_route_listing WHERE session_id='short');
 ASSERT k2_refresh_route_summaries(20)=1;
 ASSERT (SELECT media_summary->>'code'='488' FROM call_sessions WHERE session_id='short');
 INSERT INTO call_stats(session_id,ts,data) VALUES ('short',now()-interval '45 seconds','{"rtpPath":{"peer":["192.0.2.1:12000",""]}}');
 ASSERT (SELECT media_rev=0 FROM call_sessions WHERE session_id='short');
 ASSERT k2_refresh_route_summaries(20)=1;
 UPDATE call_sessions SET ended_at=now()-interval '1 minute' WHERE session_id='test-in';
 ASSERT k2_refresh_route_summaries(20)=1;
 INSERT INTO sip_call_profiles(session_id,configured,audio,video,requested,actual) VALUES ('test-in','AVP','AVP','','auto','direct');
 ASSERT (SELECT filter_route='direct' FROM k2_route_listing WHERE session_id='test-in');
 ASSERT k2_refresh_route_summaries(20)=1;
 ASSERT NOT EXISTS (SELECT FROM k2_route_listing l JOIN k2_session_routes d USING(session_id)
     WHERE l.filter_route IS DISTINCT FROM d.evidence->>'route');
 DELETE FROM sip_call_profiles WHERE session_id='test-in';
 ASSERT (SELECT evidence->>'route'='direct' AND evidence->>'retained'='true' AND NOT evidence ? 'src' FROM k2_route_details WHERE session_id='test-in');
END $$;
ROLLBACK;
