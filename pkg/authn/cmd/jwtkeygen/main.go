// Command jwtkeygen prints a fresh Ed25519 key pair for access tokens, in
// .env format:
//
//	go run ./pkg/authn/cmd/jwtkeygen >> .env
//
// JWT_PRIVATE_KEY goes to auth-svc only; JWT_PUBLIC_KEY to everything that
// verifies tokens. Re-running it and replacing both lines rotates the keys,
// which logs every user out once their current access token expires.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"log"

	"neobank/pkg/authn"
)

func main() {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("jwtkeygen: %v", err)
	}
	fmt.Printf("%s=%s\n", authn.PrivateKeyEnv, authn.EncodePrivateKey(priv))
	fmt.Printf("%s=%s\n", authn.PublicKeyEnv, authn.EncodePublicKey(pub))
}
