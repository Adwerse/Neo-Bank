# auth-svc

Owns the user: credentials, sessions, and profile. The only service with a
name field of any kind — nobody else stores one.

**Owns:** `users` (email, password hash, status), `verification_codes`,
refresh-token state in Redis, `display_name`/`avatar_key` on the user row,
and the `avatars` bucket in MinIO (via presigned URLs — bytes never pass
through this service).

It is the only holder of the Ed25519 private key (`JWT_PRIVATE_KEY`) that
signs access tokens; everything else verifies them with the public key and
cannot mint one (see `pkg/authn`).

The refresh token never appears in a response body. `/login` and `/refresh`
set it as the HttpOnly, `SameSite=Strict` cookie `neobank_refresh`;
`/refresh` and `/logout` read it from there, and `/logout` clears it. It is
`Secure` unless `COOKIE_SECURE=false` (plain-http local development only).

Failed logins are counted in Redis per email and per client IP
(`LOGIN_MAX_FAILURES_PER_EMAIL`, default 10, and `LOGIN_MAX_FAILURES_PER_IP`,
default 50, per `LOGIN_FAILURE_WINDOW`, default 15m); at the limit `/login`
answers 429 with `Retry-After`. The client IP is read from `X-Forwarded-For`,
skipping `TRUSTED_PROXY_HOPS` proxy entries from the right (0 under compose,
2 on OpenShift, where the router and the web app's nginx sit in front of the
gateway). At most `ARGON2_MAX_CONCURRENCY` (default: CPU
count) password hashes run at once; a request that cannot get a slot within
five seconds gets 503 `server_busy` instead of adding 19 MiB to the heap.

Codes are rationed per email: one per minute on each of `/register`,
`/resend-verification` and `/forgot-password`, and per day at most
`VERIFY_CODES_PER_DAY` (default 10, shared by register and resend) and
`RESET_CODES_PER_DAY` (default 5). With 5 guesses per code, that bounds
guessing at a 6-digit code to a few dozen tries per address per day.

**API:** `POST /register`, `/verify-email`, `/login`, `/refresh`, `/logout`,
`GET`/`PATCH /profile`, `POST /profile/avatar/upload-url`,
`POST /profile/avatar/confirm`.

**Publishes:** `UserActivated` (on email verification) and `ProfileUpdated`
(on a display-name change) to `user.events`, through the same transactional
outbox as every other producer in this repo — never a direct Kafka write.

**Talks to:** its own Postgres schema, Redis (refresh tokens, rate limits),
MinIO (avatar objects). Calls no other service.

Full reasoning — avatar validation pipeline, token-storage trade-off,
`display_name` spoofing checks: root [README](../../README.md).
