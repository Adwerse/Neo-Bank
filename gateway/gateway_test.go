package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"neobank/pkg/authn"
)

// recordedRequest captures exactly what the gateway forwarded to a
// backend, so tests can assert on the path ServeMux/StripPrefix actually
// produced and on byte-for-byte body passthrough (the property Stripe
// webhook signature verification depends on).
type recordedRequest struct {
	method  string
	path    string
	body    []byte
	headers http.Header
}

func newRecordingBackend(t *testing.T) (*httptest.Server, *recordedRequest) {
	t.Helper()
	rec := &recordedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.method = r.Method
		rec.path = r.URL.Path
		rec.body = body
		rec.headers = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// noRedirectClient never follows redirects — a 301 here is exactly the
// failure mode being tested against (see newHandler's doc comment on the
// exact+subtree "/deposits" registration), so it must be visible as a 3xx
// response, not silently followed and hidden.
func noRedirectClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// newTestHandler builds a handler exactly the way main() does — a fresh
// wsServer wired in — without pulling every test into constructing one
// by hand. Kafka is never started here; that's main()'s job alone (see
// startKafkaConsumers's doc comment), so this stays safe to call
// repeatedly across the whole test binary.
func newTestHandler() http.Handler {
	return newHandler(testPublicKey, newWSServer(context.Background(), testPublicKey))
}

// testPublicKey/testPrivateKey stand in for auth-svc's key pair: tokens
// are signed with the private half here and the gateway only ever sees
// the public half, exactly as in production.
var testPublicKey, testPrivateKey = func() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return pub, priv
}()

func signedTestJWT(t *testing.T, userID string) string {
	t.Helper()
	signed, err := authn.Sign(testPrivateKey, userID, "", time.Hour)
	if err != nil {
		t.Fatalf("sign test jwt: %v", err)
	}
	return signed
}

// TestNewHandler_RejectsHS256TokenWithOldDevSecret is the forgery the
// previous setup allowed: the HS256 secret was committed to
// docker-compose.yml, so anyone could sign a token for any user_id.
func TestNewHandler_RejectsHS256TokenWithOldDevSecret(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	forged, err := jwt.NewWithClaims(jwt.SigningMethodHS256, authn.Claims{
		UserID: "victim",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    authn.Issuer,
			Audience:  jwt.ClaimStrings{authn.Audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString([]byte("neobank_dev_jwt_secret_change_me"))
	if err != nil {
		t.Fatalf("sign forged token: %v", err)
	}

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/transfers/", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+forged)
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST /transfers/: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}
	if rec.method != "" {
		t.Error("a forged token reached the backend")
	}
}

func TestNewHandler_DepositsExactPath_NoRedirectAndUnstripped(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/deposits", strings.NewReader(`{"amount":5000}`))
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST /deposits: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		t.Fatalf("got redirect status %d — a bare POST /deposits must never redirect (fetch() would silently drop the body on retry)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.method != http.MethodPost {
		t.Errorf("backend saw method %s, want POST", rec.method)
	}
	if rec.path != "/deposits" {
		t.Errorf("backend saw path %q, want %q (unstripped)", rec.path, "/deposits")
	}
	if string(rec.body) != `{"amount":5000}` {
		t.Errorf("backend saw body %q, want unchanged", rec.body)
	}
	if got := rec.headers.Get("X-User-Id"); got != "user-123" {
		t.Errorf("backend saw X-User-Id %q, want %q", got, "user-123")
	}
}

func TestNewHandler_DepositsWithID_NoRedirectAndUnstripped(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodGet, gw.URL+"/deposits/abc-123", nil)
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("GET /deposits/abc-123: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.path != "/deposits/abc-123" {
		t.Errorf("backend saw path %q, want %q (unstripped)", rec.path, "/deposits/abc-123")
	}
}

func TestNewHandler_DepositsRequiresJWT(t *testing.T) {
	backend, _ := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	resp, err := http.Post(gw.URL+"/deposits", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /deposits without a token: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d — /deposits must stay JWT-protected", resp.StatusCode, http.StatusUnauthorized)
	}
}

// TestNewHandler_WebhookStripe_PublicAndRawBodyPreserved is the other
// half of task 1: Stripe has no JWT, and its signature check depends on
// receiving the exact bytes it sent — no decode/re-encode anywhere in the
// path, no JSON formatting normalization, no JWT gate.
func TestNewHandler_WebhookStripe_PublicAndRawBodyPreserved(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	// Deliberately odd whitespace/field order: if anything on the path
	// parsed and re-serialized this as JSON, byte-for-byte equality below
	// would fail even though the "meaning" of the payload is unchanged —
	// exactly the failure mode that breaks Stripe's signature check.
	rawBody := `{"type":  "payment_intent.succeeded",   "data":{"object":{}}}`

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/webhooks/stripe", strings.NewReader(rawBody))
	req.Header.Set("Stripe-Signature", "t=0,v1=deadbeef")
	req.Header.Set("X-User-Id", "attacker-supplied-should-be-stripped")
	// No Authorization header at all — this is the point of the test.

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST /webhooks/stripe: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d — /webhooks/stripe must be public (no bearer token required)", resp.StatusCode, http.StatusOK)
	}
	if rec.path != "/webhooks/stripe" {
		t.Errorf("backend saw path %q, want %q", rec.path, "/webhooks/stripe")
	}
	if string(rec.body) != rawBody {
		t.Errorf("backend saw body %q, want byte-for-byte %q", rec.body, rawBody)
	}
	if got := rec.headers.Get("X-User-Id"); got != "" {
		t.Errorf("backend saw X-User-Id %q, want empty — a client-supplied value must always be stripped, even on a public route", got)
	}
	if got := rec.headers.Get("Stripe-Signature"); got != "t=0,v1=deadbeef" {
		t.Errorf("backend saw Stripe-Signature %q, want it forwarded unchanged", got)
	}
}

