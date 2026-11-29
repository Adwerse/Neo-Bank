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

// clientIP returns the address the gateway saw the request come from.
// httputil.ReverseProxy appends that address as the LAST X-Forwarded-For
// entry; anything before it was supplied by the client and cannot be
// trusted. This is only sound because auth-svc has no published port —
// every request arrives through the gateway (see docker-compose.yml).
func clientIP(r *http.Request) string {
	if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
		parts := strings.Split(strings.Join(values, ","), ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
