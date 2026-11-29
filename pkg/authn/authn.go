// Package authn issues and verifies Neo-Bank access tokens.
//
// Tokens are JWTs signed with Ed25519 (alg EdDSA). Only auth-svc holds the
// private key; the gateway and the services that check tokens themselves
// hold the public key, which can verify a token but cannot mint one. That
// asymmetry is the point: the previous HS256 setup shared one secret with
// every verifier (and committed its value to docker-compose.yml), so
// anything that could check a token could also forge one for any user_id.
//
// Keys travel as base64 in environment variables — JWT_PRIVATE_KEY is the
// 32-byte Ed25519 seed, JWT_PUBLIC_KEY the 32-byte public key. Generate a
// pair with `go run ./pkg/authn/cmd/jwtkeygen >> .env`.
package authn

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// Issuer and Audience are stamped on every token and required on
	// verification, so a token minted for something else with a key that
	// happens to match is still rejected.
	Issuer   = "neobank-auth"
	Audience = "neobank-api"

	PrivateKeyEnv = "JWT_PRIVATE_KEY"
	PublicKeyEnv  = "JWT_PUBLIC_KEY"
)

// Claims is the access-token payload.
type Claims struct {
	UserID string `json:"user_id"`
	Email  string `json:"email,omitempty"`
	jwt.RegisteredClaims
}

// ParsePrivateKey decodes a base64 Ed25519 seed.
func ParsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	seed, err := decodeKey(encoded, ed25519.SeedSize)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", PrivateKeyEnv, err)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParsePublicKey decodes a base64 Ed25519 public key.
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := decodeKey(encoded, ed25519.PublicKeySize)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", PublicKeyEnv, err)
	}
	return ed25519.PublicKey(raw), nil
}

func decodeKey(encoded string, size int) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, errors.New("not set (generate a key pair with `go run ./pkg/authn/cmd/jwtkeygen`)")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("not valid base64: %w", err)
	}
	if len(raw) != size {
		return nil, fmt.Errorf("decodes to %d bytes, want %d", len(raw), size)
	}
	return raw, nil
}

// PrivateKeyFromEnv reads JWT_PRIVATE_KEY.
func PrivateKeyFromEnv() (ed25519.PrivateKey, error) {
	return ParsePrivateKey(os.Getenv(PrivateKeyEnv))
}

// PublicKeyFromEnv reads JWT_PUBLIC_KEY.
func PublicKeyFromEnv() (ed25519.PublicKey, error) {
	return ParsePublicKey(os.Getenv(PublicKeyEnv))
}

// EncodePrivateKey returns the base64 seed of priv, the format
// ParsePrivateKey reads.
func EncodePrivateKey(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Seed())
}

// EncodePublicKey returns pub in the format ParsePublicKey reads.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// Sign issues an access token for userID that expires after ttl.
func Sign(priv ed25519.PrivateKey, userID, email string, ttl time.Duration) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID: userID,
		Email:  email,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(priv)
}

// Verify checks token's signature against pub and its registered claims,
// and returns the claims. Only EdDSA is accepted, so neither "none" nor an
// HMAC token signed with a guessed secret can get through; exp, iss and
// aud are all mandatory.
func Verify(token string, pub ed25519.PublicKey) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return pub, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithAudience(Audience),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return nil, err
	}
	if claims.UserID == "" {
		return nil, errors.New("token missing user_id claim")
	}
	return claims, nil
}
