-- +goose Up
CREATE TABLE gateway_media_inventory (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 revision bigint NOT NULL DEFAULT 1,
 entries jsonb NOT NULL DEFAULT '[]'
);
INSERT INTO gateway_media_inventory DEFAULT VALUES;

-- Only extract the primary peer for each track. Never expose the raw SDP.
-- +goose StatementBegin
CREATE FUNCTION k2_peer_sdp(body text, kind text) RETURNS text LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE line text; ip text; port text; media boolean:=false; selected boolean:=false;
BEGIN
 FOREACH line IN ARRAY string_to_array(replace(left(body,65536),chr(13),''),chr(10)) LOOP
  IF line LIKE 'm=%' THEN
   EXIT WHEN selected;
   media:=true;
   IF split_part(line,' ',1)='m='||kind THEN
    selected:=true;
    port:=split_part(line,' ',2);
    IF port !~ '^[0-9]{1,5}$' THEN RETURN NULL; END IF;
    IF port::int NOT BETWEEN 1 AND 65535 THEN RETURN NULL; END IF;
   END IF;
  ELSIF (NOT media OR selected) AND line ~ '^c=IN IP[46] ' THEN
   ip:=split_part(line,' ',3);
  END IF;
 END LOOP;
 IF NOT selected OR ip IS NULL OR ip !~ '^[0-9A-Fa-f.:]+$' THEN RETURN NULL; END IF;
 ip:=host(ip::inet);
 IF ip IN ('0.0.0.0','::') THEN RETURN NULL; END IF;
 RETURN CASE WHEN ip LIKE '%:%' THEN '['||ip||']' ELSE ip END||':'||port;
EXCEPTION WHEN invalid_text_representation THEN RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION k2_media_track(sdp text,src text,dst text,reported text,inventory jsonb,asterisk boolean)
RETURNS jsonb LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE ep text; item jsonb; role text; matchrole text; matched text; tag text; route text; confidence text; conflict boolean:=false;
BEGIN
 src:=nullif(src,''); dst:=nullif(dst,'');
 IF src IS NULL AND dst IS NULL AND sdp IS NULL THEN RETURN NULL; END IF;
 IF inventory <> '[]'::jsonb THEN
 FOREACH ep IN ARRAY ARRAY[src,dst,sdp] LOOP
  CONTINUE WHEN ep IS NULL OR ep !~ ':[0-9]{1,5}$';
  FOR item IN SELECT value FROM jsonb_array_elements(inventory) LOOP
   IF item->>'ip'=trim(both '[]' from regexp_replace(ep,':[0-9]+$',''))
   AND substring(ep from ':([0-9]+)$')::int BETWEEN (item->>'start')::int AND (item->>'end')::int THEN
    role:=item->>'role';
    IF matchrole IS NOT NULL AND matchrole<>role THEN conflict:=true; END IF;
    matchrole:=role;
    tag:=item->>'name';
    IF ep=src OR ep=dst THEN matched:=role; END IF;
   END IF;
  END LOOP;
 END LOOP;
 END IF;
 IF (reported IN ('direct','pbx') AND matchrole IN ('relay','proxy')) OR
 (reported='relay' AND matchrole='pbx') THEN conflict:=true; END IF;
 IF conflict THEN route:='conflict'; confidence:='Conflict';
 ELSIF reported IN ('direct','relay','pbx') THEN
  route:=reported;
  confidence:=CASE WHEN matched IS NOT NULL AND src=sdp AND dst=sdp
    AND ((reported='relay' AND matched='relay') OR (reported IN ('direct','pbx') AND matched='pbx')) THEN 'Verified'
    WHEN reported='pbx' THEN 'Configured' ELSE 'Reported' END;
 ELSIF matchrole IS NOT NULL THEN
  route:=CASE WHEN matchrole='pbx' THEN 'pbxpeer' ELSE matchrole END;
  confidence:=CASE WHEN matched IS NULL THEN 'Inferred' ELSE 'Observed' END;
 ELSIF src=sdp OR dst=sdp THEN route:='matched'; confidence:='Observed';
 ELSIF src IS NOT NULL OR dst IS NOT NULL THEN route:='peer'; confidence:='Observed';
 ELSIF asterisk THEN route:='pbxsdp'; confidence:='Inferred';
 ELSE route:='sdp'; confidence:='Inferred';
 END IF;
 RETURN jsonb_strip_nulls(jsonb_build_object('route',route,'confidence',confidence,'name',tag,'sdp',sdp,'src',src,'dst',dst,'same',src=sdp AND dst=sdp));
END $$;
-- +goose StatementEnd

-- One row per session. Read the latest indexed evidence only on admin requests.
-- +goose StatementBegin
CREATE FUNCTION k2_media_evidence(sid text,dir text,reason text,ended boolean,requested text,actual text,code text)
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

CREATE VIEW k2_session_routes AS
SELECT cs.session_id,p.configured,p.audio,p.video,p.requested,p.actual,p.reason,
 k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,p.requested,p.actual,cs.meta->>'sipCode') AS evidence,
 -- A report cannot conflict with an empty inventory. Skip raw lookups for these filters.
 CASE WHEN cs.end_reason='sip_sdp_negotiation_failed' THEN 'failed'
 WHEN (SELECT entries='[]'::jsonb FROM gateway_media_inventory) AND (p.actual IN ('direct','relay') OR p.requested='direct PBX')
 THEN CASE WHEN p.actual IN ('direct','relay') THEN p.actual ELSE 'pbx' END
 ELSE k2_media_evidence(cs.session_id,cs.direction,cs.end_reason,cs.ended_at IS NOT NULL,p.requested,p.actual,cs.meta->>'sipCode')->>'route' END AS filter_route
FROM call_sessions cs LEFT JOIN sip_call_profiles p USING(session_id);
-- +goose Down
DROP VIEW k2_session_routes;
DROP FUNCTION k2_media_evidence(text,text,text,boolean,text,text,text);
DROP FUNCTION k2_media_track(text,text,text,text,jsonb,boolean);
DROP FUNCTION k2_peer_sdp(text,text);
DROP TABLE gateway_media_inventory;
