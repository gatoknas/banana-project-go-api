package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"go.uber.org/zap"
	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

type UserHandler struct {
	service *service.UserService
	logger  *zap.Logger
}

func NewUserHandler(s *service.UserService, logger *zap.Logger) *UserHandler {
	return &UserHandler{
		service: s,
		logger:  logger,
	}
}

// List handles GET /api/v1/users
// @Summary      List synced staff directory
// @Description  Retrieves all local staff profile projections synced from Authentik ordered alphabetically by name. User lifecycle mutations are managed in Authentik Admin Console. Requires the ayurami-admin role.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Success      200   {array}   models.User
// @Failure      500   {string}  string "Internal server error"
// @Router       /api/v1/users [get]
func (h *UserHandler) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	users, err := h.service.ListUsers(ctx)
	if err != nil {
		log.Error("failed to list users", zap.Error(err))
		http.Error(w, fmt.Sprintf("Internal error: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(users)
}

// Get handles GET /api/v1/users/{id}
// @Summary      Get user by ID
// @Description  Retrieves detailed local staff profile information synced from Authentik. Requires the ayurami-admin role.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Param        id    path      int  true  "User ID"
// @Success      200   {object}  models.User
// @Failure      400   {string}  string "Bad request"
// @Failure      404   {string}  string "User not found"
// @Failure      500   {string}  string "Internal server error"
// @Router       /api/v1/users/{id} [get]
func (h *UserHandler) Get(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		log.Warn("invalid user ID in get request", zap.String("id_str", idStr), zap.Error(err))
		http.Error(w, "Bad request: invalid user ID", http.StatusBadRequest)
		return
	}

	u, err := h.service.GetUserByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		log.Info("user not found", zap.Int64("id", id))
		http.Error(w, "User not found", http.StatusNotFound)
		return
	} else if err != nil {
		log.Error("failed to query user", zap.Int64("id", id), zap.Error(err))
		http.Error(w, fmt.Sprintf("Internal error: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(u)
}

// Me handles GET /api/v1/me
// @Summary      Get current authenticated user
// @Description  Returns the resolved local user profile, role, email, and authentication provider (oidc) for the caller. Requires ayurami-admin or ayurami-salesperson.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  models.MeResponse
// @Failure      401  {string}  string "Unauthorized"
// @Failure      404  {string}  string "User not found"
// @Failure      500  {string}  string "Internal server error"
// @Router       /api/v1/me [get]
func (h *UserHandler) Me(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)

	claims, ok := auth.GetAyuramiClaims(ctx)
	if !ok {
		http.Error(w, "Unauthorized: missing authentication context", http.StatusUnauthorized)
		return
	}

	u, err := h.service.GetUserByID(ctx, claims.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		log.Warn("authenticated user not found in local database", zap.Int64("user_id", claims.UserID))
		http.Error(w, "User not found", http.StatusNotFound)
		return
	} else if err != nil {
		log.Error("failed to query current user", zap.Int64("user_id", claims.UserID), zap.Error(err))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(models.MeResponse{
		ID:           u.ID,
		FullName:     u.FullName,
		Username:     u.Username,
		Email:        u.Email,
		Role:         u.Role,
		IsActive:     u.IsActive,
		ExternalSub:  u.ExternalSub,
		AuthProvider: "oidc",
	})
}
