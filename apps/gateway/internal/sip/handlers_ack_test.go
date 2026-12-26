package sip

import (
	"testing"

	"github.com/emiago/sipgo/sip"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

type ackObservationStore struct {
	rejectSnapshotStore
	acks, dialogs int
	onEnded       func()
}

func (s *ackObservationStore) LogEvent(e *logstore.Event) {
	if e.Name == "sip_ack_received" {
		s.acks++
	}
	s.rejectSnapshotStore.LogEvent(e)
}

func (s *ackObservationStore) UpsertSessionAsync(rec *logstore.SessionRecord) {
	s.sipAsyncSnapshotStoreStub.UpsertSessionAsync(rec)
	if notify := s.onEnded; notify != nil && rec.EndedAt != nil {
		s.onEnded = nil
		notify()
	}
}

func (s *ackObservationStore) UpsertDialogAsync(_ *logstore.DialogRecord) { s.dialogs++ }

func inboundACK() *sip.Request {
	req := sip.NewRequest(sip.ACK, sip.Uri{User: "00025", Host: "example.test"})
	req.AppendHeader(sip.NewHeader("Call-ID", "race"))
	req.AppendHeader(sip.NewHeader("From", "<sip:other@example.test>;tag=remote"))
	req.AppendHeader(sip.NewHeader("To", "<sip:different@example.test>;tag=local"))
	req.AppendHeader(sip.NewHeader("Contact", "<sip:other@example.test>"))
	req.AppendHeader(sip.NewHeader("CSeq", "1 ACK"))
	return req
}

func TestACKDoesNotAnswerRejectedOrPendingINVITE(t *testing.T) {
	for _, phase := range []string{"pending", "accepting", "rejecting", "ended"} {
		t.Run(phase, func(t *testing.T) {
			mgr := session.NewManager(&config.Config{})
			sess, err := mgr.CreateSession(config.TURNConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.DeleteSession(sess.ID)
			store := &ackObservationStore{}
			srv := &Server{logStore: store, sessionMgr: mgr}
			sess.SetCallInfo("inbound", "1001", "00025", "race")
			sess.SetState(session.StateIncoming)
			wantSnapshots := 0
			switch phase {
			case "accepting":
				sess.TryBeginIncomingTerminalAction("accept")
			case "rejecting", "ended":
				sess.TryBeginIncomingTerminalAction("timeout")
				sess.SetDecision("no_answer")
				if phase == "ended" {
					tx := &racingRejectTx{err: sip.ErrTransactionCanceled, cancelOnRespond: true}
					sess.SetIncomingInvite(tx, nil, []byte("INVITE"), "1001", "00025")
					srv.registerIncomingCancelHandler(sess, tx)
					if err := srv.RejectCall(sess, "no_answer"); err != nil {
						t.Fatal(err)
					}
					wantSnapshots = 1
				}
			}
			before := sess.GetState()
			srv.handleACK(inboundACK(), nil)
			srv.handleACK(inboundACK(), nil)
			if store.acks != 2 || store.dialogs != 0 || len(store.sessions) != wantSnapshots || sess.HasDialogState() || sess.GetState() != before || !sess.AnsweredAt().IsZero() {
				t.Fatalf("ACK altered %s call: state=%s answered=%v events=%d snapshots=%d dialogs=%d", phase, sess.GetState(), sess.AnsweredAt(), store.acks, len(store.sessions), store.dialogs)
			}
			if wantSnapshots == 1 && (store.sessions[0].Meta["decision"] != "no_answer" || store.sessions[0].EndedAt == nil) {
				t.Fatal("missing no_answer snapshot")
			}
		})
	}
}

// Run the ACK while the rejected call is still discoverable by Call-ID,
// between the terminal snapshot and ClearIncomingInvite on the SIP worker.
func TestACKDuringTimeoutCleanup(t *testing.T) {
	mgr := session.NewManager(&config.Config{})
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.DeleteSession(sess.ID)
	store := &ackObservationStore{}
	srv := &Server{sessionMgr: mgr, logStore: store}
	sess.SetCallInfo("inbound", "1001", "00025", "race")
	sess.SetState(session.StateIncoming)
	tx := &racingRejectTx{err: sip.ErrTransactionCanceled, cancelOnRespond: true}
	sess.SetIncomingInvite(tx, nil, []byte("INVITE"), "1001", "00025")
	srv.registerIncomingCancelHandler(sess, tx)
	if !sess.TryBeginIncomingTerminalAction("timeout") {
		t.Fatal("timeout lost the guard")
	}
	sess.SetDecision("no_answer")

	store.onEnded = func() {
		pending, _, _, _, _ := sess.GetIncomingInvite()
		if pending != tx || sess.GetState() != session.StateEnded {
			t.Error("missed the cleanup window")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.handleACK(inboundACK(), nil)
		}()
		<-done
	}
	if err := srv.RejectCall(sess, "no_answer"); err != nil {
		t.Fatal(err)
	}
	if store.canceled != 1 || store.warnings != 1 || store.rejected != 0 || store.acks != 1 || store.dialogs != 0 {
		t.Fatalf("cancel=%d warnings=%d rejected=%d ACK=%d dialogs=%d", store.canceled, store.warnings, store.rejected, store.acks, store.dialogs)
	}
	if len(store.sessions) != 1 || sess.GetState() != session.StateEnded || !sess.AnsweredAt().IsZero() {
		t.Fatalf("snapshots=%d state=%s answered=%v", len(store.sessions), sess.GetState(), sess.AnsweredAt())
	}
	r := store.sessions[0]
	if r.FinalState != "ended" || r.EndedAt == nil || r.Meta["decision"] != "no_answer" || r.Meta["answeredAt"] != nil {
		t.Fatal("terminal snapshot indicates an answer")
	}
}

func TestACKRepairsOnlyMatchingAnsweredInboundDialog(t *testing.T) {
	for _, tc := range []struct {
		direction, local, remote string
		repair                   bool
	}{
		{"inbound", "local", "", true},
		{"inbound", "", "remote", true},
		{"inbound", "local", "remote", false},
		{"inbound", "wrong", "", false},
		{"inbound", "", "wrong", false},
		{"inbound", "", "", false},
		{"outbound", "local", "", false},
	} {
		t.Run(tc.direction+"_"+tc.local+"_"+tc.remote, func(t *testing.T) {
			mgr := session.NewManager(&config.Config{})
			sess, err := mgr.CreateSession(config.TURNConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.DeleteSession(sess.ID)
			store := &ackObservationStore{}
			srv := &Server{logStore: store, sessionMgr: mgr}
			sess.SetCallInfo(tc.direction, "1001", "00025", "race")
			sess.SetSIPDialogState(tc.local, tc.remote, "original", "example.test", 5070, 71, []string{"proxy"})
			sess.SetState(session.StateActive)
			answered := sess.AnsweredAt()
			srv.handleACK(inboundACK(), nil)
			srv.handleACK(inboundACK(), nil)
			local, remote, contact, routes, seq, domain, port := sess.GetSIPDialogState()
			_, from, to, _ := sess.GetCallInfo()
			wantLocal, wantRemote, dialogs := tc.local, tc.remote, 0
			if tc.repair {
				wantLocal, wantRemote, dialogs = "local", "remote", 1
			}
			if local != wantLocal || remote != wantRemote || contact != "original" || len(routes) != 1 || routes[0] != "proxy" || seq != 71 || domain != "example.test" || port != 5070 || from != "1001" || to != "00025" || store.dialogs != dialogs || store.acks != 2 || len(store.sessions) != 0 || sess.AnsweredAt() != answered || sess.GetState() != session.StateActive {
				t.Fatalf("dialog changed unexpectedly: %s/%s contact=%s from=%s to=%s cseq=%d dialogs=%d", local, remote, contact, from, to, seq, store.dialogs)
			}
		})
	}
}

func TestACKMissingHeaders(t *testing.T) {
	mgr := session.NewManager(&config.Config{})
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.DeleteSession(sess.ID)
	sess.SetCallInfo("inbound", "1001", "00025", "race")
	sess.SetState(session.StateActive)
	sess.SetSIPDialogState("local", "", "original", "example.test", 5070, 71, nil)
	store := &ackObservationStore{}
	srv := &Server{sessionMgr: mgr, logStore: store}
	srv.handleACK(nil, nil)
	req := sip.NewRequest(sip.ACK, sip.Uri{Host: "example.test"})
	srv.handleACK(req, nil)
	req.AppendHeader(sip.NewHeader("Call-ID", "race"))
	srv.handleACK(req, nil)
	req.AppendHeader(sip.NewHeader("To", "<sip:00025@example.test>;tag=local"))
	srv.handleACK(req, nil)
	req.AppendHeader(sip.NewHeader("From", "<sip:1001@example.test>"))
	srv.handleACK(req, nil)
	if store.acks != 3 || store.dialogs != 0 || sess.HasDialogState() {
		t.Fatal("incomplete ACK changed the dialog")
	}
}