func TestNewHandler_ProfileExactPath_NoRedirectAndUnstripped(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("AUTH_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodPatch, gw.URL+"/profile", strings.NewReader(`{"display_name":"Alice"}`))
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("PATCH /profile: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		t.Fatalf("got redirect status %d — a bare PATCH /profile must never redirect (fetch() would demote the retry to GET and drop the body)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.method != http.MethodPatch {
		t.Errorf("backend saw method %s, want PATCH", rec.method)
	}
	if rec.path != "/profile" {
		t.Errorf("backend saw path %q, want %q (unstripped)", rec.path, "/profile")
	}
	if string(rec.body) != `{"display_name":"Alice"}` {
		t.Errorf("backend saw body %q, want unchanged", rec.body)
	}
	if got := rec.headers.Get("X-User-Id"); got != "user-123" {
		t.Errorf("backend saw X-User-Id %q, want %q", got, "user-123")
	}
}

func TestNewHandler_ProfileAvatarSubpath_NoRedirectAndUnstripped(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("AUTH_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/profile/avatar/upload-url", nil)
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST /profile/avatar/upload-url: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.path != "/profile/avatar/upload-url" {
		t.Errorf("backend saw path %q, want %q (unstripped)", rec.path, "/profile/avatar/upload-url")
	}
}

func TestNewHandler_ProfileRequiresJWT(t *testing.T) {
	backend, _ := newRecordingBackend(t)
	t.Setenv("AUTH_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	resp, err := http.Get(gw.URL + "/profile")
	if err != nil {
		t.Fatalf("GET /profile without a token: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d — /profile must stay JWT-protected", resp.StatusCode, http.StatusUnauthorized)
	}
}

// TestNewHandler_ProfileStripsClientSuppliedUserID confirms /profile gets
// the same anti-spoofing guarantee as every other protected route: a
// client cannot set its own X-User-Id and have it survive to the backend.
func TestNewHandler_ProfileStripsClientSuppliedUserID(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("AUTH_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodGet, gw.URL+"/profile", nil)
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "real-user"))
	req.Header.Set("X-User-Id", "attacker-supplied-should-be-stripped")

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("GET /profile: %v", err)
	}
	defer resp.Body.Close()

	if got := rec.headers.Get("X-User-Id"); got != "real-user" {
		t.Errorf("backend saw X-User-Id %q, want %q (from the JWT, not the client-supplied header)", got, "real-user")
	}
}

// TestNewHandler_AuthProfileStillStrips confirms the new unstripped
// "/profile" route coexists with the pre-existing "/auth" prefix route
// rather than replacing it: "/auth/profile" must still reach auth-svc as
// "/profile" (stripped), the same as before this sprint.
func TestNewHandler_AuthProfileStillStrips(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("AUTH_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodGet, gw.URL+"/auth/profile", nil)
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("GET /auth/profile: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.path != "/profile" {
		t.Errorf("backend saw path %q, want %q (the /auth prefix must still be stripped)", rec.path, "/profile")
	}
}

// TestNewHandler_TransfersPrefixStillStrips is a regression guard: the new
// no-strip routes must not disturb the existing "/transfers" (and "/auth")
// prefix-stripping behavior.
func TestNewHandler_TransfersPrefixStillStrips(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/transfers/", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST /transfers/: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if rec.path != "/" {
		t.Errorf("backend saw path %q, want %q (the /transfers prefix must still be stripped)", rec.path, "/")
	}
}

func TestNewHandler_AccountsClientRoutesStripPrefix(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("ACCOUNTS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	for _, tc := range []struct{ path, wantBackendPath string }{
		{"/accounts/me", "/me"},
		{"/accounts/me/balance-history?range=week", "/me/balance-history"},
	} {
		req, _ := http.NewRequest(http.MethodGet, gw.URL+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

		resp, err := noRedirectClient().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want %d", tc.path, resp.StatusCode, http.StatusOK)
		}
		if rec.path != tc.wantBackendPath {
			t.Errorf("GET %s: backend saw path %q, want %q", tc.path, rec.path, tc.wantBackendPath)
		}
	}
}

// TestNewHandler_AccountsOpsRoutesNotForwarded guards the hole where any
// logged-in user could freeze or close someone else's account through
// PATCH /accounts/{id}/status, or read their account by id: those routes
// are ops surface and must never reach accounts-svc from a client.
func TestNewHandler_AccountsOpsRoutesNotForwarded(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("ACCOUNTS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	const accountID = "0b7e7f3e-6f2a-4b53-9d36-4c1f0e6d2a11"
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/accounts/" + accountID, ""},
		{http.MethodPatch, "/accounts/" + accountID + "/status", `{"status":"closed"}`},
		{http.MethodPost, "/accounts/me", `{}`},
	} {
		req, _ := http.NewRequest(tc.method, gw.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

		resp, err := noRedirectClient().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s: status = %d, want %d", tc.method, tc.path, resp.StatusCode, http.StatusNotFound)
		}
	}
	if rec.method != "" {
		t.Errorf("backend saw %s %s — ops routes must never be forwarded", rec.method, rec.path)
	}
}

func TestNewHandler_InternalOnlyServicesNotProxied(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("FRAUD_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))
	t.Setenv("NOTIFICATIONS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	for _, path := range []string{"/fraud/healthz", "/notifications/healthz"} {
		req, _ := http.NewRequest(http.MethodGet, gw.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+signedTestJWT(t, "user-123"))

		resp, err := noRedirectClient().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
	}
	if rec.method != "" {
		t.Errorf("backend saw %s %s — fraud-svc and notifications-svc have no client API to proxy", rec.method, rec.path)
	}
}

func TestNewHandler_SecurityHeaders(t *testing.T) {
	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	resp, err := http.Get(gw.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()

	for header, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestNewHandler_RejectsOversizedBody(t *testing.T) {
	backend, rec := newRecordingBackend(t)
	t.Setenv("TRANSFERS_SVC_ADDR", strings.TrimPrefix(backend.URL, "http://"))
	t.Setenv("MAX_REQUEST_BODY_BYTES", "1024")

	gw := httptest.NewServer(newTestHandler())
	t.Cleanup(gw.Close)

	oversized := strings.Repeat("x", 1025)
	for _, tc := range []struct {
		name string
		body io.Reader
	}{
		// http.NewRequest sets Content-Length for a *strings.Reader...
		{"declared length", strings.NewReader(oversized)},
		// ...but not for an arbitrary reader, so this one goes chunked and
		// is only caught while being streamed to the backend.
		{"chunked", io.MultiReader(strings.NewReader(oversized))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*rec = recordedRequest{}
			req, _ := http.NewRequest(http.MethodPost, gw.URL+"/webhooks/stripe", tc.body)
			resp, err := noRedirectClient().Do(req)
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusRequestEntityTooLarge {
				t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusRequestEntityTooLarge)
			}
			if tc.name == "declared length" && rec.method != "" {
				t.Error("a body declared over the limit was forwarded")
			}
		})
	}

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/webhooks/stripe", strings.NewReader(strings.Repeat("x", 1024)))
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatalf("POST at the limit: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("body exactly at the limit: status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}
