package sip

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/emiago/sipgo/sip"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

type racingRejectTx struct {
	cancelServerTxStub
	err             error
	cancelOnRespond bool
}

func (tx *racingRejectTx) Respond(res *sip.Response) error {
	_ = tx.cancelServerTxStub.Respond(res)
	if tx.cancelOnRespond {
		tx.onCancel(newIncomingCancelRequest("race"))
	}
	return tx.err
}

type rejectSnapshotStore struct {
	sipAsyncSnapshotStoreStub
	warnings, rejected, canceled int
}

func (s *rejectSnapshotStore) LogEvent(e *logstore.Event) {
	switch e.Name {
	case "sip_reject_send_warning":
		s.warnings++
	case "sip_inbound_rejected":
		s.rejected++
	case "sip_cancel_received":
		s.canceled++
	}
}

func TestRejectCallTimeoutConcurrentCancel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		cancel bool
		fatal  bool
	}{
		{"sent", nil, false, false},
		{"pbx_cancel", sip.ErrTransactionCanceled, true, false},
		{"wrapped_cancel", fmt.Errorf("respond: %w", sip.ErrTransactionCanceled), true, false},
		{"terminated", sip.ErrTransactionTerminated, false, false},
		{"context_canceled", context.Canceled, false, true},
		{"transport", errors.New("connection closed"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &rejectSnapshotStore{}
			srv := &Server{logStore: store}
			sess := &session.Session{ID: "reject-race", State: session.StateIncoming}
			sess.SetCallInfo("inbound", "1001", "1002", "race")
			tx := &racingRejectTx{err: tc.err, cancelOnRespond: tc.cancel}
			sess.SetIncomingInvite(tx, nil, []byte("INVITE"), "1001", "1002")
			srv.registerIncomingCancelHandler(sess, tx)
			if !sess.TryBeginIncomingTerminalAction("timeout") {
				t.Fatal("timeout did not claim the call")
			}
			sess.SetDecision("no_answer")
			err := srv.RejectCall(sess, "no_answer")
			if tx.statusCode != 480 || (err != nil) != tc.fatal {
				t.Fatalf("status=%d err=%v", tx.statusCode, err)
			}
			if tc.fatal {
				if !errors.Is(err, tc.err) || len(store.sessions) != 0 || store.rejected != 0 {
					t.Fatalf("unexpected error handling: err=%v, snapshots=%d rejected=%d", err, len(store.sessions), store.rejected)
				}
				return
			}
			if len(store.sessions) != 1 {
				t.Fatalf("ended snapshots=%d", len(store.sessions))
			}
			rec := store.sessions[0]
			if rec.EndedAt == nil || rec.FinalState != "ended" || rec.EndReason != "sip_rejected" || rec.Meta["decision"] != "no_answer" || sess.GetTerminalAction() != "timeout" {
				t.Fatalf("lost terminal action: %+v", rec)
			}
			if pending, _, _, _, _ := sess.GetIncomingInvite(); pending != nil {
				t.Fatal("INVITE transaction still retained")
			}
			if (store.canceled == 1) != tc.cancel || (store.warnings == 1) != (tc.err != nil) || (store.rejected == 1) != (tc.err == nil) {
				t.Fatalf("events: cancels=%d warnings=%d rejections=%d", store.canceled, store.warnings, store.rejected)
			}
		})
	}
	if isBenignIncomingRespondError(sip.ErrTransactionCanceled) {
		t.Fatal("canceled INVITE must never be considered a successful 200 OK")
	}
}
