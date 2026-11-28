package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/smtp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const forgotPasswordCooldown = 60 * time.Second

func forgotPasswordHandler(pool *pgxpool.Pool, rdb *redis.Client, smtpAddr, smtpFrom string, limits codeLimits) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		var req struct {
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request_body")
			return
		}
		req.Email = normalizeEmail(req.Email)
		if !validEmail(req.Email) {
			writeJSONError(w, http.StatusBadRequest, "invalid_email")
			return
		}

		ctx := r.Context()

		allowed, err := rdb.SetNX(ctx, "forgot-password:"+req.Email, "1", forgotPasswordCooldown).Result()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		if !allowed {
			writeJSONError(w, http.StatusTooManyRequests, "verification_code_cooldown")
			return
		}

		// Over the daily budget the response is the usual uniform 200, but
		// no code is issued: a distinct error here would tell a caller the
		// budget was being spent, and the legitimate owner already has the
		// codes sent earlier today.
		withinBudget, err := takeCodeIssue(ctx, rdb, "password_reset", req.Email, limits.resetPerDay)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		if !withinBudget {
			log.Printf("auth-svc: daily password-reset code limit reached for an email; no code issued")
			writeForgotPasswordAccepted(w)
			return
		}

		code, err := generateCode()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}

		issued, err := issuePasswordResetCode(ctx, pool, req.Email, hashCode(code))
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}

		// Only ever send mail when the account actually exists, but always
		// return the same response either way — and never let a send
		// failure surface as a different status, or "exists but SMTP
		// flaked" becomes distinguishable from "doesn't exist".
		if issued {
			if err := sendPasswordResetEmail(smtpAddr, smtpFrom, req.Email, code); err != nil {
				log.Printf("auth-svc: failed to send password reset email to %s: %v", req.Email, err)
			}
		}

		writeForgotPasswordAccepted(w)
	}
}

// writeForgotPasswordAccepted is the one response /forgot-password gives
// for every well-formed request that is not rate limited, whether or not
// the account exists and whether or not a code was actually issued.
func writeForgotPasswordAccepted(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "if the email is registered, a reset code has been sent"})
}

// issuePasswordResetCode issues a password_reset verification code for the
// user with the given email, if one exists. issued is false, with no error,
// when the email doesn't match any user.
func issuePasswordResetCode(ctx context.Context, pool *pgxpool.Pool, email, codeHash string) (issued bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var userID string
	err = tx.QueryRow(ctx, "SELECT id FROM users WHERE email = $1 FOR UPDATE", email).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if err := invalidateAndIssueCode(ctx, tx, userID, "password_reset", codeHash); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func sendPasswordResetEmail(addr, from, to, code string) error {
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Reset your Neo-Bank password\r\n\r\n"+
		"Your password reset code is: %s\r\nIt expires in 10 minutes.\r\n", from, to, code)
	return smtp.SendMail(addr, nil, from, []string{to}, []byte(msg))
}

func resetPasswordHandler(pool *pgxpool.Pool, rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		var req struct {
			Email       string `json:"email"`
			Code        string `json:"code"`
			NewPassword string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request_body")
			return
		}
		req.Email = normalizeEmail(req.Email)
		if len(req.NewPassword) < 8 {
			writeJSONError(w, http.StatusBadRequest, "password_too_short")
			return
		}

		ctx := r.Context()
		outcome, userID, err := resetPassword(ctx, pool, req.Email, req.Code, req.NewPassword)
		if err != nil {
			writeHashError(w, err)
			return
		}

		switch outcome {
		case verifyUserNotFound, verifyNoActiveCode:
			// Merged on purpose: unlike /verify-email (only ever reached
			// right after /register, which already reveals registration
			// status via its own 409), this endpoint is reachable cold with
			// a guessed code for any email. Distinguishing "no such user"
			// from "no code was ever requested" would reopen the exact
			// enumeration hole /forgot-password's uniform response closes.
			writeJSONError(w, http.StatusBadRequest, "invalid_reset_code")
			return
		case verifyCodeExpired:
			writeJSONError(w, http.StatusBadRequest, "verification_code_expired")
			return
		case verifyTooManyAttempts:
			writeJSONError(w, http.StatusBadRequest, "too_many_verification_attempts")
			return
		case verifyWrongCode:
			writeJSONError(w, http.StatusBadRequest, "invalid_verification_code")
			return
		}

		// The password change already committed — that's the guarantee
		// that matters. A Redis hiccup here shouldn't turn into a 500 that
		// falsely tells the client their reset failed; log it instead so
		// it's visible that old sessions may still be live.
		if err := revokeAllUserRefreshTokens(ctx, rdb, userID); err != nil {
			log.Printf("auth-svc: failed to revoke refresh tokens for user %s after password reset: %v", userID, err)
		}

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"status": "password_reset"})
	}
}

// resetPassword validates a password_reset code exactly like
// consumeVerificationCode does for email verification, and on success
// updates the user's password_hash. The returned userID is only valid when
// outcome is verifyOK.
func resetPassword(ctx context.Context, pool *pgxpool.Pool, email, code, newPassword string) (outcome verifyOutcome, userID string, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback(ctx)

	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE email = $1", email).Scan(&userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return verifyUserNotFound, "", nil
		}
		return 0, "", err
	}

	outcome, _, err = consumeVerificationCode(ctx, tx, userID, "password_reset", code)
	if err != nil {
		return 0, "", err
	}
	if outcome != verifyOK {
		return outcome, "", tx.Commit(ctx)
	}

	newHash, err := hashPassword(ctx, newPassword)
	if err != nil {
		return 0, "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE users SET password_hash = $1, updated_at = now() WHERE id = $2", newHash, userID); err != nil {
		return 0, "", err
	}

	return verifyOK, userID, tx.Commit(ctx)
}

// revokeAllUserRefreshTokens deletes every outstanding refresh token issued
// to userID, plus the tracking set itself, forcing re-login everywhere.
func revokeAllUserRefreshTokens(ctx context.Context, rdb *redis.Client, userID string) error {
	setKey := userRefreshKeyPrefix + userID
	tokens, err := rdb.SMembers(ctx, setKey).Result()
	if err != nil {
		return err
	}

	keys := make([]string, 0, len(tokens)+1)
	for _, token := range tokens {
		keys = append(keys, refreshKeyPrefix+token)
	}
	keys = append(keys, setKey)

	return rdb.Del(ctx, keys...).Err()
}
