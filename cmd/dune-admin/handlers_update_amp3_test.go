package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3UpdateConfirmation(t *testing.T) {
	tests := []struct {
		req  amp3UpdateConfirmation
		want bool
	}{
		{amp3UpdateConfirmation{"amp3-stable-85", "amp3-90", true}, true},
		{amp3UpdateConfirmation{"amp3-development-91", "amp3-85", false}, true},
		{amp3UpdateConfirmation{"amp3-development-85", "amp3-90", true}, false},
		{amp3UpdateConfirmation{"../../etc", "amp3-90", true}, false},
		{amp3UpdateConfirmation{"amp3-stable-85", "invalid", true}, false},
		{amp3UpdateConfirmation{}, false},
	}
	for _, tc := range tests {
		if got := validAMP3UpdateConfirmation(tc.req); got != tc.want {
			t.Errorf("confirmation %+v: got %v want %v", tc.req, got, tc.want)
		}
	}
}

func TestAMP3UpdateApplyRequiresOwnerAndConfirmation(t *testing.T) {
	t.Setenv("DUNE_ADMIN_AMP3_REQUIRE_DB", "1")
	enabled := true
	secret := []byte("0123456789abcdef0123456789abcdef")
	withAuthTestConfig(t, appConfig{AuthEnabled: &enabled}, secret)
	owner := mintTestSession(t, sessionClaims{Sub: "local:admin", Method: "local", Owner: true}, secret)
	reader := mintTestSession(t, sessionClaims{Sub: "local:reader", Method: "local"}, secret)
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"", http.StatusUnauthorized},
		{reader, http.StatusForbidden},
		{owner, http.StatusBadRequest},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader("{}"))
		if tc.token != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tc.token})
		}
		w := httptest.NewRecorder()
		handleAMP3UpdateApply(w, r)
		if w.Code != tc.want {
			t.Errorf("status %d, want %d", w.Code, tc.want)
		}
	}
}
