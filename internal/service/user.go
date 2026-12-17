package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
)

var (
	// ErrUserInactive is returned when a resolved local user account is disabled.
	ErrUserInactive = auth.ErrUserInactive
	// ErrExternalSubConflict is returned when an existing local username is already bound to a different OIDC subject.
	ErrExternalSubConflict = auth.ErrExternalSubConflict
)

// OIDCUserInfo aliases verified identity attributes extracted from an Authentik OIDC JWT.
type OIDCUserInfo = auth.OIDCClaims

type UserService struct {
	repo repository.UserRepository
	db   *sql.DB
}

func NewUserService(repo repository.UserRepository, db *sql.DB) *UserService {
	return &UserService{repo: repo, db: db}
}

func (s *UserService) GetUserByID(ctx context.Context, id int64) (*models.User, error) {
	return s.repo.GetByID(ctx, id)
}

func (s *UserService) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	return s.repo.GetByUsername(ctx, username)
}

func (s *UserService) ListUsers(ctx context.Context) ([]models.User, error) {
	return s.repo.List(ctx)
}

// ResolveOIDCUser resolves an Authentik OIDC identity to a local users row so
// foreign keys (such as sales.user_id) remain valid without storing passwords locally:
//  1. Look up by external_sub (fast path).
//  2. Fall back to one-time linking against an existing legacy user when preferred_username is explicit.
//  3. Otherwise JIT-provision a slim local user profile.
func (s *UserService) ResolveOIDCUser(ctx context.Context, info OIDCUserInfo) (*models.User, error) {
	sub := strings.TrimSpace(info.Subject)
	if sub == "" {
		return nil, errors.New("oidc subject is required")
	}
	if !isValidRole(info.Role) {
		return nil, fmt.Errorf("invalid oidc role %q", info.Role)
	}

	explicitUsername := strings.ToLower(strings.TrimSpace(info.Username))
	username := truncateRunes(deriveOIDCUsername(info, sub), 50)
	fullName := truncateRunes(strings.TrimSpace(info.FullName), 100)
	if fullName == "" {
		fullName = username
	}
	email := strings.ToLower(strings.TrimSpace(info.Email))
	var emailPtr *string
	if email != "" {
		emailPtr = &email
	}

	// 1. Fast path: lookup by immutable external_sub
	existing, err := s.repo.GetByExternalSub(ctx, sub)
	if err == nil {
		if !existing.IsActive {
			return nil, ErrUserInactive
		}
		if syncOIDCProfile(existing, fullName, emailPtr, info.Role) {
			if updateErr := s.repo.Update(ctx, existing); updateErr != nil {
				return nil, fmt.Errorf("failed to sync oidc user profile: %w", updateErr)
			}
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to query user by external_sub: %w", err)
	}

	// 2. Fallback: one-time link to existing local user ONLY when preferred_username is explicitly present
	if explicitUsername != "" {
		legacy, err := s.repo.GetByUsername(ctx, username)
		if err == nil {
			if !legacy.IsActive {
				return nil, ErrUserInactive
			}
			if legacy.ExternalSub != nil && *legacy.ExternalSub != "" && *legacy.ExternalSub != sub {
				return nil, ErrExternalSubConflict
			}
			legacy.ExternalSub = &sub
			syncOIDCProfile(legacy, fullName, emailPtr, info.Role)
			if updateErr := s.repo.Update(ctx, legacy); updateErr != nil {
				return nil, fmt.Errorf("failed to link legacy user to external_sub: %w", updateErr)
			}
			return legacy, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to query user by username for oidc link: %w", err)
		}
	}

	// 3. JIT-provision slim local user record
	newUser := &models.User{
		FullName:    fullName,
		Username:    username,
		ExternalSub: &sub,
		Email:       emailPtr,
		Role:        info.Role,
		IsActive:    true,
	}
	id, err := s.repo.Create(ctx, newUser)
	if err != nil {
		// Handle concurrent first-login race (e.g. SPA firing parallel /me and /dashboard calls)
		if raced, lookupErr := s.repo.GetByExternalSub(ctx, sub); lookupErr == nil {
			if !raced.IsActive {
				return nil, ErrUserInactive
			}
			return raced, nil
		}
		return nil, fmt.Errorf("failed to provision oidc user: %w", err)
	}
	newUser.ID = id
	return newUser, nil
}

func isValidRole(role string) bool {
	return role == "ayurami-admin" || role == "ayurami-salesperson"
}

func deriveOIDCUsername(info OIDCUserInfo, sub string) string {
	u := strings.ToLower(strings.TrimSpace(info.Username))
	if u != "" {
		return u
	}
	email := strings.ToLower(strings.TrimSpace(info.Email))
	if idx := strings.Index(email, "@"); idx > 0 {
		return email[:idx]
	}
	if len(sub) > 16 {
		return "oidc-" + sub[:16]
	}
	return "oidc-" + sub
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func syncOIDCProfile(u *models.User, fullName string, email *string, role string) bool {
	changed := false
	if fullName != "" && u.FullName != fullName {
		u.FullName = fullName
		changed = true
	}
	if u.Role != role {
		u.Role = role
		changed = true
	}
	if email != nil && (u.Email == nil || *u.Email != *email) {
		e := *email
		u.Email = &e
		changed = true
	}
	return changed
}
