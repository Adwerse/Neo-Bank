// Package svcauth authenticates service-to-service calls with a shared
// token.
//
// Before it existed, the internal gRPC services (ledger-svc, accounts-svc,
// fraud-svc) and accounts-svc's ops HTTP routes accepted any caller that
// could open a TCP connection. With ledger-svc's port published on the host
// that meant anyone on the network could call Deposit and mint money, or
// ExecuteTransfer between any two accounts. Every internal call now has to
// carry INTERNAL_SERVICE_TOKEN: in gRPC metadata for gRPC, in the
// X-Internal-Token header for HTTP.
//
// This is a shared secret, not mTLS: it proves "the caller was given the
// token", not which service it is. That is the right size for a compose
// network; per-service identity is what mTLS would add on top.
package svcauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	// EnvVar names the environment variable every internal caller and
	// server reads the token from.
	EnvVar = "INTERNAL_SERVICE_TOKEN"

	// MinTokenLength rejects tokens short enough to guess. 32 characters is
	// what `openssl rand -hex 16` produces; .env.example suggests 32 bytes
	// of hex (64 characters).
	MinTokenLength = 32

	// HTTPHeader carries the token on internal HTTP calls.
	HTTPHeader = "X-Internal-Token"

	// metadataKey carries the token on gRPC calls. gRPC metadata keys are
	// lower-case.
	metadataKey = "x-internal-token"

	// healthServicePrefix is exempt so a probe that only checks liveness
	// does not need the secret.
	healthServicePrefix = "/grpc.health.v1.Health/"
)

// ValidateToken reports whether token is usable as a service token.
func ValidateToken(token string) error {
	if len(token) < MinTokenLength {
		return fmt.Errorf("%s must be at least %d characters (generate one with `openssl rand -hex 32`)", EnvVar, MinTokenLength)
	}
	return nil
}

// TokenFromEnv reads and validates INTERNAL_SERVICE_TOKEN. It returns an
// error rather than exiting so each service keeps its own log prefix in
// the fatal message.
func TokenFromEnv() (string, error) {
	token := os.Getenv(EnvVar)
	if err := ValidateToken(token); err != nil {
		return "", err
	}
	return token, nil
}

func tokensEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// ServerOptions returns the interceptors that reject any RPC without the
// token, except the standard health service.
func ServerOptions(token string) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if err := authorize(ctx, info.FullMethod, token); err != nil {
				return nil, err
			}
			return handler(ctx, req)
		}),
		grpc.ChainStreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			if err := authorize(ss.Context(), info.FullMethod, token); err != nil {
				return err
			}
			return handler(srv, ss)
		}),
	}
}

// authorize decides on the method path the transport actually received
// (grpc.Method), not on info.FullMethod alone: generated unary handlers
// fill info.FullMethod from a compile-time constant, so it names the Go
// handler that runs rather than the path the caller asked for.
func authorize(ctx context.Context, fullMethod, token string) error {
	if m, ok := grpc.Method(ctx); ok {
		fullMethod = m
	}
	if strings.HasPrefix(fullMethod, healthServicePrefix) {
		return nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get(metadataKey)
	if len(values) != 1 || !tokensEqual(values[0], token) {
		return status.Error(codes.Unauthenticated, "missing or invalid internal service token")
	}
	return nil
}

// tokenCredentials attaches the token to every outgoing RPC.
type tokenCredentials struct{ token string }

func (c tokenCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{metadataKey: c.token}, nil
}

// RequireTransportSecurity is false because the compose network runs
// plaintext gRPC. With TLS added, this should flip to true so the token can
// never be sent in the clear.
func (tokenCredentials) RequireTransportSecurity() bool { return false }

// DialOption makes every RPC on a client connection carry the token.
func DialOption(token string) grpc.DialOption {
	return grpc.WithPerRPCCredentials(credentials.PerRPCCredentials(tokenCredentials{token: token}))
}

// RequireHTTP rejects requests whose X-Internal-Token header is missing or
// wrong, with 401 and a JSON error body like every other service error.
func RequireHTTP(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tokensEqual(r.Header.Get(HTTPHeader), token) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_internal_token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ReflectionEnabled reports whether gRPC server reflection should be
// registered. Reflection hands any caller a full map of the API, so it is
// off unless GRPC_REFLECTION=true is set explicitly for debugging.
func ReflectionEnabled() bool {
	return os.Getenv("GRPC_REFLECTION") == "true"
}
