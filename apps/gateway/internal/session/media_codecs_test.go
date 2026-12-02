package session

import "testing"

func TestMediaCodecsResolutionAndNormalization(t *testing.T) {
	t.Run("prefers observed WebRTC track codecs", func(t *testing.T) {
		sess := &Session{SIPOpusPT: 111, SIPVideoPT: 96}
		sess.SetMediaCodec("audio", "audio/pcmu")
		sess.SetMediaCodec("video", "video/H264")

		audio, video := sess.GetMediaCodecs()
		if audio != "PCMU" || video != "H264" {
			t.Fatalf("got (%q, %q), want (PCMU, H264)", audio, video)
		}

		snap := sess.Snapshot()
		if snap.AudioCodec != "PCMU" || snap.VideoCodec != "H264" {
			t.Fatalf("snapshot got (%q, %q), want (PCMU, H264)", snap.AudioCodec, snap.VideoCodec)
		}
	})

	t.Run("falls back to SIP payload types when tracks not yet observed", func(t *testing.T) {
		sess := &Session{SIPOpusPT: 107, SIPVideoPT: 99}
		audio, video := sess.GetMediaCodecs()
		if audio != "Opus" || video != "H264" {
			t.Fatalf("got (%q, %q), want (Opus, H264)", audio, video)
		}
	})

	t.Run("audio-only session omits video codec", func(t *testing.T) {
		sess := &Session{SIPOpusPT: 111}
		sess.SetMediaCodec("audio", "audio/opus")
		audio, video := sess.GetMediaCodecs()
		if audio != "Opus" || video != "" {
			t.Fatalf("got (%q, %q), want (Opus, empty)", audio, video)
		}
	})

	t.Run("normalizes unknown and empty mime types", func(t *testing.T) {
		if got := normalizeCodecName(" video/VP9 "); got != "VP9" {
			t.Fatalf("VP9 normalization got %q", got)
		}
		if got := normalizeCodecName("audio/custom-x"); got != "custom-x" {
			t.Fatalf("custom codec normalization got %q", got)
		}
		if got := normalizeCodecName("   "); got != "" {
			t.Fatalf("empty normalization got %q", got)
		}
		sess := &Session{}
		sess.SetMediaCodec("audio", "")
		audio, video := sess.GetMediaCodecs()
		if audio != "" || video != "" {
			t.Fatalf("expected empty codecs, got (%q, %q)", audio, video)
		}
	})
}
