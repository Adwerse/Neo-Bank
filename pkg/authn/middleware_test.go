package authn

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRequireUser(t *testing.T) {
	pub, priv := newKeyPair(t)
	_, otherPriv := newKeyPair(t)

	valid, err := Sign(priv, "real-user", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := Sign(otherPriv, "real-user", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	var seenUser string
	var called bool
	h := RequireUser(pub, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		seenUser = r.Header.Get(UserIDHeader)
		w.WriteHeader(http.StatusNoContent)
	}))

	cases := []struct {
		name       string
		auth       string
		wantStatus int
		wantUser   string
	}{
		// The bypass this middleware exists for: a caller that reaches the
		// service directly and names a user in X-User-Id.
		{"spoofed header, no token", "", http.StatusUnauthorized, ""},
		{"token from another key", "Bearer " + foreign, http.StatusUnauthorized, ""},
		{"not a bearer scheme", "Basic " + valid, http.StatusUnauthorized, ""},
		{"valid token", "Bearer " + valid, http.StatusNoContent, "real-user"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called, seenUser = false, ""
			req := httptest.NewRequest(http.MethodGet, "/me", nil)
			req.Header.Set(UserIDHeader, "victim")
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus != http.StatusNoContent && called {
				t.Error("handler ran without a valid token")
			}
			if seenUser != tc.wantUser {
				t.Errorf("handler saw %s %q, want %q", UserIDHeader, seenUser, tc.wantUser)
			}
		})
	}
}
