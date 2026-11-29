package main

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"

	"neobank/pkg/tracing"
)

type route struct {
	prefix string
	addr   string
}

// routes lists the services whose whole subtree is client-facing, so the
// prefix can be proxied wholesale. accounts-svc is deliberately absent: its
// mux also carries ops routes (GET /{id}, PATCH /{id}/status) that no
// client may reach, so newHandler forwards an explicit allowlist of its
// paths instead. fraud-svc and notifications-svc are absent because they
// have no client API at all — proxying them only exposed internals.
func routes() []route {
	return []route{
		{"/auth", envOr("AUTH_SVC_ADDR", "auth-svc:8081")},
		{"/transfers", envOr("TRANSFERS_SVC_ADDR", "transfers-svc:8084")},
	}
}

// accountsClientRoutes are the only accounts-svc paths a client can reach
// through the gateway, as "/accounts" + path. Anything else under
// /accounts/ is answered with 404 by the gateway itself and never
// forwarded — see newHandler.
var accountsClientRoutes = []string{
	"GET /accounts/me",
	"GET /accounts/me/balance-history",
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// tracedReverseProxy builds a reverse proxy whose outbound requests carry
// the current trace.
//
// The Transport line is the whole reason this helper exists, and it is the
// single most load-bearing line in the gateway for tracing. The gateway is
// the ROOT of every trace: an inbound request from the browser has no
// traceparent header at all, so there is nothing for the proxy to "not
// strip" — httputil.ReverseProxy copies inbound headers faithfully and
// would still forward nothing, because the header does not exist yet. It
// has to be INJECTED from the server span this process just created, and
// tracing.Transport is what does that on the way out.
//
// Get this wrong and the failure is quiet and specific: Jaeger shows a
// one-span gateway trace, plus a completely separate root trace for
// transfers-svc and another for fraud-svc — three disconnected traces per
// request that each look individually fine.
func tracedReverseProxy(target *url.URL) *httputil.ReverseProxy {
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = tracing.Transport(nil)
	proxy.ErrorHandler = proxyErrorHandler
	return proxy
}

func newProxy(prefix, addr string) http.Handler {
	target := &url.URL{Scheme: "http", Host: addr}
	return http.StripPrefix(prefix, tracedReverseProxy(target))
}

// newNoStripProxy forwards the request path to addr completely unchanged —
// for the handful of transfers-svc routes (POST /deposits, GET
// /deposits/{id}, POST /webhooks/stripe) that live on transfers-svc's own
// mux as siblings of "/", not nested under an internal "/transfers"
// prefix the way newProxy's callers expect. Stripping a prefix like
// "/deposits" down to "/" here would silently misroute a deposit request
// to transfers-svc's transfer handler instead — see the callers in
// main.go for the full reasoning.
func newNoStripProxy(addr string) http.Handler {
	target := &url.URL{Scheme: "http", Host: addr}
	return tracedReverseProxy(target)
}
