package session

// ClientInfo is diagnostic metadata only. Never use it for authentication or routing.
type ClientInfo struct {
	ClientPlatform string `json:"clientPlatform,omitempty"`
	ClientOS       string `json:"clientOS,omitempty"`
	ClientVersion  string `json:"clientVersion,omitempty"`
	ClientInferred bool   `json:"clientInferred,omitempty"`
}

func (s *Session) SetClientInfo(info ClientInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clientInfo.ClientPlatform == "" || (s.clientInfo.ClientInferred && !info.ClientInferred && info.ClientPlatform != "") {
		s.clientInfo = info
	}
}

func (s *Session) ClientInfo() ClientInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.clientInfo
}

func (c ClientInfo) AddToMeta(m map[string]any) {
	if c.ClientPlatform == "" {
		return
	}
	m["clientPlatform"] = c.ClientPlatform
	if c.ClientOS != "" {
		m["clientOS"] = c.ClientOS
	}
	if c.ClientVersion != "" {
		m["clientVersion"] = c.ClientVersion
	}
	if c.ClientInferred {
		m["clientInferred"] = true
	}
}

func ClientInfoFromMeta(m map[string]any) (c ClientInfo) {
	c.ClientPlatform, _ = m["clientPlatform"].(string)
	c.ClientOS, _ = m["clientOS"].(string)
	c.ClientVersion, _ = m["clientVersion"].(string)
	c.ClientInferred, _ = m["clientInferred"].(bool)
	return
}
