-- +goose Up
ALTER TABLE sip_server_media_policies ADD COLUMN routing text NOT NULL DEFAULT 'standard' CHECK (routing IN ('standard','pbx','k2-inherit','k2-auto','k2-relay'));
ALTER TABLE sip_media_audit ADD COLUMN previous_route text NOT NULL DEFAULT 'standard', ADD COLUMN routing text NOT NULL DEFAULT 'standard';
ALTER TABLE sip_call_profiles ADD COLUMN requested text NOT NULL DEFAULT '', ADD COLUMN actual text NOT NULL DEFAULT '', ADD COLUMN reason text NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE sip_call_profiles DROP COLUMN requested, DROP COLUMN actual, DROP COLUMN reason;
ALTER TABLE sip_media_audit DROP COLUMN previous_route, DROP COLUMN routing;
ALTER TABLE sip_server_media_policies DROP COLUMN routing;
