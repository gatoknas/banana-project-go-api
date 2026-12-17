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

func TestRequireAuth_StrictOIDC(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	oidcToken, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"sub": "ak-sub-1",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(rsaKey)
	if err != nil {
		t.Fatalf("SignedString RS256: %v", err)
	}

	hsToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "legacy",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte("legacy-secret"))
	if err != nil {
		t.Fatalf("SignedString HS256: %v", err)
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
		name       string
		verifier   auth.OIDCVerifier
		resolver   middleware.OIDCUserResolver
		authHeader string
		wantStatus int
		wantUserID int64
	}{
		{
			name:       "missing authorization header",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "invalid bearer format",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "Basic abc",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "malformed token",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "Bearer not-a-jwt",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "legacy HS256 token rejected in strict OIDC mode",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "Bearer " + hsToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unsupported alg none rejected",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "Bearer " + noneToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "nil verifier returns 401",
			verifier:   nil,
			resolver:   okResolver,
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "valid OIDC RS256 token authenticates and resolves local user",
			verifier:   okVerifier,
			resolver:   okResolver,
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusOK,
			wantUserID: 42,
		},
		{
			name: "missing authorized role returns 403",
			verifier: &mockOIDCVerifier{
				verifyFunc: func(ctx context.Context, token string) (*auth.OIDCClaims, error) {
					return nil, auth.ErrNoValidRole
				},
			},
			resolver:   okResolver,
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name: "verifier failure returns 401",
			verifier: &mockOIDCVerifier{
				verifyFunc: func(ctx context.Context, token string) (*auth.OIDCClaims, error) {
					return nil, errors.New("bad signature")
				},
			},
			resolver:   okResolver,
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:     "inactive local user returns 403",
			verifier: okVerifier,
			resolver: &mockUserResolver{
				resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
					return nil, auth.ErrUserInactive
				},
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name:     "external_sub conflict returns 403",
			verifier: okVerifier,
			resolver: &mockUserResolver{
				resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
					return nil, auth.ErrExternalSubConflict
				},
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusForbidden,
		},
		{
			name:     "resolver db error returns 500",
			verifier: okVerifier,
			resolver: &mockUserResolver{
				resolveFunc: func(ctx context.Context, info auth.OIDCClaims) (*models.User, error) {
					return nil, errors.New("pg connection reset")
				},
			},
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "nil resolver returns 500",
			verifier:   okVerifier,
			resolver:   nil,
			authHeader: "Bearer " + oidcToken,
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotClaims *auth.Claims
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotClaims, _ = auth.GetAyuramiClaims(r.Context())
				w.WriteHeader(http.StatusOK)
			})

			mw := middleware.RequireAuth(tt.verifier, tt.resolver, zap.NewNop())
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
				if gotClaims == nil || gotClaims.UserID != tt.wantUserID || gotClaims.AuthProvider != "oidc" {
					t.Errorf("unexpected claims: %+v", gotClaims)
				}
			}
		})
	}
}
