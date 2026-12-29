package session

import (
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

// Only an opt-in incoming desktop offer may use this path. The answer
// contains a real routable UDP candidate. TURN gathering continues. The
// client binds its engine to the incoming session after setRemoteAnswer,
// so no trickled ICE can be delivered until its explicit accept succeeds.
type AnswerICE struct {
	peer            *webrtc.PeerConnection
	owner           string
	ready           chan struct{}
	pending         chan webrtc.ICECandidateInit
	initial         map[string]struct{}
	closed, claimed bool
}

func (s *Session) PrepareAnswerICE(pc *webrtc.PeerConnection, owner string) *AnswerICE {
	if pc == nil || owner == "" || pc.ICEGatheringState() != webrtc.ICEGatheringStateNew {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if pc != s.PeerConnection || s.State != StateIncoming || s.initialTrickle != nil || s.answerICE != nil {
		return nil
	}
	a := &AnswerICE{peer: pc, owner: owner, ready: make(chan struct{}, 1), pending: make(chan webrtc.ICECandidateInit, maxPendingRemoteICE)}
	s.answerICE = a
	return a
}

// The existing Pion callback owns production. Called under Session.mu.
// Wake-ups coalesce. The SDP remains authoritative for first delivery.
func (a *AnswerICE) observe(c *webrtc.ICECandidate) {
	if a.closed {
		return
	}
	if c == nil {
		a.closed = true
		close(a.pending)
	} else {
		select {
		case a.pending <- c.ToJSON():
		default:
			// A large number of interfaces must not crowd a relay out of the
			// queue. Retain the latest candidate, as with the initial SDP.
			select {
			case <-a.pending:
			default:
			}
			select {
			case a.pending <- c.ToJSON():
			default:
			}
		}
	}
	select {
	case a.ready <- struct{}{}:
	default:
	}
}

// netip.IsGlobalUnicast also accepts documentation, shared and benchmark
// addresses. Never shorten the full gather on that evidence alone.
var excludedAnswerNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func publicAnswerHost(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range excludedAnswerNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func earlyAnswerCandidate(sdp string) bool {
	for line := range strings.SplitSeq(sdp, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "1" || !strings.EqualFold(f[2], "udp") || f[6] != "typ" || (f[7] != "host" && f[7] != "srflx") {
			continue
		}
		port, err := strconv.ParseUint(f[5], 10, 16)
		if err != nil || port == 0 {
			continue
		}
		ip, err := netip.ParseAddr(f[4])
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if publicAnswerHost(ip) {
			return true
		}
	}
	return false
}

// Save the exact candidates sent in the SDP. Use BUNDLE component one,
// as supplied by the Pion callback. Never retain a full SDP or ICE keys.
func (s *Session) ArmAnswerICE(a *AnswerICE, sdp string) bool {
	if a == nil {
		return false
	}
	var initial map[string]struct{}
	if !strings.Contains(sdp, "a=end-of-candidates") && earlyAnswerCandidate(sdp) {
		initial = make(map[string]struct{})
		for l := range strings.SplitSeq(sdp, "\n") {
			if strings.HasPrefix(l, "a=candidate:") {
				initial[strings.TrimSpace(l[2:])] = struct{}{}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a != s.answerICE || a.claimed {
		return false
	}
	if len(initial) == 0 || a.peer != s.PeerConnection || s.State != StateIncoming {
		s.answerICE = nil
		return false
	}
	a.initial = initial
	return true
}

func (s *Session) TakeAnswerICE(owner string) *AnswerICE {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.answerICE
	if a == nil || a.owner != owner || a.initial == nil || a.claimed || a.peer != s.PeerConnection || s.State == StateEnded {
		return nil
	}
	a.claimed = true
	return a
}
func (s *Session) EndAnswerICE(a *AnswerICE) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a == s.answerICE {
		s.answerICE = nil
	}
}
func (a *AnswerICE) Candidates() <-chan webrtc.ICECandidateInit { return a.pending }
func (s *Session) CurrentAnswerICE(a *AnswerICE) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return a != nil && s.answerICE == a && a.claimed && a.peer == s.PeerConnection && s.State != StateEnded
}

// Used only by the single WS consumer after TakeAnswerICE.
func (a *AnswerICE) InAnswer(c webrtc.ICECandidateInit) bool {
	_, ok := a.initial[c.Candidate]
	return ok
}

type OfferTiming struct {
	Total  float64 `json:"totalMs"`
	Remote float64 `json:"remoteMs"`
	Gather float64 `json:"gatherMs"`
	Early  bool    `json:"early"`
}

func (s *Session) NoteIncomingOffer(total, remote, gather time.Duration, early bool) {
	if !s.PathEnabled() || total < 0 || remote < 0 || gather < 0 || remote+gather > total {
		return
	}
	s.offerTiming.Store(&OfferTiming{Total: pictureMS(total), Remote: pictureMS(remote), Gather: pictureMS(gather), Early: early})
}
