package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func startTestJWKSServer(t *testing.T, pub ed25519.PublicKey, kid string) *httptest.Server {
	t.Helper()

	jwksPayload := map[string]any{
		"keys": []map[string]string{
			{
				"kty": "OKP",
				"crv": "Ed25519",
				"alg": "EdDSA",
				"use": "sig",
				"kid": kid,
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			},
		},
	}

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwksPayload)
	}))
}

func signTestToken(t *testing.T, priv ed25519.PrivateKey, kid string, claims betterAuthClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = kid
	signed, err := tok.SignedString(priv)
	if err != nil {
		t.Fatalf("failed to sign test token: %v", err)
	}
	return signed
}

func TestJWKSVerifierAndMiddleware(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate wrong ed25519 key: %v", err)
	}

	const (
		kid      = "tripmate-test-key"
		issuer   = "http://localhost:3000"
		audience = "http://localhost:3000"
	)

	jwksServer := startTestJWKSServer(t, pub, kid)
	defer jwksServer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	verifier, err := NewJWKSVerifier(ctx, jwksServer.URL, issuer, audience)
	if err != nil {
		t.Fatalf("NewJWKSVerifier failed: %v", err)
	}

	protected := RequireAuth(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromContext(r.Context())
		if !ok {
			http.Error(w, "missing identity", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(id)
	}))

	validToken := signTestToken(t, priv, kid, betterAuthClaims{
		Email: "atharva@example.com",
		Name:  "Atharva Srivastava",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user_123",
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	})

	expiredToken := signTestToken(t, priv, kid, betterAuthClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user_123",
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
		},
	})

	wrongSigToken := signTestToken(t, wrongPriv, kid, betterAuthClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user_123",
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
		},
	})

	wrongIssuerToken := signTestToken(t, priv, kid, betterAuthClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user_123",
			Issuer:    "https://evil.example.com",
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
		},
	})

	t.Run("valid token succeeds and populates identity", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("Authorization", "Bearer "+validToken)
		rec := httptest.NewRecorder()

		protected.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		var got Identity
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if got.UserID != "user_123" || got.Email != "atharva@example.com" {
			t.Errorf("unexpected identity: %+v", got)
		}
	})

	cases := []struct {
		name   string
		header string
	}{
		{name: "missing header", header: ""},
		{name: "malformed header", header: "Basic abc123"},
		{name: "expired token", header: "Bearer " + expiredToken},
		{name: "wrong signature", header: "Bearer " + wrongSigToken},
		{name: "wrong issuer", header: "Bearer " + wrongIssuerToken},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()

			protected.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("expected 401, got %d", rec.Code)
			}
		})
	}
}

func TestLazyJWKSVerifierRecoversAfterStartup(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}

	const (
		kid      = "tripmate-lazy-key"
		issuer   = "http://localhost:3000"
		audience = "http://localhost:3000"
	)

	var available atomic.Bool
	jwksPayload := map[string]any{
		"keys": []map[string]string{
			{
				"kty": "OKP",
				"crv": "Ed25519",
				"alg": "EdDSA",
				"use": "sig",
				"kid": kid,
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !available.Load() {
			http.Error(w, "starting up", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwksPayload)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	verifier, err := NewLazyJWKSVerifier(ctx, srv.URL, issuer, audience)
	if err != nil {
		t.Fatalf("NewLazyJWKSVerifier failed: %v", err)
	}

	protected := RequireAuth(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(id)
	}))

	validToken := signTestToken(t, priv, kid, betterAuthClaims{
		Email: "atharva@example.com",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user_lazy",
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
		},
	})

	req1 := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req1.Header.Set("Authorization", "Bearer "+validToken)
	rec1 := httptest.NewRecorder()
	protected.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized && rec1.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 401 or 503 while JWKS is unavailable, got %d", rec1.Code)
	}

	// Bring JWKS online and verify automatic recovery without restart.
	available.Store(true)

	req2 := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req2.Header.Set("Authorization", "Bearer "+validToken)
	rec2 := httptest.NewRecorder()
	protected.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 after JWKS recovery, got %d (%s)", rec2.Code, rec2.Body.String())
	}
}

func TestHasAtLeastRole(t *testing.T) {
	if !HasAtLeastRole(RoleOwner, RoleEditor) {
		t.Error("expected owner to satisfy editor role")
	}
	if !HasAtLeastRole(RoleEditor, RoleViewer) {
		t.Error("expected editor to satisfy viewer role")
	}
	if HasAtLeastRole(RoleViewer, RoleEditor) {
		t.Error("expected viewer not to satisfy editor role")
	}
	if HasAtLeastRole(Role("unknown"), RoleViewer) {
		t.Error("expected unknown role not to satisfy viewer role")
	}
}
