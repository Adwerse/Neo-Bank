package authn

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func newKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return pub, priv
}

func TestSignVerifyRoundTrip(t *testing.T) {
	pub, priv := newKeyPair(t)
	token, err := Sign(priv, "user-1", "a@example.com", time.Minute)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	claims, err := Verify(token, pub)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if claims.UserID != "user-1" || claims.Email != "a@example.com" {
		t.Errorf("claims = %+v", claims)
	}
}

// signRaw lets a test build a token with any method and claims, including
// ones Sign would never produce.
func signRaw(t *testing.T, method jwt.SigningMethod, key any, claims jwt.Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign raw: %v", err)
	}
	return s
}

func validClaims() Claims {
	now := time.Now()
	return Claims{
		UserID: "victim",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}
}

func TestVerifyRejects(t *testing.T) {
	pub, priv := newKeyPair(t)
	_, otherPriv := newKeyPair(t)

	expired := validClaims()
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	noExp := validClaims()
	noExp.ExpiresAt = nil
	wrongAud := validClaims()
	wrongAud.Audience = jwt.ClaimStrings{"someone-else"}
	wrongIss := validClaims()
	wrongIss.Issuer = "someone-else"
	noUser := validClaims()
	noUser.UserID = ""

	cases := map[string]string{
		"signed by another key": signRaw(t, jwt.SigningMethodEdDSA, otherPriv, validClaims()),
		// The exact forgery the old setup allowed: HS256 with the dev
		// secret that was committed to docker-compose.yml.
		"HS256 with the old dev secret": signRaw(t, jwt.SigningMethodHS256, []byte("neobank_dev_jwt_secret_change_me"), validClaims()),
		"alg none":                      signRaw(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, validClaims()),
		"expired":                       signRaw(t, jwt.SigningMethodEdDSA, priv, expired),
		"no exp":                        signRaw(t, jwt.SigningMethodEdDSA, priv, noExp),
		"wrong audience":                signRaw(t, jwt.SigningMethodEdDSA, priv, wrongAud),
		"wrong issuer":                  signRaw(t, jwt.SigningMethodEdDSA, priv, wrongIss),
		"no user_id":                    signRaw(t, jwt.SigningMethodEdDSA, priv, noUser),
		"garbage":                       "not.a.jwt",
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(token, pub); err == nil {
				t.Error("token accepted")
			}
		})
	}
}

func TestKeyEncodingRoundTrip(t *testing.T) {
	pub, priv := newKeyPair(t)
	gotPriv, err := ParsePrivateKey(EncodePrivateKey(priv))
	if err != nil {
		t.Fatalf("parse private: %v", err)
	}
	gotPub, err := ParsePublicKey(EncodePublicKey(pub))
	if err != nil {
		t.Fatalf("parse public: %v", err)
	}
	if !gotPriv.Equal(priv) || !gotPub.Equal(pub) {
		t.Error("keys changed in a round trip")
	}
}

func TestParseKeyRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "not base64!", "c2hvcnQ=", strings.Repeat("A", 100)} {
		if _, err := ParsePrivateKey(in); err == nil {
			t.Errorf("ParsePrivateKey(%q) accepted", in)
		}
		if _, err := ParsePublicKey(in); err == nil {
			t.Errorf("ParsePublicKey(%q) accepted", in)
		}
	}
}
