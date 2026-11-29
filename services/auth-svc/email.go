package main

import (
	"log"
	"net/mail"
	"strings"
)

// normalizeEmail is applied to every email a request carries, before it is
// validated, looked up, used as a rate-limit key or stored. Without it,
// "Alice@Example.com" and "alice@example.com " were two different users
// (the column's UNIQUE constraint is case-sensitive), a lookalike account
// could be registered next to a real one, and every per-email cooldown
// could be dodged by changing the case of one letter.
func normalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// validEmail reports whether s is a bare address. mail.ParseAddress alone
// also accepts display-name forms such as `Alice <a@example.com>`, which
// must never become the stored email or an SMTP recipient string.
func validEmail(s string) bool {
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s
}

// sendInBackground sends an email without making the response wait for
// SMTP. Endpoints that send mail only for some addresses (registered ones,
// pending ones) use it so that response time does not reveal which
// addresses those are. A failure is logged; the user can ask again.
func sendInBackground(what string, send func() error) {
	go func() {
		if err := send(); err != nil {
			log.Printf("auth-svc: failed to send %s: %v", what, err)
		}
	}()
}
