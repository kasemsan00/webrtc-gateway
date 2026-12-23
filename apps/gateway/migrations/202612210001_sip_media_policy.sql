-- +goose Up
CREATE TABLE sip_server_media_policies (
 domain text NOT NULL, port integer NOT NULL CHECK(port BETWEEN 1 AND 65535),
 transport text NOT NULL, profile text NOT NULL CHECK(profile IN ('inherit','avp','avpf')),
 version bigint NOT NULL, PRIMARY KEY(domain,port,transport)
);
CREATE TABLE sip_media_audit (
 revision bigserial PRIMARY KEY, domain text NOT NULL, port integer NOT NULL, transport text NOT NULL,
 previous text NOT NULL, profile text NOT NULL, actor text NOT NULL, affected integer NOT NULL,
 changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sip_media_nodes (node text PRIMARY KEY, revision bigint NOT NULL, seen timestamptz NOT NULL);
CREATE TABLE sip_call_profiles (session_id text PRIMARY KEY, configured text NOT NULL, audio text NOT NULL, video text NOT NULL, created_at timestamptz DEFAULT now());
CREATE INDEX sip_call_profiles_created ON sip_call_profiles(created_at);
-- +goose Down
DROP TABLE sip_call_profiles,sip_media_nodes,sip_media_audit,sip_server_media_policies;
