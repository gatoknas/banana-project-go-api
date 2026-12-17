package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims holds the authenticated operator's resolved identity and role injected into request context.
type Claims struct {
	UserID       int64  `json:"id"`
	Username     string `json:"username"`
	Role         string `json:"role"`
	TokenType    string `json:"token_type"`
	ExternalSub  string `json:"external_sub,omitempty"`
	AuthProvider string `json:"auth_provider,omitempty"`
	jwt.RegisteredClaims
}

// AuthMode controls which authentication tokens are accepted by the API.
type AuthMode string

const (
	AuthModeLegacy AuthMode = "legacy"
	AuthModeDual   AuthMode = "dual"
	AuthModeOIDC   AuthMode = "oidc"

	RoleAdmin       = "ayurami-admin"
	RoleSalesperson = "ayurami-salesperson"

	defaultJWKSWaitTimeout    = 10 * time.Second
	defaultJWKSCacheTTL       = 15 * time.Minute
	defaultJWKSRefreshBackoff = 30 * time.Second
	maxJWKSResponseBytes      = 1 << 20 // 1 MiB
)

var (
	// ErrNoValidRole is returned when an OIDC token does not carry an allowed Ayurami role group.
	ErrNoValidRole = errors.New("oidc token does not contain an authorized role")
	// ErrInvalidIssuer is returned when the token's iss claim is not in the configured issuer allowlist.
	ErrInvalidIssuer = errors.New("oidc token issuer is not allowed")
	// ErrInvalidAudience is returned when the token's aud claim does not match any allowed audience.
	ErrInvalidAudience = errors.New("oidc token audience is not allowed")
	// ErrUnsupportedAlgorithm is returned when a JWT uses a non-asymmetric or unsupported alg.
	ErrUnsupportedAlgorithm = errors.New("unsupported jwt signing algorithm")
	// ErrUserInactive is returned when a resolved local user account is disabled.
	ErrUserInactive = errors.New("user account is disabled")
	// ErrExternalSubConflict is returned when an existing local username is already bound to a different OIDC subject.
	ErrExternalSubConflict = errors.New("username is already linked to a different OIDC subject")
)

// ParseAuthMode normalizes and validates AUTH_MODE (defaults to legacy when empty).
func ParseAuthMode(raw string) (AuthMode, error) {
	mode := AuthMode(strings.ToLower(strings.TrimSpace(raw)))
	if mode == "" {
		return AuthModeLegacy, nil
	}
	switch mode {
	case AuthModeLegacy, AuthModeDual, AuthModeOIDC:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid AUTH_MODE %q: must be legacy, dual, or oidc", raw)
	}
}

// OIDCConfig configures the Authentik OIDC JWT verifier.
type OIDCConfig struct {
	Issuers            []string
	JWKSURL            string
	Audiences          []string
	RoleClaim          string
	HTTPClient         *http.Client
	CacheTTL           time.Duration
	MinRefreshInterval time.Duration
}

// LoadOIDCConfigFromEnv builds OIDCConfig from environment variables.
// Supports both comma-separated OIDC_ISSUER_URLS and single OIDC_ISSUER_URL.
func LoadOIDCConfigFromEnv() (OIDCConfig, error) {
	issuers := splitCSV(os.Getenv("OIDC_ISSUER_URLS"))
	if single := strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")); single != "" {
		issuers = append(issuers, single)
	}
	issuers = normalizeIssuers(issuers)
	if len(issuers) == 0 {
		return OIDCConfig{}, errors.New("OIDC_ISSUER_URLS or OIDC_ISSUER_URL is required for OIDC authentication")
	}

	jwksURL := strings.TrimSpace(os.Getenv("OIDC_JWKS_URL"))
	if jwksURL == "" {
		jwksURL = issuers[0] + "/jwks/"
	}

	roleClaim := strings.TrimSpace(os.Getenv("OIDC_ROLE_CLAIM"))
	if roleClaim == "" {
		roleClaim = "groups"
	}

	audiences := splitCSV(os.Getenv("OIDC_AUDIENCES"))
	if len(audiences) == 0 {
		return OIDCConfig{}, errors.New("OIDC_AUDIENCES is required for OIDC authentication")
	}

	return OIDCConfig{
		Issuers:   issuers,
		JWKSURL:   jwksURL,
		Audiences: audiences,
		RoleClaim: roleClaim,
	}, nil
}

// OIDCClaims holds verified identity claims extracted from an Authentik OIDC JWT.
type OIDCClaims struct {
	Subject  string
	Username string
	Email    string
	FullName string
	Role     string
	Issuer   string
}

// OIDCVerifier validates an OIDC access/ID token and returns normalized claims.
type OIDCVerifier interface {
	Verify(ctx context.Context, tokenString string) (*OIDCClaims, error)
}

