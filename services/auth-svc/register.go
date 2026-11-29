package main

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/smtp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 2
	argonMemory  = 19 * 1024 // KiB
	argonThreads = 1
	argonKeyLen  = 32
	saltLen      = 16

	uniqueViolation = "23505"
)

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func registerHandler(pool *pgxpool.Pool, rdb *redis.Client, smtpAddr, smtpFrom string, limits codeLimits) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		var req registerRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request_body")
			return
		}
		req.Email = normalizeEmail(req.Email)

		if !validEmail(req.Email) {
			writeJSONError(w, http.StatusBadRequest, "invalid_email")
			return
		}
		if len(req.Password) < 8 {
			writeJSONError(w, http.StatusBadRequest, "password_too_short")
			return
		}

		ctx := r.Context()

		// Same cooldown /resend-verification has always had: every
		// register call for a pending email issues a fresh code (with 5
		// fresh guesses) and sends an email, so without it /register was
		// both a mail cannon and a way around the per-code attempt limit.
		allowed, err := rdb.SetNX(ctx, "register:"+req.Email, "1", registerCooldown).Result()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		if !allowed {
			writeJSONError(w, http.StatusTooManyRequests, "verification_code_cooldown")
			return
		}
		withinBudget, err := takeCodeIssue(ctx, rdb, "email_verify", req.Email, limits.verifyPerDay)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		if !withinBudget {
			writeJSONError(w, http.StatusTooManyRequests, "verification_code_daily_limit")
			return
		}

		passwordHash, err := hashPassword(ctx, req.Password)
		if err != nil {
			writeHashError(w, err)
			return
		}

		code, err := generateCode()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}

		conflict, err := registerUserAndIssueCode(ctx, pool, req.Email, passwordHash, hashCode(code))
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		// An address that already has an account gets the same 201 as a
		// new one; the difference goes to the mailbox, not the response.
		// A 409 here told anyone which emails are customers of the bank,
		// which made login's careful uniform answers pointless. Both
		// branches send exactly one email, so they also take about as long
		// and fail the same way when SMTP is down.
		send := func() error { return sendVerificationEmail(smtpAddr, smtpFrom, req.Email, code) }
		if conflict {
			send = func() error { return sendAccountExistsEmail(smtpAddr, smtpFrom, req.Email) }
		}
		if err := send(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "verification_email_send_failed")
			return
		}

		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]string{"status": "pending_verification"})
	}
}

// registerUserAndIssueCode creates a new user or, for one still pending
// verification, updates its password and reissues a code. It reports
// conflict=true when the email belongs to an active or suspended user.
func registerUserAndIssueCode(ctx context.Context, pool *pgxpool.Pool, email, passwordHash, codeHash string) (conflict bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var userID, status string
	err = tx.QueryRow(ctx, "SELECT id, status FROM users WHERE email = $1 FOR UPDATE", email).Scan(&userID, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx,
			"INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id",
			email, passwordHash,
		).Scan(&userID)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
				return true, nil
			}
			return false, err
		}

	case err != nil:
		return false, err

	case status != "pending_verification":
		return true, nil

	default:
		if _, err := tx.Exec(ctx,
			"UPDATE users SET password_hash = $1, updated_at = now() WHERE id = $2",
			passwordHash, userID,
		); err != nil {
			return false, err
		}
	}

	if err := invalidateAndIssueCode(ctx, tx, userID, "email_verify", codeHash); err != nil {
		return false, err
	}

	return false, tx.Commit(ctx)
}

// invalidateAndIssueCode invalidates any unused codes of the given purpose
// for the user and inserts a fresh one with a new 10-minute expiry. Callers
// must already be inside a transaction.
func invalidateAndIssueCode(ctx context.Context, tx pgx.Tx, userID, purpose, codeHash string) error {
	if _, err := tx.Exec(ctx,
		"UPDATE verification_codes SET used_at = now() WHERE user_id = $1 AND purpose = $2 AND used_at IS NULL",
		userID, purpose,
	); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO verification_codes (user_id, purpose, code_hash, expires_at, attempts_remaining)
		 VALUES ($1, $2, $3, now() + interval '10 minutes', 5)`,
		userID, purpose, codeHash,
	)
	return err
}

func hashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := crand.Read(salt); err != nil {
		return "", err
	}
	release, err := acquireArgonSlot(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

func generateCode() (string, error) {
	n, err := crand.Int(crand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// sendAccountExistsEmail answers a registration attempt for an address
// that already has an account. It tells the owner, and only the owner,
// what happened.
func sendAccountExistsEmail(addr, from, to string) error {
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: You already have a Neo-Bank account\r\n\r\n"+
		"Someone just tried to register a new Neo-Bank account with this email address.\r\n"+
		"You already have one, so nothing was created. Sign in as usual, or use\r\n"+
		"\"Forgot password\" if you no longer know your password.\r\n\r\n"+
		"If this wasn't you, you can ignore this email.\r\n", from, to)
	return smtp.SendMail(addr, nil, from, []string{to}, []byte(msg))
}

func sendVerificationEmail(addr, from, to, code string) error {
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Verify your Neo-Bank email\r\n\r\n"+
		"Your verification code is: %s\r\nIt expires in 10 minutes.\r\n", from, to, code)
	return smtp.SendMail(addr, nil, from, []string{to}, []byte(msg))
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
