package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"go.uber.org/zap"
	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/service"
)

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type LoginResponse struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refreshToken"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type AuthHandler struct {
	userService *service.UserService
	logger      *zap.Logger
}

func NewAuthHandler(us *service.UserService, logger *zap.Logger) *AuthHandler {
	return &AuthHandler{
		userService: us,
		logger:      logger,
	}
}

// Login handles POST /login
// @Summary      User Login (Deprecated)
// @Description  Deprecated: use Authentik OIDC PKCE at https://auth.ayurami.com. Authenticates a legacy local user and returns an HS256 JWT pair while AUTH_MODE is legacy or dual.
// @Deprecated
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        credentials  body      LoginRequest  true  "User Credentials"
// @Success      200          {object}  LoginResponse
// @Failure      400          {string}  string "Bad request: invalid JSON payload or missing username"
// @Failure      401          {string}  string "Unauthorized: invalid credentials"
// @Failure      403          {string}  string "Forbidden: account is inactive"
// @Failure      500          {string}  string "Internal server error"
// @Router       /login [post]
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Error("failed to decode login request", zap.Error(err))
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	username := strings.ToLower(strings.TrimSpace(req.Username))
	if username == "" {
		log.Warn("login attempt with empty username")
		http.Error(w, "Username is required", http.StatusBadRequest)
		return
	}

	user, err := h.userService.GetUserByUsername(ctx, username)
	if err == sql.ErrNoRows {
		log.Warn("login failed: user not found", zap.String("username", username))
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	} else if err != nil {
		log.Error("failed to query user on login", zap.String("username", username), zap.Error(err))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if !user.IsActive {
		log.Warn("login failed: user is inactive", zap.String("username", username))
		http.Error(w, "Account is disabled", http.StatusForbidden)
		return
	}

	if user.PasswordHash == "" {
		log.Warn("login failed: user is OIDC-managed without local password", zap.String("username", username))
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	}

	valid, err := auth.VerifyPassword(req.Password, user.PasswordHash)
	if err != nil {
		log.Error("failed to verify password hash", zap.String("username", username), zap.Error(err))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if !valid {
		log.Warn("login failed: invalid password", zap.String("username", username))
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	}

	token, err := auth.GenerateToken(user.ID, user.Username, user.Role)
	if err != nil {
		log.Error("failed to generate token", zap.Error(err), zap.String("username", username))
		http.Error(w, "Failed to generate token", http.StatusInternalServerError)
		return
	}

	refreshToken, err := auth.GenerateRefreshToken(user.ID, user.Username, user.Role)
	if err != nil {
		log.Error("failed to generate refresh token", zap.Error(err), zap.String("username", username))
		http.Error(w, "Failed to generate refresh token", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(LoginResponse{
		Token:        token,
		RefreshToken: refreshToken,
	}); err != nil {
		log.Error("failed to encode login response", zap.Error(err))
	}
}

// Refresh handles POST /refresh
// @Summary      Refresh JWT Token (Deprecated)
// @Description  Deprecated: use Authentik OIDC refresh tokens. Generates a new legacy HS256 token pair while AUTH_MODE is legacy or dual.
// @Deprecated
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        credentials  body      RefreshRequest  true  "Refresh Token"
// @Success      200          {object}  LoginResponse
// @Failure      400          {string}  string "Bad request"
// @Failure      401          {string}  string "Unauthorized: invalid refresh token"
// @Router       /refresh [post]
func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	var req RefreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Error("failed to decode refresh request", zap.Error(err))
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	if req.RefreshToken == "" {
		http.Error(w, "Refresh token is required", http.StatusBadRequest)
		return
	}

	claims, err := auth.ValidateToken(req.RefreshToken)
	if err != nil || claims.TokenType != "refresh" {
		log.Warn("invalid refresh token attempt")
		http.Error(w, "Invalid refresh token", http.StatusUnauthorized)
		return
	}

	// Optionally check if the user is still active here
	user, err := h.userService.GetUserByUsername(ctx, claims.Username)
	if err != nil || !user.IsActive {
		log.Warn("refresh failed: user inactive or not found", zap.String("username", claims.Username))
		http.Error(w, "User inactive or not found", http.StatusUnauthorized)
		return
	}

	newToken, err := auth.GenerateToken(claims.UserID, claims.Username, claims.Role)
	if err != nil {
		http.Error(w, "Failed to generate token", http.StatusInternalServerError)
		return
	}

	newRefreshToken, err := auth.GenerateRefreshToken(claims.UserID, claims.Username, claims.Role)
	if err != nil {
		http.Error(w, "Failed to generate refresh token", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(LoginResponse{
		Token:        newToken,
		RefreshToken: newRefreshToken,
	}); err != nil {
		log.Error("failed to encode refresh response", zap.Error(err))
	}
}
