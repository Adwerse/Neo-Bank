package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRefreshCookieAttributes(t *testing.T) {
	rec := httptest.NewRecorder()
	refreshCookie{secure: true}.set(rec, "tok")

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != refreshCookieName || c.Value != "tok" {
		t.Errorf("cookie = %s=%s", c.Name, c.Value)
	}
	if !c.HttpOnly {
		t.Error("refresh cookie must be HttpOnly so no script can read it")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Errorf("SameSite = %v, want Strict", c.SameSite)
	}
	if !c.Secure {
		t.Error("Secure not set although configured")
	}
	if c.MaxAge != int(refreshTokenTTL.Seconds()) {
		t.Errorf("MaxAge = %d, want %d", c.MaxAge, int(refreshTokenTTL.Seconds()))
	}
}

func TestRefreshCookieClear(t *testing.T) {
	rec := httptest.NewRecorder()
	refreshCookie{}.clear(rec)
	c := rec.Result().Cookies()[0]
	if c.MaxAge >= 0 || c.Value != "" {
		t.Errorf("clear produced MaxAge=%d Value=%q, want an expired empty cookie", c.MaxAge, c.Value)
	}
}

func TestRefreshTokenFrom(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/refresh", nil)
	if got := refreshTokenFrom(r); got != "" {
		t.Errorf("no cookie: got %q", got)
	}
	r.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "abc"})
	if got := refreshTokenFrom(r); got != "abc" {
		t.Errorf("got %q, want %q", got, "abc")
	}
}
