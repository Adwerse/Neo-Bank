package main

import "net/http"

const refreshCookieName = "neobank_refresh"

// refreshCookie carries the refresh token between browser and auth-svc.
//
// The refresh token used to be returned in the response body and kept by
// the frontend in localStorage, where any script running on the page —
// one XSS bug, one compromised dependency — could read it and hold the
// account for its full 7-day lifetime. In an HttpOnly cookie no
// JavaScript can read it at all; the browser just sends it back.
//
//   - HttpOnly: invisible to document.cookie and to any script.
//   - SameSite=Strict: never attached to a request another site starts,
//     which is what keeps /auth/refresh and /auth/logout safe from
//     cross-site request forgery without a separate CSRF token.
//   - Path=/: the browser reaches auth-svc through the Vite dev proxy as
//     /api/auth/... and directly as /auth/..., so the cookie cannot be
//     scoped to one prefix.
//   - Secure: on unless COOKIE_SECURE=false, which docker-compose sets for
//     plain-http local development.
type refreshCookie struct {
	secure bool
}

func (c refreshCookie) set(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(refreshTokenTTL.Seconds()),
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (c refreshCookie) clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// refreshTokenFrom returns the refresh token the browser sent, or "".
func refreshTokenFrom(r *http.Request) string {
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}
