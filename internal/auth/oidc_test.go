package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func makeRSAJWK(kid string, pub *rsa.PublicKey) map[string]any {
	return map[string]any{
		"kty": "RSA",
		"kid": kid,
		"use": "sig",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func makeECJWK(kid, crv string, pub *ecdsa.PublicKey) map[string]any {
	return map[string]any{
		"kty": "EC",
		"kid": kid,
		"use": "sig",
		"alg": "ES256",
		"crv": crv,
		"x":   base64.RawURLEncoding.EncodeToString(pub.X.Bytes()),
		"y":   base64.RawURLEncoding.EncodeToString(pub.Y.Bytes()),
	}
}

func signToken(t *testing.T, method jwt.SigningMethod, key any, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("failed to sign token: %v", err)
	}
	return signed
}

func TestParseAuthMode(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    AuthMode
		wantErr bool
	}{
		{name: "empty defaults to legacy", raw: "", want: AuthModeLegacy},
		{name: "legacy", raw: "legacy", want: AuthModeLegacy},
		{name: "dual uppercase trimmed", raw: "  DUAL ", want: AuthModeDual},
		{name: "oidc", raw: "oidc", want: AuthModeOIDC},
		{name: "invalid mode", raw: "saml", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseAuthMode(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseAuthMode(%q) error = %v, wantErr %v", tt.raw, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadOIDCConfigFromEnv(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		wantJWKS string
		wantRole string
		wantErr  bool
	}{
		{
			name:    "missing issuer returns error",
			env:     map[string]string{},
			wantErr: true,
		},
		{
			name: "multi issuer with derived jwks and default role claim",
			env: map[string]string{
				"OIDC_ISSUER_URLS": "https://auth.ayurami.com/application/o/ayurami-web/, https://auth.ayurami.com/application/o/ayurami-mobile-pos/",
				"OIDC_AUDIENCES":   "ayurami-web,ayurami-mobile-pos",
			},
			wantJWKS: "https://auth.ayurami.com/application/o/ayurami-web/jwks/",
			wantRole: "groups",
		},
		{
			name: "missing audiences returns error",
			env: map[string]string{
				"OIDC_ISSUER_URL": "https://auth.ayurami.com/application/o/ayurami-web/",
			},
			wantErr: true,
		},
		{
			name: "single issuer with explicit jwks and custom role claim",
			env: map[string]string{
				"OIDC_ISSUER_URL": "https://auth.ayurami.com/application/o/ayurami-web/",
				"OIDC_JWKS_URL":   "https://auth.ayurami.com/custom/jwks",
				"OIDC_AUDIENCES":  "ayurami-web",
				"OIDC_ROLE_CLAIM": "roles",
			},
			wantJWKS: "https://auth.ayurami.com/custom/jwks",
			wantRole: "roles",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"OIDC_ISSUER_URLS", "OIDC_ISSUER_URL", "OIDC_JWKS_URL", "OIDC_AUDIENCES", "OIDC_ROLE_CLAIM"} {
				t.Setenv(k, "")
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			cfg, err := LoadOIDCConfigFromEnv()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadOIDCConfigFromEnv() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if cfg.JWKSURL != tt.wantJWKS {
				t.Errorf("JWKSURL = %q, want %q", cfg.JWKSURL, tt.wantJWKS)
			}
			if cfg.RoleClaim != tt.wantRole {
				t.Errorf("RoleClaim = %q, want %q", cfg.RoleClaim, tt.wantRole)
			}
		})
	}
}

func TestPeekTokenAlgorithm(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	rsToken := signToken(t, jwt.SigningMethodRS256, rsaKey, "k1", jwt.MapClaims{"sub": "1"})
	hsToken := signToken(t, jwt.SigningMethodHS256, []byte("secret"), "", jwt.MapClaims{"sub": "1"})
	noAlgHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT"}`)) + ".e30.sig"

	tests := []struct {
		name    string
		token   string
		wantAlg string
		wantErr bool
	}{
		{name: "RS256 token", token: rsToken, wantAlg: "RS256"},
		{name: "HS256 token", token: hsToken, wantAlg: "HS256"},
		{name: "malformed token", token: "not-a-jwt", wantErr: true},
		{name: "invalid base64 header", token: "!!!.e30.sig", wantErr: true},
		{name: "missing alg in header", token: noAlgHeader, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			alg, err := PeekTokenAlgorithm(tt.token)
			if (err != nil) != tt.wantErr {
				t.Fatalf("PeekTokenAlgorithm() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && alg != tt.wantAlg {
				t.Errorf("got alg %q, want %q", alg, tt.wantAlg)
			}
		})
	}
}

func TestJWKSValidator_Verify(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ec key: %v", err)
	}

	var fetchCount atomic.Int32
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetchCount.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []any{
				makeRSAJWK("rsa-1", &rsaKey.PublicKey),
				makeECJWK("ec-1", "P-256", &ecKey.PublicKey),
				map[string]any{"kty": "RSA", "kid": "enc-ignored", "use": "enc", "n": "AA", "e": "AQAB"},
			},
		})
	}))
	defer jwksServer.Close()

	issuerWeb := "https://auth.ayurami.com/application/o/ayurami-web/"
	issuerMob := "https://auth.ayurami.com/application/o/ayurami-mobile-pos/"

	validator, err := NewJWKSValidator(OIDCConfig{
		Issuers:            []string{issuerWeb, issuerMob},
		JWKSURL:            jwksServer.URL,
		Audiences:          []string{"ayurami-web", "ayurami-mobile-pos"},
		RoleClaim:          "groups",
		CacheTTL:           5 * time.Minute,
		MinRefreshInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewJWKSValidator failed: %v", err)
	}

	now := time.Now()
	tests := []struct {
		name        string
		token       string
		wantRole    string
		wantSub     string
		wantErr     bool
		wantErrIs   error
	}{
		{
			name: "valid RS256 admin token",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":                issuerWeb,
				"aud":                "ayurami-web",
				"sub":                "uuid-admin-1",
				"preferred_username": "danie",
				"email":              "danie@ayurami.com",
				"name":               "Daniel Admin",
				"groups":             []string{"ayurami-salesperson", "ayurami-admin"},
				"exp":                now.Add(10 * time.Minute).Unix(),
			}),
			wantRole: RoleAdmin,
			wantSub:  "uuid-admin-1",
		},
		{
			name: "valid ES256 salesperson token from mobile issuer",
			token: signToken(t, jwt.SigningMethodES256, ecKey, "ec-1", jwt.MapClaims{
				"iss":                issuerMob,
				"aud":                []string{"ayurami-mobile-pos"},
				"sub":                "uuid-cashier-2",
				"preferred_username": "cajero1",
				"groups":             []string{"ayurami-salesperson"},
				"exp":                now.Add(10 * time.Minute).Unix(),
			}),
			wantRole: RoleSalesperson,
			wantSub:  "uuid-cashier-2",
		},
		{
			name: "expired token rejected",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "ayurami-web",
				"sub":    "uuid-1",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(-5 * time.Minute).Unix(),
			}),
			wantErr: true,
		},
		{
			name: "disallowed issuer rejected",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":    "https://evil.example.com/",
				"aud":    "ayurami-web",
				"sub":    "uuid-1",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr:   true,
			wantErrIs: ErrInvalidIssuer,
		},
		{
			name: "disallowed audience rejected",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "other-app",
				"sub":    "uuid-1",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr:   true,
			wantErrIs: ErrInvalidAudience,
		},
		{
			name: "missing authorized group rejected with ErrNoValidRole",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "ayurami-web",
				"sub":    "uuid-1",
				"groups": []string{"random-group"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr:   true,
			wantErrIs: ErrNoValidRole,
		},
		{
			name: "missing sub rejected",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "ayurami-web",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr: true,
		},
		{
			name: "HS256 algorithm confusion rejected",
			token: signToken(t, jwt.SigningMethodHS256, []byte("secret"), "rsa-1", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "ayurami-web",
				"sub":    "uuid-1",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr: true,
		},
		{
			name: "unknown kid triggers refresh then fails cleanly",
			token: signToken(t, jwt.SigningMethodRS256, rsaKey, "unknown-kid", jwt.MapClaims{
				"iss":    issuerWeb,
				"aud":    "ayurami-web",
				"sub":    "uuid-1",
				"groups": []string{"ayurami-admin"},
				"exp":    now.Add(10 * time.Minute).Unix(),
			}),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := validator.Verify(context.Background(), tt.token)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Verify() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
					t.Errorf("Verify() error = %v, want errors.Is(%v)", err, tt.wantErrIs)
				}
				return
			}
			if claims.Role != tt.wantRole {
				t.Errorf("Role = %q, want %q", claims.Role, tt.wantRole)
			}
			if claims.Subject != tt.wantSub {
				t.Errorf("Subject = %q, want %q", claims.Subject, tt.wantSub)
			}
		})
	}

	if fetchCount.Load() == 0 {
		t.Errorf("expected JWKS endpoint to be fetched at least once")
	}
}

func TestNewJWKSValidator_InvalidConfig(t *testing.T) {
	if _, err := NewJWKSValidator(OIDCConfig{}); err == nil {
		t.Fatal("expected error when issuers is empty")
	}
}
