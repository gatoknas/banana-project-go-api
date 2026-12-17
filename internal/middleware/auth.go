package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"go.uber.org/zap"
	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/models"
)

// OIDCUserResolver resolves a verified OIDC identity into a local users row.
type OIDCUserResolver interface {
	ResolveOIDCUser(ctx context.Context, info auth.OIDCClaims) (*models.User, error)
}

// AuthConfig configures authentication verification for RequireAuthWithConfig.
type AuthConfig struct {
	Mode         auth.AuthMode
	OIDCVerifier auth.OIDCVerifier
	UserResolver OIDCUserResolver
	Logger       *zap.Logger
}

// RequireAuth validates legacy HS256 bearer tokens (kept for backward compatibility).
func RequireAuth(next http.Handler) http.Handler {
	return RequireAuthWithConfig(AuthConfig{Mode: auth.AuthModeLegacy})(next)
}

// RequireAuthWithConfig returns a middleware supporting legacy, dual, or strict OIDC authentication.
func RequireAuthWithConfig(cfg AuthConfig) func(http.Handler) http.Handler {
	mode := cfg.Mode
	if mode == "" {
		mode = auth.AuthModeLegacy
	}
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenString, err := extractBearerToken(r.Header.Get("Authorization"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}

			alg, err := auth.PeekTokenAlgorithm(tokenString)
			if err != nil {
				http.Error(w, "Unauthorized: invalid token", http.StatusUnauthorized)
				return
			}

			switch {
			case strings.HasPrefix(alg, "RS") || strings.HasPrefix(alg, "ES"):
				claims, status, msg := authenticateOIDC(r.Context(), mode, cfg.OIDCVerifier, cfg.UserResolver, logger, tokenString)
				if status != 0 {
					http.Error(w, msg, status)
					return
				}
				ctx := auth.WithAyuramiUser(r.Context(), claims)
				next.ServeHTTP(w, r.WithContext(ctx))

			case strings.HasPrefix(alg, "HS"):
				if mode == auth.AuthModeOIDC {
					http.Error(w, "Unauthorized: legacy authentication is disabled", http.StatusUnauthorized)
					return
				}
				claims, err := auth.ValidateToken(tokenString)
				if err != nil || claims.TokenType == "refresh" {
					http.Error(w, "Unauthorized: invalid token", http.StatusUnauthorized)
					return
				}
				claims.AuthProvider = "legacy"
				ctx := auth.WithAyuramiUser(r.Context(), claims)
				next.ServeHTTP(w, r.WithContext(ctx))

			default:
				http.Error(w, "Unauthorized: unsupported token algorithm", http.StatusUnauthorized)
			}
		})
	}
}

func extractBearerToken(authHeader string) (string, error) {
	if authHeader == "" {
		return "", errors.New("Unauthorized: missing Authorization header")
	}
	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || parts[0] != "Bearer" || strings.TrimSpace(parts[1]) == "" {
		return "", errors.New("Unauthorized: invalid header format, expected Bearer <token>")
	}
	return parts[1], nil
}

func authenticateOIDC(
	ctx context.Context,
	mode auth.AuthMode,
	verifier auth.OIDCVerifier,
	resolver OIDCUserResolver,
	logger *zap.Logger,
	tokenString string,
) (*auth.Claims, int, string) {
	if mode == auth.AuthModeLegacy || verifier == nil {
		return nil, http.StatusUnauthorized, "Unauthorized: OIDC authentication is not enabled"
	}

	oidcClaims, err := verifier.Verify(ctx, tokenString)
	if err != nil {
		if errors.Is(err, auth.ErrNoValidRole) {
			return nil, http.StatusForbidden, "Forbidden: user does not have an authorized role"
		}
		return nil, http.StatusUnauthorized, "Unauthorized: invalid token"
	}

	if resolver == nil {
		return nil, http.StatusInternalServerError, "Internal server error: user resolver not configured"
	}

	localUser, err := resolver.ResolveOIDCUser(ctx, *oidcClaims)
	if err != nil {
		if errors.Is(err, auth.ErrUserInactive) {
			return nil, http.StatusForbidden, "Forbidden: account is disabled"
		}
		if errors.Is(err, auth.ErrExternalSubConflict) {
			return nil, http.StatusForbidden, "Forbidden: account linkage conflict"
		}
		log := LoggerWithTrace(ctx, logger)
		log.Error("failed to resolve local user for OIDC identity", zap.String("sub", oidcClaims.Subject), zap.Error(err))
		return nil, http.StatusInternalServerError, "Internal server error"
	}

	return &auth.Claims{
		UserID:       localUser.ID,
		Username:     localUser.Username,
		Role:         localUser.Role,
		TokenType:    "access",
		ExternalSub:  oidcClaims.Subject,
		AuthProvider: "oidc",
	}, 0, ""
}
