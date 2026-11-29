package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultLoginMaxFailuresPerEmail = 10
	defaultLoginMaxFailuresPerIP    = 50
	defaultLoginFailureWindow       = 15 * time.Minute

	loginFailEmailKeyPrefix = "login-fail:email:"
	loginFailIPKeyPrefix    = "login-fail:ip:"
)

// loginLimiter counts failed logins in Redis, per email and per client IP,
// in a fixed window that starts at the first failure. /login had no limit
// at all, so a password could be guessed at whatever rate the server would
// answer.
//
// Only failures count, so a load test logging in hundreds of users from
// one machine never moves the per-IP counter. While either counter is at
// its limit, every login for that email or from that IP is refused, the
// correct password included — otherwise the limit would only slow
// guessing down, not stop it. The per-email limit does let an attacker
// lock one account out for a window by failing on purpose; that is the
// usual trade against unlimited guessing, and the window is short.
type loginLimiter struct {
	rdb         *redis.Client
	maxPerEmail int64
	maxPerIP    int64
	window      time.Duration
	// trustedProxyHops is TRUSTED_PROXY_HOPS; see clientIP.
	trustedProxyHops int
}

// blocked reports whether either counter is at its limit, and for how long
// the caller should wait.
func (l loginLimiter) blocked(ctx context.Context, ip, email string) (bool, time.Duration, error) {
	for _, c := range []struct {
		key string
		max int64
	}{
		{loginFailEmailKeyPrefix + email, l.maxPerEmail},
		{loginFailIPKeyPrefix + ip, l.maxPerIP},
	} {
		n, err := l.rdb.Get(ctx, c.key).Int64()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return false, 0, err
		}
		if n >= c.max {
			ttl, err := l.rdb.TTL(ctx, c.key).Result()
			if err != nil || ttl <= 0 {
				ttl = l.window
			}
			return true, ttl, nil
		}
	}
	return false, 0, nil
}

// recordFailure bumps both counters. EXPIRE NX starts the window on the
// first failure and leaves it alone afterwards, so repeated failures do
// not keep extending the lockout.
func (l loginLimiter) recordFailure(ctx context.Context, ip, email string) error {
	_, err := l.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, key := range []string{loginFailEmailKeyPrefix + email, loginFailIPKeyPrefix + ip} {
			pipe.Incr(ctx, key)
			pipe.ExpireNX(ctx, key, l.window)
		}
		return nil
	})
	return err
}

// reset clears the per-email counter after a successful login. The per-IP
// counter is left alone: one correct password must not wipe the record of
// an IP that has been guessing at many accounts.
func (l loginLimiter) reset(ctx context.Context, email string) error {
	return l.rdb.Del(ctx, loginFailEmailKeyPrefix+email).Err()
}

// clientIP returns the address of the client that started the request.
//
// Every proxy in front of auth-svc appends the address it received the
// request from to X-Forwarded-For, so the trustworthy entries are the ones
// at the right-hand end; anything to their left was supplied by the client
// and can be forged. The gateway's reverse proxy always appends the last
// entry. trustedHops is how many trusted proxies sit in front of the
// gateway, each having appended one more entry:
//
//   - 0 under docker compose: the gateway's own client is the client
//     (the Vite dev proxy adds no X-Forwarded-For).
//   - 2 on OpenShift: the router appends the browser's address, then the
//     web app's nginx appends the router's, then the gateway appends
//     nginx's. Taking the last entry there would put every user behind
//     nginx's one pod IP, turning the per-IP limit into a global switch
//     anyone could flip with 50 bad passwords.
//
// With fewer entries than expected it falls back to the leftmost one rather
// than guessing. This is only sound because auth-svc has no published port
// and is reachable only through the gateway.
func clientIP(r *http.Request, trustedHops int) string {
	var parts []string
	for _, value := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				parts = append(parts, part)
			}
		}
	}
	if len(parts) > 0 {
		i := len(parts) - 1 - trustedHops
		if i < 0 {
			i = 0
		}
		return parts[i]
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
