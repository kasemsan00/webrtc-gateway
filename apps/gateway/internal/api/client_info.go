package api

import (
	"net/http"
	"regexp"
	"strings"

	"webrtc-sip-gateway/internal/session"
)

var clientVersionPattern = regexp.MustCompile("^[0-9][0-9A-Za-z.+_-]{0,39}$")

func safeClientVersion(v string) string {
	if clientVersionPattern.MatchString(v) {
		return v
	}
	return ""
}

func mobileInfo(platform, version string) session.ClientInfo {
	return session.ClientInfo{ClientPlatform: platform, ClientOS: platform, ClientVersion: safeClientVersion(version)}
}

func declaredInfo(platform, os, version string) session.ClientInfo {
	platform = strings.ToLower(strings.TrimSpace(platform))
	switch platform {
	case "ios", "android":
		return mobileInfo(platform, version)
	case "web", "electron", "rust":
	default:
		return session.ClientInfo{}
	}
	os = strings.ToLower(os)
	switch os {
	case "windows", "macos", "linux", "android", "ios":
	default:
		os = ""
	}
	return session.ClientInfo{ClientPlatform: platform, ClientOS: os, ClientVersion: safeClientVersion(version)}
}

func requestClientInfo(r *http.Request) session.ClientInfo {
	q := r.URL.Query()
	if p, ok := normalizeDevicePlatform(q.Get("devicePlatform")); ok && p != "" {
		return mobileInfo(p, q.Get("clientVersion"))
	}
	if c := declaredInfo(q.Get("clientPlatform"), q.Get("clientOS"), q.Get("clientVersion")); c.ClientPlatform != "" {
		return c
	}
	ua := strings.ToLower(r.UserAgent())
	c := session.ClientInfo{ClientInferred: true}
	switch {
	case strings.Contains(ua, "electron/"):
		c.ClientPlatform = "electron"
	case strings.Contains(ua, "mozilla/") && (strings.Contains(ua, "applewebkit/") || strings.Contains(ua, "firefox/")):
		c.ClientPlatform = "web"
	default:
		return session.ClientInfo{}
	}
	switch {
	case strings.Contains(ua, "android"):
		c.ClientOS = "android"
	case strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad"):
		c.ClientOS = "ios"
	case strings.Contains(ua, "windows nt"):
		c.ClientOS = "windows"
	case strings.Contains(ua, "macintosh"):
		c.ClientOS = "macos"
	case strings.Contains(ua, "linux"):
		c.ClientOS = "linux"
	}
	return c
}

func (c *WSClient) applyAgentInfo(m WSMessage) {
	if info := declaredInfo(m.ClientPlatform, m.ClientOS, m.ClientVersion); info.ClientPlatform != "" {
		c.clientInfo = info
	} else if c.clientInfo.ClientPlatform == "" && c.legacyNative && m.DesktopResume && m.MultiVideo && m.SFUVideo && m.FastDialV1 && m.ScreenRecoveryV1 {
		// Older native Rust builds send this capability set without browser headers.
		c.clientInfo = session.ClientInfo{ClientPlatform: "rust", ClientInferred: true}
	}
}

// Caller holds s.mu while reading registration metadata.
func (c *WSClient) connectionInfo() session.ClientInfo {
	if c.devicePlatform != "" {
		return mobileInfo(c.devicePlatform, c.clientInfo.ClientVersion)
	}
	return c.clientInfo
}
