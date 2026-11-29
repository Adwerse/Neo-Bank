package main

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	registerCooldown = 60 * time.Second

	defaultVerifyCodesPerDay = 10
	defaultResetCodesPerDay  = 5
	codeIssueWindow          = 24 * time.Hour

	codesIssuedKeyPrefix = "codes-issued:"
)

// codeLimits caps how many codes of each purpose one email can be sent
// per day.
//
// A code is 6 digits with 5 guesses, and each new code brings 5 fresh
// guesses. /register had no cooldown at all and /forgot-password allowed a
// new code every minute, so the 5-guess limit bounded nothing: a script
// could request codes in a loop and keep guessing — about 200,000 requests
// to verify a mailbox it does not own, or roughly a 0.7% chance per day of
// resetting someone's password, without end. With these caps the most
// anyone gets is perDay*5 guesses at a 1-in-a-million code per day.
type codeLimits struct {
	verifyPerDay int64
	resetPerDay  int64
}

// takeCodeIssue spends one unit of email's daily budget for purpose and
// reports whether there was budget left. It is keyed on the email alone
// and runs before any database lookup, so its answer is the same whether
// or not an account exists. The window starts at the first code of the
// day and is not extended by later requests.
func takeCodeIssue(ctx context.Context, rdb *redis.Client, purpose, email string, perDay int64) (bool, error) {
	key := codesIssuedKeyPrefix + purpose + ":" + email
	var count *redis.IntCmd
	if _, err := rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		count = pipe.Incr(ctx, key)
		pipe.ExpireNX(ctx, key, codeIssueWindow)
		return nil
	}); err != nil {
		return false, err
	}
	return count.Val() <= perDay, nil
}
