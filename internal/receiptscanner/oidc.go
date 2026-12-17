package receiptscanner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultOIDCIssuerURL   = "https://auth.ayurami.com/application/o/ayurami-receipt-scanner/"
	DefaultOIDCClientID    = "ayurami-receipt-scanner"
	DefaultOIDCRedirectURI = "http://127.0.0.1:8095/auth/callback"
	DefaultOIDCScope       = "openid profile email offline_access"

	pkceStateTTL = 10 * time.Minute
)

// OIDCConfig configures the local loopback PKCE client against Authentik.
type OIDCConfig struct {
	IssuerURL    string
	ClientID     string
	RedirectURI  string
	Scope        string
	AuthorizeURL string
	TokenURL     string
	HTTPClient   *http.Client
}

// OIDCTokens holds short-lived OIDC tokens kept strictly in memory.
type OIDCTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// TokenRefresher exchanges an OIDC refresh token for a fresh access token.
type TokenRefresher interface {
	RefreshToken(ctx context.Context, refreshToken string) (OIDCTokens, error)
}

type pendingPKCE struct {
	verifier  string
	targetAPI string
	createdAt time.Time
}

// OIDCClient manages Authorization Code + PKCE (S256) flows for the local companion app.
type OIDCClient struct {
	issuerURL    string
	clientID     string
	redirectURI  string
	scope        string
	authorizeURL string
	tokenURL     string
	httpClient   *http.Client
	nowFunc      func() time.Time

	mu      sync.Mutex
	pending map[string]pendingPKCE
}

// NewOIDCClient creates an OIDCClient with sensible Authentik defaults.
func NewOIDCClient(cfg OIDCConfig) (*OIDCClient, error) {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	if issuer == "" {
		issuer = strings.TrimRight(DefaultOIDCIssuerURL, "/")
	}
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = DefaultOIDCClientID
	}
	redirectURI := strings.TrimSpace(cfg.RedirectURI)
	if redirectURI == "" {
		redirectURI = DefaultOIDCRedirectURI
	}
	scope := strings.TrimSpace(cfg.Scope)
	if scope == "" {
		scope = DefaultOIDCScope
	}

	baseOAuth := deriveAuthentikOAuthBase(issuer)
	authorizeURL := strings.TrimSpace(cfg.AuthorizeURL)
	if authorizeURL == "" {
		authorizeURL = baseOAuth + "/authorize/"
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = baseOAuth + "/token/"
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	return &OIDCClient{
		issuerURL:    issuer,
		clientID:     clientID,
		redirectURI:  redirectURI,
		scope:        scope,
		authorizeURL: authorizeURL,
		tokenURL:     tokenURL,
		httpClient:   httpClient,
		nowFunc:      time.Now,
		pending:      make(map[string]pendingPKCE),
	}, nil
}

// StartAuth generates a fresh PKCE S256 verifier and CSRF state and returns the authorization URL.
func (c *OIDCClient) StartAuth(targetAPI string) (string, string, error) {
	verifier, err := randomBase64URL(32)
	if err != nil {
		return "", "", fmt.Errorf("failed to generate PKCE verifier: %w", err)
	}
	state, err := randomBase64URL(16)
	if err != nil {
		return "", "", fmt.Errorf("failed to generate OIDC state: %w", err)
	}

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	now := c.nowFunc()
	c.mu.Lock()
	for k, v := range c.pending {
		if now.Sub(v.createdAt) > pkceStateTTL {
			delete(c.pending, k)
		}
	}
	c.pending[state] = pendingPKCE{
		verifier:  verifier,
		targetAPI: strings.TrimRight(strings.TrimSpace(targetAPI), "/"),
		createdAt: now,
	}
	c.mu.Unlock()

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", c.redirectURI)
	q.Set("scope", c.scope)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")

	return c.authorizeURL + "?" + q.Encode(), state, nil
}

// ExchangeCode validates the state parameter and exchanges an authorization code for OIDC tokens.
func (c *OIDCClient) ExchangeCode(ctx context.Context, state, code string) (OIDCTokens, string, error) {
	state = strings.TrimSpace(state)
	code = strings.TrimSpace(code)
	if state == "" || code == "" {
		return OIDCTokens{}, "", errors.New("missing authorization code or state")
	}

	c.mu.Lock()
	entry, ok := c.pending[state]
	if ok {
		delete(c.pending, state)
	}
	c.mu.Unlock()

	if !ok || c.nowFunc().Sub(entry.createdAt) > pkceStateTTL {
		return OIDCTokens{}, "", errors.New("invalid or expired OIDC login state")
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", c.clientID)
	form.Set("code", code)
	form.Set("redirect_uri", c.redirectURI)
	form.Set("code_verifier", entry.verifier)

	tokens, err := c.postTokenForm(ctx, form)
	if err != nil {
		return OIDCTokens{}, "", err
	}
	return tokens, entry.targetAPI, nil
}

// RefreshToken exchanges a refresh token for a fresh access token.
func (c *OIDCClient) RefreshToken(ctx context.Context, refreshToken string) (OIDCTokens, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return OIDCTokens{}, errors.New("refresh token is empty")
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", c.clientID)
	form.Set("refresh_token", refreshToken)

	tokens, err := c.postTokenForm(ctx, form)
	if err != nil {
		return OIDCTokens{}, err
	}
	if tokens.RefreshToken == "" {
		tokens.RefreshToken = refreshToken
	}
	return tokens, nil
}

func (c *OIDCClient) postTokenForm(ctx context.Context, form url.Values) (OIDCTokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OIDCTokens{}, fmt.Errorf("failed to create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OIDCTokens{}, fmt.Errorf("failed to reach OIDC token endpoint: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OIDCTokens{}, fmt.Errorf("failed to read OIDC token response: %w", err)
	}

	var parsed struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &parsed)

	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(parsed.ErrorDescription)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Error)
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return OIDCTokens{}, fmt.Errorf("OIDC token endpoint returned HTTP %d: %s", resp.StatusCode, msg)
	}
	if parsed.AccessToken == "" {
		return OIDCTokens{}, errors.New("OIDC token response missing access_token")
	}

	expiresIn := parsed.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 1800
	}

	return OIDCTokens{
		AccessToken:  parsed.AccessToken,
		RefreshToken: parsed.RefreshToken,
		ExpiresAt:    c.nowFunc().Add(time.Duration(expiresIn) * time.Second),
	}, nil
}

func deriveAuthentikOAuthBase(issuer string) string {
	const marker = "/application/o/"
	if idx := strings.Index(issuer, marker); idx >= 0 {
		return strings.TrimRight(issuer[:idx+len(marker)], "/")
	}
	return strings.TrimRight(issuer, "/")
}

func randomBase64URL(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
