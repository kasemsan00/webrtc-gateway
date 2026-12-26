package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeyframeAdmin(t *testing.T) {
	s := &Server{adminPassword: "fixture"}
	if p := s.registrationPolicy(); p.Mode != "fixed2" || p.Revision != 0 {
		t.Fatal(p)
	}
	for _, tc := range []struct {
		body  string
		admin bool
		want  int
	}{
		{`{}`, false, 403},
		{`{"keyframeMode":"bad","revision":1}`, true, 400},
		{`{"keyframeMode":"fixed2"}`, true, 400},
		{`{"keyframeMode":"fixed5","revision":1}{}`, true, 400},
		{`{"keyframeMode":"adaptive","revision":1}`, true, 503},
	} {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(tc.body))
		if tc.admin {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		s.handleKeyframes(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
}
