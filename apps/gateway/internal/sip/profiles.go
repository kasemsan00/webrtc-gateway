package sip

import (
	"github.com/emiago/sipgo/sip"
	"os"
	"strconv"
	"strings"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/session"
)

func ForcedAVP() bool {
	switch strings.ToLower(os.Getenv("SIP_FORCE_AVP")) {
	case "1", "true", "yes":
		return true
	}
	return false
}
func (s *Server) Profile(rule string) string {
	return effectiveProfile(s.config, rule)
}

// REGISTER and INVITE must agree even when the endpoint inherits an override.
func effectiveProfile(cfg config.SIPConfig, rule string) string {
	if ForcedAVP() {
		return "AVP"
	}
	if rule == "avpf" || rule == "avp" {
		return strings.ToUpper(rule)
	}
	a, v := cfg.AudioUseAVPF, cfg.VideoUseAVPF
	switch {
	case a && v:
		return "AVPF"
	case a:
		return "Audio AVPF"
	case v:
		return "Video AVPF"
	}
	return "AVP"
}
func (s *Server) dialogProfile(sess *session.Session) string {
	if p := sess.PinRTP(""); p != "" {
		return p
	}
	mode, _, id, _, _, _, _ := sess.GetSIPAuthContext()
	if mode == "trunk" && id > 0 {
		if p, e := s.resolveSessionSIPParams(sess); e == nil {
			k := policy.Endpoint(p.Domain, p.Port, p.Transport)
			return sess.PinRTP(s.Profile(s.MediaPolicies.View().Rule(k).Profile))
		}
	}
	return sess.PinRTP(s.Profile("inherit"))
}
func (s *Server) trunkRule(sess *session.Session) policy.Rule {
	mode, _, _, _, _, _, _ := sess.GetSIPAuthContext()
	if mode == "trunk" {
		if p, e := s.resolveSessionSIPParams(sess); e == nil {
			return s.MediaPolicies.View().Rule(policy.Endpoint(p.Domain, p.Port, p.Transport))
		}
	}
	return policy.Rule{}
}
func addRouting(req *sip.Request, r policy.Rule, effective string) {
	switch r.Routing {
	case "k2-auto", "k2-relay", "k2-inherit":
	default:
		return
	}
	// Do not advertise a uniform RTP profile for mixed audio/video settings.
	if effective != "AVP" && effective != "AVPF" {
		effective = "mixed"
	}
	req.AppendHeader(sip.NewHeader("X-K2-RTP-Profile", effective))
	req.AppendHeader(sip.NewHeader("X-K2-Media-Route", strings.TrimPrefix(r.Routing, "k2-")))
	req.AppendHeader(sip.NewHeader("X-K2-Policy-Version", strconv.FormatInt(r.Version, 10)))
}
func (s *Server) recordProfile(sess *session.Session, body string, sent *sip.Request, report interface{ GetHeader(string) sip.Header }) {
	if s.MediaPolicies == nil {
		return
	}
	d := policy.Detail{ID: sess.ID, Configured: s.dialogProfile(sess)}
	rule := s.trunkRule(sess)
	if sent != nil {
		if h := sent.GetHeader("X-K2-Media-Route"); h != nil {
			d.Requested = h.Value()
		}
	} else if strings.HasPrefix(rule.Routing, "k2-") {
		if h := report.GetHeader("X-K2-Media-Route"); h != nil {
			switch h.Value() {
			case "inherit", "auto", "relay":
				d.Requested = h.Value()
			}
		}
	}
	if d.Requested != "" {
		if h := report.GetHeader("X-K2-Actual-Route"); h != nil {
			switch h.Value() {
			case "direct", "relay":
				d.Actual = h.Value()
			}
		}
		if h := report.GetHeader("X-K2-Route-Reason"); h != nil {
			switch h.Value() {
			case "compatible", "policy", "sdp", "local-policy", "unverified":
				d.Reason = h.Value()
			}
		}
		// Store only known details from a K2 report. Keep the old coarse
		// X-K2-Route-Reason on the wire for earlier gateway releases.
		if h := report.GetHeader("X-K2-Route-Detail"); h != nil {
			d.Reason = routeDetail(d.Actual, d.Reason, h.Value())
		}
	} else if rule.Routing == "pbx" {
		d.Requested = "direct PBX"
	}
	d.Audio, d.Video = sipMediaProfiles(body)
	if k2VideoRouting(d) {
		sess.EnableK2VideoRecovery()
	}
	if d.Actual == "direct" && d.Video == "RTP/AVP" && primaryVideoMux(body) {
		sess.UseDirectAVPMux()
	}
	sess.SetPathRoute(d.Actual, d.Requested)
	s.MediaPolicies.Record(d)
}

// Limit profile evidence to the first audio/video m-lines. Never store the
// SDP, addresses or arbitrary transport strings in the event.
func sipMediaProfiles(body string) (audio, video string) {
	for line := range strings.Lines(body) {
		if !strings.HasPrefix(strings.TrimSpace(line), "m=") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		v := fields[2]
		if v != "RTP/AVPF" && v != "RTP/AVP" {
			v = "Other"
		}
		if fields[1] == "0" {
			v = "Rejected"
		}
		if fields[0] == "m=audio" && audio == "" {
			audio = v
		}
		if fields[0] == "m=video" && video == "" {
			video = v
		}
	}
	return audio, video
}

// A rejected offer has no negotiated profile or confirmed media route.
// Describe what this INVITE actually sent, even if a policy changed in flight.
func inviteFailureData(status int, reason string, req *sip.Request) map[string]any {
	data := map[string]any{"reason": reason}
	if req == nil || inviteFailureEvent(status) != "sip_sdp_negotiation_failed" {
		return data
	}
	audio, video := sipMediaProfiles(string(req.Body()))
	if audio != "" {
		data["offeredAudioProfile"] = audio
	}
	if video != "" {
		data["offeredVideoProfile"] = video
	}
	if h := req.GetHeader("X-K2-Media-Route"); h != nil {
		switch v := h.Value(); v {
		case "auto", "relay", "inherit":
			data["requestedMediaRoute"] = v
		}
	}
	return data
}

// The PBX leg can send browser RTX into the same bridge as a K2 leg.
// Standard SIP and peers that supplied no route report keep the old path.
func k2VideoRouting(d policy.Detail) bool {
	if d.Video != "RTP/AVP" && d.Video != "RTP/AVPF" {
		return false
	}
	return d.Requested == "direct PBX" || (d.Requested != "" && (d.Actual == "direct" || d.Actual == "relay"))
}

func routeDetail(actual, reason, detail string) string {
	if actual == "direct" && reason == "compatible" && detail == "loopback_rewritten" {
		return detail
	}
	if actual == "relay" && reason == "sdp" {
		switch detail {
		case "profile_mismatch", "profile_missing", "profile_changed", "media_ip_mismatch", "media_port_out_of_range", "rtcp_mux_missing", "codec_incompatible", "unsupported_media", "rewrite_failed":
			return detail
		}
	}
	return reason
}

func primaryVideoMux(body string) bool {
	var section primarySDPSectionTracker
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if media, _ := section.observe(line); media == "video" && line == "a=rtcp-mux" {
			return true
		}
	}
	return false
}