// JWKSValidator verifies asymmetric OIDC JWTs against a cached JWKS endpoint.
type JWKSValidator struct {
	issuers            map[string]struct{}
	jwksURL            string
	audiences          map[string]struct{}
	roleClaim          string
	httpClient         *http.Client
	parser             *jwt.Parser
	cacheTTL           time.Duration
	minRefreshInterval time.Duration

	refreshMu          sync.Mutex
	mu                 sync.RWMutex
	keys               map[string]crypto.PublicKey
	fetchedAt          time.Time
	lastRefreshAttempt time.Time
}

// NewJWKSValidator constructs a thread-safe OIDC JWT verifier backed by JWKS.
func NewJWKSValidator(cfg OIDCConfig) (*JWKSValidator, error) {
	normalized := normalizeIssuers(cfg.Issuers)
	if len(normalized) == 0 {
		return nil, errors.New("at least one OIDC issuer URL is required")
	}

	jwksURL := strings.TrimSpace(cfg.JWKSURL)
	if jwksURL == "" {
		jwksURL = normalized[0] + "/jwks/"
	}

	issuerSet := make(map[string]struct{}, len(normalized))
	for _, iss := range normalized {
		issuerSet[iss] = struct{}{}
	}

	audSet := make(map[string]struct{}, len(cfg.Audiences))
	for _, aud := range cfg.Audiences {
		if trimmed := strings.TrimSpace(aud); trimmed != "" {
			audSet[trimmed] = struct{}{}
		}
	}

	roleClaim := strings.TrimSpace(cfg.RoleClaim)
	if roleClaim == "" {
		roleClaim = "groups"
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultJWKSWaitTimeout}
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultJWKSCacheTTL
	}
	minRefresh := cfg.MinRefreshInterval
	if minRefresh <= 0 {
		minRefresh = defaultJWKSRefreshBackoff
	}

	return &JWKSValidator{
		issuers:   issuerSet,
		jwksURL:   jwksURL,
		audiences: audSet,
		roleClaim: roleClaim,
		httpClient: client,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512"}),
			jwt.WithExpirationRequired(),
			jwt.WithLeeway(30*time.Second),
		),
		cacheTTL:           cacheTTL,
		minRefreshInterval: minRefresh,
		keys:               make(map[string]crypto.PublicKey),
	}, nil
}

// Verify parses and cryptographically validates an Authentik OIDC JWT.
func (v *JWKSValidator) Verify(ctx context.Context, tokenString string) (*OIDCClaims, error) {
	rawClaims := jwt.MapClaims{}
	token, err := v.parser.ParseWithClaims(tokenString, rawClaims, func(t *jwt.Token) (any, error) {
		switch t.Method.(type) {
		case *jwt.SigningMethodRSA, *jwt.SigningMethodECDSA:
		default:
			return nil, fmt.Errorf("%w: %v", ErrUnsupportedAlgorithm, t.Header["alg"])
		}
		kid, _ := t.Header["kid"].(string)
		return v.resolveKey(ctx, kid)
	})
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("invalid oidc token: %w", err)
	}

	iss, _ := rawClaims.GetIssuer()
	normalizedIss := normalizeIssuer(iss)
	if _, ok := v.issuers[normalizedIss]; !ok {
		return nil, fmt.Errorf("%w: %q", ErrInvalidIssuer, iss)
	}

	if len(v.audiences) > 0 {
		auds, err := rawClaims.GetAudience()
		if err != nil || !hasMatchingAudience(auds, v.audiences) {
			return nil, ErrInvalidAudience
		}
	}

	sub, _ := rawClaims.GetSubject()
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return nil, errors.New("oidc token missing sub claim")
	}

	role, err := extractAyuramiRole(rawClaims, v.roleClaim)
	if err != nil {
		return nil, err
	}

	return &OIDCClaims{
		Subject:  sub,
		Username: stringClaim(rawClaims, "preferred_username"),
		Email:    stringClaim(rawClaims, "email"),
		FullName: stringClaim(rawClaims, "name"),
		Role:     role,
		Issuer:   normalizedIss,
	}, nil
}

// PeekTokenAlgorithm extracts the unverified JWT header "alg" solely for routing
// between asymmetric OIDC verification and legacy HS256 verification in dual mode.
func PeekTokenAlgorithm(tokenString string) (string, error) {
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed jwt")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", fmt.Errorf("invalid jwt header encoding: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return "", fmt.Errorf("invalid jwt header json: %w", err)
	}
	if header.Alg == "" {
		return "", errors.New("jwt header missing alg")
	}
	return header.Alg, nil
}

