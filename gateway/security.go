package main

import (
	"errors"
	"log"
	"net/http"
)

// defaultMaxRequestBodyBytes caps every request body the gateway accepts.
// The largest legitimate body is a Stripe webhook event, and transfers-svc
// already refuses those past 1 MiB (stripeWebhookMaxBodyBytes); everything
// else is a few hundred bytes of JSON. Avatars never pass through here —
// the browser uploads them straight to object storage.
const defaultMaxRequestBodyBytes = 1 << 20

// securityMiddleware is the gateway's outermost HTTP hardening:
//
//   - A body-size cap. Without it every service decoded JSON straight from
//     an unbounded body, so one request could make a service buffer as
//     much as the client cared to send. A declared Content-Length over the
//     limit is refused with 413 up front; a chunked body is cut off at the
//     limit by http.MaxBytesReader, and proxyErrorHandler turns the
//     resulting read error into the same 413.
//   - Response headers for an API that only ever returns JSON: nothing may
//     be MIME-sniffed into something executable, framed, or cached (account
//     data and access tokens have no business in a browser or proxy cache),
//     and no referrer leaks.
func securityMiddleware(next http.Handler, maxBodyBytes int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")

		if r.ContentLength > maxBodyBytes {
			h.Set("Content-Type", "application/json")
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request_body_too_large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

		next.ServeHTTP(w, r)
	})
}

// proxyErrorHandler replaces httputil.ReverseProxy's default (log + bare
// 502) so that a body cut off by securityMiddleware's MaxBytesReader is
// reported as what it is, 413, rather than as a backend failure.
func proxyErrorHandler(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		w.Header().Set("Content-Type", "application/json")
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request_body_too_large")
		return
	}
	log.Printf("gateway: proxy error %s %s: %v", r.Method, r.URL.Path, err)
	w.WriteHeader(http.StatusBadGateway)
}
