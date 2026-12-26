package logstore

// Shared by the history count, page, platform comparison and dashboard.
// An old ended row without answer evidence cannot prove a connected call.
const outcomeSQL = `CASE
 WHEN cs.ended_at IS NULL AND cs.final_state NOT IN ('failed','ended') THEN 'unverified'
 WHEN NULLIF(cs.meta->>'answeredAt','') IS NOT NULL THEN 'answered'
 WHEN cs.end_reason IN ('caller_cancelled','outgoing_cancelled','sip_cancel_received','sip_cancel_pre_invite','sip_cancel_sent') OR cs.meta->>'decision' IN ('caller_cancelled','outgoing_cancelled') THEN 'cancelled'
 WHEN cs.end_reason IN ('busy','declined','decline') OR cs.meta->>'decision' IN ('busy','decline') OR cs.meta->>'sipCode' IN ('486','600','603') OR cs.meta->>'cause' IN ('busy','declined') THEN 'busy'
 WHEN cs.end_reason IN ('no_answer','timeout','offline') OR cs.meta->>'decision' IN ('no_answer','timeout','offline') OR cs.meta->>'cause'='no_answer' THEN 'no_answer'
 WHEN cs.final_state='failed' OR cs.end_reason IN ('auth_failed','incompatible','sip_sdp_negotiation_failed','sip_invite_auth_rejected','sip_invite_failed','sip_invite_transport_failed','sip_invite_transaction_error','sip_invite_timeout') OR cs.meta->>'sipCode' ~ '^[456][0-9]{2}$' OR cs.meta->>'cause' IN ('auth_failed','incompatible','service_unavailable','failed','not_found','invalid_number','forbidden') THEN 'failed'
 ELSE 'unknown' END`

type ClientCount struct {
	Platform string `json:"platform"`
	Outcome  string `json:"outcome"`
	Count    int    `json:"count"`
	Issues   int    `json:"issues"`
}

const issueSQL = `(cs.meta->>'audioGap'='true' OR cs.meta->>'videoGap'='true' OR cs.meta->>'reconnecting'='true' OR cs.meta->>'highRTT'='true')`