func (v *JWKSValidator) resolveKey(ctx context.Context, kid string) (crypto.PublicKey, error) {
	v.mu.RLock()
	key, found := v.lookupKeyLocked(kid)
	fresh := !v.fetchedAt.IsZero() && time.Since(v.fetchedAt) < v.cacheTTL
	v.mu.RUnlock()

	if found && fresh {
		return key, nil
	}

	if err := v.refreshKeys(ctx, kid); err != nil {
		if found {
			return key, nil
		}
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	key, found = v.lookupKeyLocked(kid)
	if !found {
		return nil, fmt.Errorf("jwks key not found for kid %q", kid)
	}
	return key, nil
}

func (v *JWKSValidator) lookupKeyLocked(kid string) (crypto.PublicKey, bool) {
	if kid != "" {
		k, ok := v.keys[kid]
		return k, ok
	}
	if len(v.keys) == 1 {
		for _, k := range v.keys {
			return k, true
		}
	}
	return nil, false
}

func (v *JWKSValidator) refreshKeys(ctx context.Context, kid string) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	now := time.Now()
	v.mu.RLock()
	_, found := v.lookupKeyLocked(kid)
	fresh := !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) < v.cacheTTL
	rateLimited := !v.lastRefreshAttempt.IsZero() && now.Sub(v.lastRefreshAttempt) < v.minRefreshInterval
	v.mu.RUnlock()

	if found && fresh {
		return nil
	}
	if rateLimited {
		return errors.New("jwks refresh rate limited")
	}

	v.mu.Lock()
	v.lastRefreshAttempt = now
	v.mu.Unlock()

	// Detach from caller cancellation so a single aborted client request cannot
	// fail a shared JWKS refresh and lock out concurrent callers during backoff.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultJWKSWaitTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return fmt.Errorf("failed to build jwks request: %w", err)
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch jwks from %s: %w", v.jwksURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks endpoint returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSResponseBytes))
	if err != nil {
		return fmt.Errorf("failed to read jwks body: %w", err)
	}

	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("failed to decode jwks json: %w", err)
	}

	parsed := make(map[string]crypto.PublicKey, len(doc.Keys))
	for _, rawKey := range doc.Keys {
		if rawKey.Use != "" && rawKey.Use != "sig" {
			continue
		}
		pub, err := rawKey.toPublicKey()
		if err != nil {
			continue
		}
		parsed[rawKey.Kid] = pub
	}
	if len(parsed) == 0 {
		return errors.New("jwks document contained no usable signing keys")
	}

	v.mu.Lock()
	v.keys = parsed
	v.fetchedAt = time.Now()
	v.mu.Unlock()
	return nil
}

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (k jwkKey) toPublicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nBytes) == 0 {
			return nil, errors.New("invalid rsa modulus")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eBytes) == 0 {
			return nil, errors.New("invalid rsa exponent")
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return nil, errors.New("rsa exponent overflows int64")
		}
		e := int(eBig.Int64())
		if e < 3 || e%2 == 0 {
			return nil, errors.New("invalid rsa exponent value")
		}
		return &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: e,
		}, nil

	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported ec curve %q", k.Crv)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xBytes) == 0 {
			return nil, errors.New("invalid ec x coordinate")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yBytes) == 0 {
			return nil, errors.New("invalid ec y coordinate")
		}
		return &ecdsa.PublicKey{
			Curve: curve,
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, nil

	default:
		return nil, fmt.Errorf("unsupported jwk kty %q", k.Kty)
	}
}

func extractAyuramiRole(claims jwt.MapClaims, roleClaim string) (string, error) {
	raw, exists := claims[roleClaim]
	if !exists {
		return "", ErrNoValidRole
	}

	var values []string
	switch v := raw.(type) {
	case string:
		values = append(values, v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
	case []string:
		values = append(values, v...)
	}

	hasAdmin := false
	hasSalesperson := false
	for _, g := range values {
		switch strings.TrimSpace(g) {
		case RoleAdmin:
			hasAdmin = true
		case RoleSalesperson:
			hasSalesperson = true
		}
	}

	if hasAdmin {
		return RoleAdmin, nil
	}
	if hasSalesperson {
		return RoleSalesperson, nil
	}
	return "", ErrNoValidRole
}

func hasMatchingAudience(tokenAuds []string, allowed map[string]struct{}) bool {
	for _, aud := range tokenAuds {
		if _, ok := allowed[strings.TrimSpace(aud)]; ok {
			return true
		}
	}
	return false
}

func stringClaim(claims jwt.MapClaims, key string) string {
	val, ok := claims[key]
	if !ok {
		return ""
	}
	s, _ := val.(string)
	return strings.TrimSpace(s)
}

func normalizeIssuers(issuers []string) []string {
	out := make([]string, 0, len(issuers))
	seen := make(map[string]struct{}, len(issuers))
	for _, raw := range issuers {
		norm := normalizeIssuer(raw)
		if norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func normalizeIssuer(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
