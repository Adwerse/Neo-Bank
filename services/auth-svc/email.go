package main

import (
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
