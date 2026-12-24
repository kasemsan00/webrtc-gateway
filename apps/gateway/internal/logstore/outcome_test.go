package logstore

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"testing"
	"time"
)

func TestCallResultDrilldown(t *testing.T) {
	dsn := os.Getenv("CALL_REVIEW_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable migrated test database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &logStore{pool: db}
	// Explicitly require the isolated fixture database for mutable sample records.
	if db.Config().ConnConfig.Database != "call_review_fixture" {
		t.Fatal("requires call_review_fixture")
	}
	now := time.Date(2026, 12, 24, 1, 30, 0, 0, time.UTC)
	trunk := int64(18)
	for i, reason := range []string{"busy", "decline", "sip_invite_auth_rejected", "sip_bye_received", "ended", "offline", "caller_cancelled", ""} {
		rec := SessionRecord{SessionID: "review-fixture-" + string(rune('a'+i)), CreatedAt: now, UpdatedAt: now, Direction: "inbound", FinalState: "ended", EndedAt: &now, EndReason: reason, TrunkID: &trunk, Meta: map[string]any{"clientPlatform": "rust", "audioCodec": "Opus"}}
		if i == 3 {
			rec.Meta["answeredAt"] = now
			rec.Meta["audioGap"] = true
		}
		if i == 7 {
			rec.FinalState = "active"
			rec.EndedAt = nil
		}
		if err = s.UpsertSession(ctx, &rec); err != nil {
			t.Fatal(err)
		}
		rec.Meta = map[string]any{"source": "sip"}
		if err = s.UpsertSession(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	start, end := now.Add(-time.Second), now.Add(time.Second)
	r, err := s.GetDashboardSummary(ctx, DashboardSummaryParams{Period: "day", RangeStartUTC: start, RangeEndUTC: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Results) == 0 || len(r.TerminalOutcomes) == 0 {
		t.Fatal("missing result groups")
	}
	if r.TotalSessions != 8 {
		t.Fatal(r.TotalSessions)
	}
	expected := map[string]int{"busy": 2, "answered": 1, "failed": 1, "no_answer": 1, "unknown": 1, "unverified": 1, "cancelled": 1}
	for _, group := range r.Clients {
		if expected[group.Outcome] != group.Count {
			t.Fatal(group)
		}
		delete(expected, group.Outcome)
		p := SessionListParams{CreatedAfter: &start, CreatedBefore: &end, Platform: group.Platform, Outcome: group.Outcome, Trunk: "18", Codec: "opus"}
		if group.Outcome == "answered" {
			p.Issue = "any"
		}
		page, err := s.ListSessions(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != group.Count || page.Items[0].Meta["outcome"] != group.Outcome {
			t.Fatalf("mismatch %+v %d", group, page.Total)
		}
	}
	if len(expected) > 0 {
		t.Fatal(expected)
	}
}
