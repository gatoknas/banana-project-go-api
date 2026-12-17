package models

import "time"

// User represents a system operator or cashier (Spanish: Usuario).
type User struct {
	// ID is the unique identifier (Spanish: ID).
	ID int64 `json:"id" db:"id"`
	// FullName is the operator's real name (Spanish: Nombre Completo).
	FullName string `json:"fullName" db:"full_name"`
	// Username is the login identifier (Spanish: Nombre de Usuario).
	Username string `json:"username" db:"username"`
	// PasswordHash is the secure cryptographic password hash (nullable for OIDC-provisioned users) (Spanish: Hash de Contraseña).
	PasswordHash string `json:"-" db:"password_hash"`
	// ExternalSub is the immutable OIDC subject identifier from Authentik (Spanish: Identificador Externo OIDC).
	ExternalSub *string `json:"externalSub,omitempty" db:"external_sub"`
	// Email is the operator's email address synced from Authentik (Spanish: Correo Electrónico).
	Email *string `json:"email,omitempty" db:"email"`
	// Role is the authorization role (e.g. ayurami-admin, ayurami-salesperson) (Spanish: Rol).
	Role string `json:"role" db:"role"`
	// IsActive defines if the user account is enabled (Spanish: Activo).
	IsActive bool `json:"isActive" db:"is_active"`
	// CreatedAt is the registration timestamp (Spanish: Creado En).
	CreatedAt time.Time `json:"createdAt" db:"created_at"`
}

// MeResponse represents the authenticated caller's resolved local profile and auth context.
type MeResponse struct {
	ID           int64   `json:"id"`
	FullName     string  `json:"fullName"`
	Username     string  `json:"username"`
	Email        *string `json:"email,omitempty"`
	Role         string  `json:"role"`
	IsActive     bool    `json:"isActive"`
	ExternalSub  *string `json:"externalSub,omitempty"`
	AuthProvider string  `json:"authProvider"`
}
