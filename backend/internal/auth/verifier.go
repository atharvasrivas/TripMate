package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

// ErrVerifierUnavailable indicates the remote JWKS endpoint could not be reached yet.
var ErrVerifierUnavailable = errors.New("authentication verifier unavailable")

// Identity represents the verified user extracted from a Better Auth JWT.
type Identity struct {
	UserID string `json:"userId"`
	Email  string `json:"email,omitempty"`
	Name   string `json:"name,omitempty"`
}

// Verifier validates raw Bearer JWT strings and returns the authenticated Identity.
type Verifier interface {
	Verify(tokenString string) (Identity, error)
}

type betterAuthClaims struct {
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
	jwt.RegisteredClaims
}

// JWKSVerifier verifies Better Auth EdDSA (Ed25519) JWTs against a remote JWKS endpoint.
type JWKSVerifier struct {
	keyfunc  jwt.Keyfunc
	issuer   string
	audience string
}

// NewJWKSVerifier creates a stateless EdDSA verifier backed by Better Auth's /api/auth/jwks endpoint.
func NewJWKSVerifier(ctx context.Context, jwksURL, issuer, audience string) (*JWKSVerifier, error) {
	trimmedURL := strings.TrimSpace(jwksURL)
	if trimmedURL == "" {
		return nil, errors.New("JWKS_URL must not be empty")
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, trimmedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build JWKS probe request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("probe JWKS endpoint: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned HTTP %d", resp.StatusCode)
	}

	k, err := keyfunc.NewDefaultCtx(ctx, []string{trimmedURL})
	if err != nil {
		return nil, fmt.Errorf("initialize JWKS keyfunc: %w", err)
	}

	return &JWKSVerifier{
		keyfunc:  k.Keyfunc,
		issuer:   strings.TrimSpace(issuer),
		audience: strings.TrimSpace(audience),
	}, nil
}

// Verify parses and validates an EdDSA JWT and extracts the user identity.
func (v *JWKSVerifier) Verify(tokenString string) (Identity, error) {
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithExpirationRequired(),
	}
	if v.issuer != "" {
		opts = append(opts, jwt.WithIssuer(v.issuer))
	}
	if v.audience != "" {
		opts = append(opts, jwt.WithAudience(v.audience))
	}

	claims := &betterAuthClaims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, v.keyfunc, opts...)
	if err != nil || !token.Valid {
		return Identity{}, fmt.Errorf("invalid token: %w", err)
	}

	sub := strings.TrimSpace(claims.Subject)
	if sub == "" {
		return Identity{}, errors.New("token missing subject claim")
	}

	return Identity{
		UserID: sub,
		Email:  strings.TrimSpace(claims.Email),
		Name:   strings.TrimSpace(claims.Name),
	}, nil
}

// LazyJWKSVerifier retries JWKS initialization on demand when the auth service starts after the backend.
type LazyJWKSVerifier struct {
	ctx      context.Context
	jwksURL  string
	issuer   string
	audience string

	mu       sync.Mutex
	verifier *JWKSVerifier
}

// NewLazyJWKSVerifier creates a verifier that attempts immediate JWKS setup and lazily retries if unavailable.
func NewLazyJWKSVerifier(ctx context.Context, jwksURL, issuer, audience string) (*LazyJWKSVerifier, error) {
	trimmedURL := strings.TrimSpace(jwksURL)
	if trimmedURL == "" {
		return nil, errors.New("JWKS_URL must not be empty")
	}

	lv := &LazyJWKSVerifier{
		ctx:      ctx,
		jwksURL:  trimmedURL,
		issuer:   strings.TrimSpace(issuer),
		audience: strings.TrimSpace(audience),
	}

	if v, err := NewJWKSVerifier(ctx, trimmedURL, issuer, audience); err == nil {
		lv.verifier = v
	}

	return lv, nil
}

// Ready reports whether the underlying JWKS keyfunc has been initialized.
func (l *LazyJWKSVerifier) Ready() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.verifier != nil
}

// Verify initializes the JWKS verifier if needed, then validates the JWT.
func (l *LazyJWKSVerifier) Verify(tokenString string) (Identity, error) {
	l.mu.Lock()
	v := l.verifier
	if v == nil {
		var err error
		v, err = NewJWKSVerifier(l.ctx, l.jwksURL, l.issuer, l.audience)
		if err != nil {
			l.mu.Unlock()
			return Identity{}, fmt.Errorf("%w: %v", ErrVerifierUnavailable, err)
		}
		l.verifier = v
	}
	l.mu.Unlock()

	return v.Verify(tokenString)
}
