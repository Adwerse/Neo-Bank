package authn

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"strings"
)

// UserIDHeader carries the verified user id from RequireUser to the
// handlers behind it. Handlers read the header; only RequireUser (or the
// gateway's equivalent) may write it.
const UserIDHeader = "X-User-Id"

// BearerToken returns the token from an "Authorization: Bearer <token>"
// header, or "" if there is none.
func BearerToken(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

// RequireUser verifies the request's bearer token itself and sets
// X-User-Id from the token's claims, discarding whatever X-User-Id the
// request arrived with.
//
// Services used to trust X-User-Id because the gateway set it, which made
// the gateway the only thing standing between a caller and any account:
// anyone who could reach a service's port could name any user. With this
// in front of a handler, a request needs a valid token signed by auth-svc
// no matter which network path it took. The gateway still checks the
// token first; this is the second check, not a replacement.
func RequireUser(publicKey ed25519.PublicKey, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(UserIDHeader)

		token := BearerToken(r)
		if token == "" {
			writeUnauthorized(w, "missing_bearer_token")
			return
		}
		claims, err := Verify(token, publicKey)
		if err != nil {
			writeUnauthorized(w, "invalid_token")
			return
		}
		r.Header.Set(UserIDHeader, claims.UserID)
		next.ServeHTTP(w, r)
	})
}

func writeUnauthorized(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}
