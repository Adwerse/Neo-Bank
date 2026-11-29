package svcauth

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const testToken = "0123456789abcdef0123456789abcdef"

func TestValidateToken(t *testing.T) {
	if err := ValidateToken(""); err == nil {
		t.Error("empty token accepted")
	}
	if err := ValidateToken(strings.Repeat("a", MinTokenLength-1)); err == nil {
		t.Error("short token accepted")
	}
	if err := ValidateToken(testToken); err != nil {
		t.Errorf("valid token rejected: %v", err)
	}
}

// newTestServer serves the standard health service under its real name
// (exempt from auth) and a copy of it registered as test.Guarded, which
// stands in for any internal API without needing a generated test proto.
func newTestServer(t *testing.T) *bufconn.Listener {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(ServerOptions(testToken)...)
	hs := health.NewServer()
	healthpb.RegisterHealthServer(srv, hs)
	guarded := healthpb.Health_ServiceDesc
	guarded.ServiceName = "test.Guarded"
	srv.RegisterService(&guarded, hs)
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	return lis
}

func dial(t *testing.T, lis *bufconn.Listener, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	opts = append(opts,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
	)
	conn, err := grpc.NewClient("passthrough:///bufnet", opts...)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestAuthorize(t *testing.T) {
	ctxWith := func(token string) context.Context {
		return metadataContext(token)
	}
	cases := []struct {
		name   string
		ctx    context.Context
		method string
		want   codes.Code
	}{
		{"no metadata", context.Background(), "/ledger.v1.LedgerService/Deposit", codes.Unauthenticated},
		{"wrong token", ctxWith("nope"), "/ledger.v1.LedgerService/Deposit", codes.Unauthenticated},
		{"right token", ctxWith(testToken), "/ledger.v1.LedgerService/Deposit", codes.OK},
		{"health exempt", context.Background(), "/grpc.health.v1.Health/Check", codes.OK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := status.Code(authorize(tc.ctx, tc.method, testToken)); got != tc.want {
				t.Errorf("code = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHealthCheckNeedsNoToken(t *testing.T) {
	lis := newTestServer(t)
	conn := dial(t, lis)
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("health check without token: %v", err)
	}
}

func TestDialOptionSendsToken(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	var seen string
	srv := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		seen = tokenFromContext(ctx)
		return handler(ctx, req)
	}))
	healthpb.RegisterHealthServer(srv, health.NewServer())
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)

	conn := dial(t, lis, DialOption(testToken))
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("check: %v", err)
	}
	if seen != testToken {
		t.Errorf("server saw token %q, want %q", seen, testToken)
	}
}

func TestRequireHTTP(t *testing.T) {
	h := RequireHTTP(testToken, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		header string
		want   int
	}{
		{"", http.StatusUnauthorized},
		{"wrong", http.StatusUnauthorized},
		{testToken, http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodGet, "/abc", nil)
		if tc.header != "" {
			req.Header.Set(HTTPHeader, tc.header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("header %q: status = %d, want %d", tc.header, rec.Code, tc.want)
		}
	}
}

func TestReflectionDisabledByDefault(t *testing.T) {
	t.Setenv("GRPC_REFLECTION", "")
	if ReflectionEnabled() {
		t.Error("reflection enabled without GRPC_REFLECTION=true")
	}
	t.Setenv("GRPC_REFLECTION", "true")
	if !ReflectionEnabled() {
		t.Error("reflection disabled with GRPC_REFLECTION=true")
	}
}

func TestGuardedRPCRequiresToken(t *testing.T) {
	lis := newTestServer(t)
	req, resp := &healthpb.HealthCheckRequest{}, &healthpb.HealthCheckResponse{}

	err := dial(t, lis).Invoke(context.Background(), "/test.Guarded/Check", req, resp)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("without token: err = %v, want Unauthenticated", err)
	}
	err = dial(t, lis, DialOption("wrong-token-wrong-token-wrong-token")).Invoke(context.Background(), "/test.Guarded/Check", req, resp)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong token: err = %v, want Unauthenticated", err)
	}
	if err := dial(t, lis, DialOption(testToken)).Invoke(context.Background(), "/test.Guarded/Check", req, resp); err != nil {
		t.Fatalf("right token: %v", err)
	}
}

func metadataContext(token string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(metadataKey, token))
}

func tokenFromContext(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	if v := md.Get(metadataKey); len(v) > 0 {
		return v[0]
	}
	return ""
}
