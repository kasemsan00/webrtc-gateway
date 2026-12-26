-- +goose Up
-- Only classify failed or cancelled attempts when no report, SDP or RTP survives.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION k2_media_evidence(sid text,dir text,reason text,ended boolean,requested text,actual text,code text)
RETURNS jsonb LANGUAGE plpgsql STABLE AS $$
DECLARE body text; path jsonb; inv jsonb; audio jsonb; video jsonb; hint text; route text; confidence text; ast boolean;
BEGIN
 IF reason='sip_sdp_negotiation_failed' THEN
  RETURN jsonb_build_object('route','failed','code',code,'confidence','Negotiation failed');
 END IF;
 hint:=CASE WHEN actual IN ('direct','relay') THEN actual WHEN requested='direct PBX' THEN 'pbx' END;
 SELECT body_text INTO body FROM call_payloads WHERE session_id=sid AND kind=CASE WHEN dir='outbound' THEN 'sip_sdp_answer' ELSE 'sip_sdp_offer' END ORDER BY ts DESC LIMIT 1;
 -- Avoid a backward scan of the global retention index for each missing session.
 SELECT data->'rtpPath' INTO path FROM call_stats WHERE session_id=sid AND jsonb_exists(data,'rtpPath') ORDER BY ts DESC LIMIT 1;
 SELECT entries INTO inv FROM gateway_media_inventory;
 ast:=coalesce(body ~ '(^|\n)s=Asterisk PBX([ /]|$)',false);
 audio:=k2_media_track(k2_peer_sdp(body,'audio'),path#>>'{peer,0}',path#>>'{dest,0}',hint,inv,ast);
 video:=k2_media_track(k2_peer_sdp(body,'video'),path#>>'{peer,1}',path#>>'{dest,1}',hint,inv,ast);
 route:=coalesce(audio->>'route',video->>'route',hint);
 confidence:=coalesce(audio->>'confidence',video->>'confidence');
 IF 'conflict' IN (audio->>'route',video->>'route') THEN route:='conflict'; confidence:='Conflict';
 ELSIF audio IS NOT NULL AND video IS NOT NULL THEN
  IF audio->>'route'<>video->>'route' THEN
   IF audio->>'route' IN ('relay','pbxpeer','proxy') AND video->>'route' IN ('relay','pbxpeer','proxy') THEN route:='mixed';
   ELSE route:='partial'; END IF;
  END IF;
  IF audio->>'confidence'<>video->>'confidence' THEN confidence:='Per track'; END IF;
 END IF;
 IF route IS NULL THEN
  route:=CASE WHEN NOT ended THEN 'detecting' WHEN reason IN ('sip_busy','sip_not_found','sip_declined','sip_cancelled','sip_timeout',
      'caller_cancelled','outgoing_cancelled','sip_cancel_sent','sip_cancel_received','sip_cancel_pre_invite',
      'sip_invite_auth_failed','sip_invite_auth_rejected','sip_invite_failed','sip_invite_timeout',
      'sip_invite_transport_failed','sip_invite_transaction_error','sip_rejected') OR code ~ '^[456][0-9]{2}$' THEN 'nomedia' ELSE 'unknown' END;
 END IF;
 RETURN jsonb_strip_nulls(jsonb_build_object('route',route,'confidence',coalesce(confidence,CASE WHEN hint='pbx' THEN 'Configured' WHEN hint IS NOT NULL THEN 'Reported' END),'audio',audio,'video',video,'asterisk',ast));
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION k2_media_evidence(sid text,dir text,reason text,ended boolean,requested text,actual text,code text)
RETURNS jsonb LANGUAGE plpgsql STABLE AS $$
DECLARE body text; path jsonb; inv jsonb; audio jsonb; video jsonb; hint text; route text; confidence text; ast boolean;
BEGIN
 IF reason='sip_sdp_negotiation_failed' THEN
  RETURN jsonb_build_object('route','failed','code',code,'confidence','Negotiation failed');
 END IF;
 hint:=CASE WHEN actual IN ('direct','relay') THEN actual WHEN requested='direct PBX' THEN 'pbx' END;
 SELECT body_text INTO body FROM call_payloads WHERE session_id=sid AND kind=CASE WHEN dir='outbound' THEN 'sip_sdp_answer' ELSE 'sip_sdp_offer' END ORDER BY ts DESC LIMIT 1;
 -- Avoid a backward scan of the global retention index for each missing session.
 SELECT data->'rtpPath' INTO path FROM call_stats WHERE session_id=sid AND jsonb_exists(data,'rtpPath') ORDER BY ts DESC LIMIT 1;
 SELECT entries INTO inv FROM gateway_media_inventory;
 ast:=coalesce(body ~ '(^|\n)s=Asterisk PBX([ /]|$)',false);
 audio:=k2_media_track(k2_peer_sdp(body,'audio'),path#>>'{peer,0}',path#>>'{dest,0}',hint,inv,ast);
 video:=k2_media_track(k2_peer_sdp(body,'video'),path#>>'{peer,1}',path#>>'{dest,1}',hint,inv,ast);
 route:=coalesce(audio->>'route',video->>'route',hint);
 confidence:=coalesce(audio->>'confidence',video->>'confidence');
 IF 'conflict' IN (audio->>'route',video->>'route') THEN route:='conflict'; confidence:='Conflict';
 ELSIF audio IS NOT NULL AND video IS NOT NULL THEN
  IF audio->>'route'<>video->>'route' THEN
   IF audio->>'route' IN ('relay','pbxpeer','proxy') AND video->>'route' IN ('relay','pbxpeer','proxy') THEN route:='mixed';
   ELSE route:='partial'; END IF;
  END IF;
  IF audio->>'confidence'<>video->>'confidence' THEN confidence:='Per track'; END IF;
 END IF;
 IF route IS NULL THEN
  route:=CASE WHEN NOT ended THEN 'detecting' WHEN reason IN ('sip_busy','sip_not_found','sip_declined','sip_cancelled','sip_timeout') OR code ~ '^[456][0-9]{2}$' THEN 'nomedia' ELSE 'unknown' END;
 END IF;
 RETURN jsonb_strip_nulls(jsonb_build_object('route',route,'confidence',coalesce(confidence,CASE WHEN hint='pbx' THEN 'Configured' WHEN hint IS NOT NULL THEN 'Reported' END),'audio',audio,'video',video,'asterisk',ast));
END $$;
-- +goose StatementEnd
