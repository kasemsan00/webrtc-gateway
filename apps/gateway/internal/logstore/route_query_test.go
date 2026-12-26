package logstore

import (
	"strings"
	"testing"
)

func TestRouteQueryUsesIndexForCountAndRows(t *testing.T) {
	for _, v := range []struct{ k, guard string }{{"", ""}, {"unknown", "cs.ended_at IS NOT NULL AND cs.filter_route="}, {"nomedia", "cs.ended_at IS NOT NULL AND cs.filter_route="}, {"detecting", "cs.ended_at IS NULL AND cs.filter_route="}, {"relay", "cs.filter_route="}} {
		c, d, ca, da := buildListSessionsQueries(SessionListParams{Search: "demo", MediaRoute: v.k, Page: 1, PageSize: 25})
		for _, q := range []string{c, d} {
			if strings.Contains(q, "k2_route_listing") != (v.k != "") || !strings.Contains(q, v.guard) || !strings.Contains(q, "LEFT JOIN sip_trunks") {
				t.Fatalf("query %s: %s", v.k, q)
			}
		}
		if len(ca)+2 != len(da) || (v.k != "" && ca[0] != v.k) {
			t.Fatal("bindings")
		}
	}
}

func TestRouteQueryDoesNotOverrideClosedOrRemoteCalls(t *testing.T) {
	p := SessionListParams{Search: "x", MediaRoute: "direct", LiveRoutes: map[string]string{"local": "relay"}, Page: 1, PageSize: 25}
	c, d, ca, da := buildListSessionsQueries(p)
	if len(ca) != 6 || len(da) != 8 {
		t.Fatal("bindings")
	}
	for _, q := range []string{c, d} {
		if !strings.Contains(q, "ended_at IS NOT NULL AND filter_route=$1") || !strings.Contains(q, "COALESCE($2::jsonb->>session_id,filter_route)=$1") {
			t.Fatal(q)
		}
	}
}
