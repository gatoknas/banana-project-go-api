package middleware_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap"
	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/models"
)

type mockOIDCVerifier struct {
	verifyFunc func(ctx context.Context, token string) (*auth.OIDCClaims, error)
}

func (m *mockOIDCVerifier) Verify(ctx context.Context, token string) (*auth.OIDCClaims, error) {
	return m.verifyFunc(ctx, token)
}

type mockUserResolver struct {
	resolveFunc func(ctx context.Context, info auth.OIDCClaims) (*models.User, error)
}

func (m *mockUserResolver) ResolveOIDCUser(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
	return m.resolveFunc(ctx, info)
}

func TestRequireAuthWithConfig(t *testing.T) {
	t.Setenv("JWT_SECRET", "unit-test-secret-key")

	legacyAccess, err := auth.GenerateToken(10, "legacyadmin", auth.RoleAdmin)
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	legacyRefresh, err := auth.GenerateRefreshToken(10, "legacyadmin", auth.RoleAdmin)
	if err != nil {
		t.Fatalf("GenerateRefreshToken: %v", err)
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	oidcTokenObj := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"sub": "ak-sub-1",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	oidcToken, err := oidcTokenObj.SignedString(rsaKey)
	if err != nil {
		t.Fatalf("SignedString: %v", err)
	}

	noneToken := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiIxIn0."

	okVerifier := &mockOIDCVerifier{
		verifyFunc: func(ctx context.Context, token string) (*auth.OIDCClaims, error) {
			return &auth.OIDCClaims{
				Subject:  "ak-sub-1",
				Username: "ana",
				Email:    "ana@ayurami.com",
				FullName: "Ana",
				Role:     auth.RoleAdmin,
			}, nil
		},
	}
	okResolver := &mockUserResolver{
		resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
			return &models.User{ID: 42, Username: info.Username, Role: info.Role, IsActive: true}, nil
		},
	}

	tests := []struct {
		name         string
		cfg          middleware.AuthConfig
		authHeader   string
		wantStatus   int
		wantUserID   int64
		wantProvider string
	}{
		{
			name:       "missing authorization header",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "invalid bearer format",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Basic abc",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "malformed token",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Bearer not-a-jwt",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unsupported alg none rejected",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Bearer " + noneToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:         "dual mode accepts legacy HS256 access token",
			cfg:          middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader:   "Bearer " + legacyAccess,
			wantStatus:   http.StatusOK,
			wantUserID:   10,
			wantProvider: "legacy",
		},
		{
			name:       "dual mode rejects legacy refresh token as bearer",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Bearer " + legacyRefresh,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:         "dual mode accepts OIDC RS256 token and resolves local user",
			cfg:          middleware.AuthConfig{Mode: auth.AuthModeDual, OIDCVerifier: okVerifier, UserResolver: okResolver, Logger: zap.NewNop()},
			authHeader:   "Bearer " + oidcToken,
			wantStatus:   http.StatusOK,
			wantUserID:   42,
			wantProvider: "oidc",
		},
		{
			name:       "oidc-only mode rejects legacy HS256 token",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeOIDC, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Bearer " + legacyAccess,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "legacy mode rejects OIDC RS256 token",
			cfg:        middleware.AuthConfig{Mode: auth.AuthModeLegacy, OIDCVerifier: okVerifier, UserResolver: okResolver},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "oidc verifier missing authorized role returns 403",
			cfg: middleware.AuthConfig{
				Mode: auth.AuthModeDual,
				OIDCVerifier: &mockOIDCVerifier{
					verifyFunc: func(ctx context.Context, token string) (*auth.OIDCClaims, error) {
						return nil, auth.ErrNoValidRole
					},
				},
				UserResolver: okResolver,
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name: "oidc verifier generic failure returns 401",
			cfg: middleware.AuthConfig{
				Mode: auth.AuthModeDual,
				OIDCVerifier: &mockOIDCVerifier{
					verifyFunc: func(ctx context.Context, token string) (*auth.OIDCClaims, error) {
						return nil, errors.New("bad signature")
					},
				},
				UserResolver: okResolver,
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "inactive local user returns 403",
			cfg: middleware.AuthConfig{
				Mode:         auth.AuthModeDual,
				OIDCVerifier: okVerifier,
				UserResolver: &mockUserResolver{
					resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
						return nil, auth.ErrUserInactive
					},
				},
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name: "external_sub linkage conflict returns 403",
			cfg: middleware.AuthConfig{
				Mode:         auth.AuthModeDual,
				OIDCVerifier: okVerifier,
				UserResolver: &mockUserResolver{
					resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
						return nil, auth.ErrExternalSubConflict
					},
				},
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name: "resolver unexpected db error returns 500",
			cfg: middleware.AuthConfig{
				Mode:         auth.AuthModeDual,
				OIDCVerifier: okVerifier,
				UserResolver: &mockUserResolver{
					resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
						return nil, errors.New("pg connection reset")
					},
				},
				Logger: zap.NewNop(),
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "nil user resolver returns 500",
			cfg: middleware.AuthConfig{
				Mode:         auth.AuthModeDual,
				OIDCVerifier: okVerifier,
				UserResolver: nil,
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotClaims *auth.Claims
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, _ := auth.GetAyuramiClaims(r.Context())
				gotClaims = c
				w.WriteHeader(http.StatusOK)
			})

			mw := middleware.RequireAuthWithConfig(tt.cfg)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			w := httptest.NewRecorder()

			mw(next).ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", w.Code, tt.wantStatus, w.Body.String())
			}
			if tt.wantStatus == http.StatusOK {
				if gotClaims == nil {
					t.Fatal("expected claims in request context")
				}
				if gotClaims.UserID != tt.wantUserID {
					t.Errorf("UserID = %d, want %d", gotClaims.UserID, tt.wantUserID)
				}
				if gotClaims.AuthProvider != tt.wantProvider {
					t.Errorf("AuthProvider = %q, want %q", gotClaims.AuthProvider, tt.wantProvider)
				}
			}
		})
	}

	t.Run("RequireAuth legacy wrapper accepts legacy token", func(t *testing.T) {
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/products", nil)
		req.Header.Set("Authorization", "Bearer "+legacyAccess)
		w := httptest.NewRecorder()
		middleware.RequireAuth(next).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})
}
