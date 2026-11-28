# gateway

The single entry point. Terminates JWTs, reverse-proxies every route to its
owning service by path prefix, and holds the WebSocket connection registry.

**Owns:** nothing persistent — no database, no domain data. JWT validation
(`jwtMiddleware`), the reverse-proxy routing table, the WebSocket connection
registry (`wsRegistry`), and the per-instance Kafka consumer group that turns
`transfer.events`/`account.events` into WS pushes.

**API:** proxies the client-facing HTTP surface of the other services
(`/auth/*`, `/transfers/*`, `/deposits`, `/profile*`, `/webhooks/stripe`,
and from accounts-svc only `GET /accounts/me` and
`GET /accounts/me/balance-history`) plus its own `GET /ws` WebSocket
endpoint (auth by first message, not the handshake). accounts-svc's ops
routes (`GET /{id}`, `PATCH /{id}/status`) and fraud-svc/notifications-svc
are never reachable through the gateway: every other `/accounts/*` path is
answered with 404 here.

**Hardening:** every request body is capped at `MAX_REQUEST_BODY_BYTES`
(default 1 MiB; over it the answer is 413 `request_body_too_large`), and every
response carries `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
`Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`,
`Referrer-Policy: no-referrer` and `Cache-Control: no-store` (`security.go`).
The web app's own CSP is added to the production build by
`frontend/vite.config.ts`.

**Consumes:** `transfer.events`, `account.events` — read with a fresh,
unique consumer group per instance (`LastOffset`), turned into
`{"type":"balance.changed"}`-style signals and pushed to the WS connections
of the one user each event names, never broadcast.

Full request-routing and WebSocket rationale: root [README](../README.md),
"Engineering highlights" and the Gateway sections further down.
