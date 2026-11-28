package main

import "testing"

func TestNormalizeEmail(t *testing.T) {
	for in, want := range map[string]string{
		"alice@example.com":       "alice@example.com",
		"Alice@Example.COM":       "alice@example.com",
		"  alice@example.com\t\n": "alice@example.com",
		"":                        "",
	} {
		if got := normalizeEmail(in); got != want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidEmail(t *testing.T) {
	for in, want := range map[string]bool{
		"alice@example.com":         true,
		"alice+tag@example.co.uk":   true,
		"":                          false,
		"not-an-email":              false,
		"Alice <alice@example.com>": false,
		"<alice@example.com>":       false,
		"alice@example.com, bob@x":  false,
	} {
		if got := validEmail(in); got != want {
			t.Errorf("validEmail(%q) = %v, want %v", in, got, want)
		}
	}
}
