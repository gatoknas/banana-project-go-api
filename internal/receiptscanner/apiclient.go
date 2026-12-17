package receiptscanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

// AuthStatus summarizes the current in-memory session without exposing any JWT token.
type AuthStatus struct {
	Authenticated bool   `json:"authenticated"`
	BaseURL       string `json:"baseUrl"`
	Username      string `json:"username,omitempty"`
	FullName      string `json:"fullName,omitempty"`
	AuthProvider  string `json:"authProvider,omitempty"`
}

// ErrNotAuthenticated is returned when an API call is attempted without an active session.
var ErrNotAuthenticated = errors.New("not authenticated against target Ayurami API")

// AyuramiClient defines the target REST API operations needed by the receipt scanner.
type AyuramiClient interface {
	Login(ctx context.Context, baseURL, username, password string) (AuthStatus, error)
	LoginWithOIDC(ctx context.Context, baseURL string, tokens OIDCTokens, refresher TokenRefresher) (AuthStatus, error)
	Logout()
	Status() AuthStatus
	FetchCatalog(ctx context.Context) (CatalogSnapshot, error)
	FetchPurchase(ctx context.Context, id int64) (models.Purchase, error)
	CreateSupplier(ctx context.Context, req service.SupplierRequest) (int64, error)
	CreateProduct(ctx context.Context, req service.ProductRequest) (int64, error)
	CreatePurchase(ctx context.Context, req service.PurchaseRequest) (int64, error)
}

// HTTPAyuramiClient talks to a local or production Banana Project Go API using an in-memory JWT.
type HTTPAyuramiClient struct {
	mu           sync.RWMutex
	baseURL      string
	username     string
	fullName     string
	authProvider string
	token        string
	refreshToken string
	tokenExpiry  time.Time
	refresher    TokenRefresher
	httpClient   *http.Client
	logger       *zap.Logger
}

// NewHTTPAyuramiClient creates a client with a default target URL and HTTP timeout.
func NewHTTPAyuramiClient(defaultBaseURL string, httpClient *http.Client, logger *zap.Logger) *HTTPAyuramiClient {
	if strings.TrimSpace(defaultBaseURL) == "" {
		defaultBaseURL = "https://api.ayurami.com"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &HTTPAyuramiClient{
		baseURL:    strings.TrimRight(defaultBaseURL, "/"),
		httpClient: httpClient,
		logger:     logger,
	}
}

// Login authenticates against POST <baseURL>/login and stores the JWT strictly in memory.
func (c *HTTPAyuramiClient) Login(ctx context.Context, baseURL, username, password string) (AuthStatus, error) {
	target := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if target == "" {
		c.mu.RLock()
		target = c.baseURL
		c.mu.RUnlock()
	}
	user := strings.TrimSpace(username)
	if user == "" || password == "" {
		return AuthStatus{}, errors.New("username and password are required")
	}

	payload, err := json.Marshal(map[string]string{
		"username": user,
		"password": password,
	})
	if err != nil {
		return AuthStatus{}, fmt.Errorf("failed to marshal login payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/login", bytes.NewReader(payload))
	if err != nil {
		return AuthStatus{}, fmt.Errorf("failed to build login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.logger.Error("ayurami API login request failed", zap.Error(err), zap.String("target", target))
		return AuthStatus{}, fmt.Errorf("failed to reach %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return AuthStatus{}, fmt.Errorf("login failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var loginResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &loginResp); err != nil || loginResp.Token == "" {
		return AuthStatus{}, errors.New("invalid login response: missing token")
	}

	c.mu.Lock()
	c.baseURL = target
	c.username = user
	c.fullName = ""
	c.authProvider = "legacy"
	c.token = loginResp.Token
	c.refreshToken = ""
	c.tokenExpiry = time.Time{}
	c.refresher = nil
	c.mu.Unlock()

	c.logger.Info("authenticated against Ayurami API", zap.String("target", target), zap.String("username", user))
	return c.Status(), nil
}

// LoginWithOIDC stores Authentik OIDC tokens strictly in memory and hydrates the operator profile via GET /api/v1/me.
func (c *HTTPAyuramiClient) LoginWithOIDC(ctx context.Context, baseURL string, tokens OIDCTokens, refresher TokenRefresher) (AuthStatus, error) {
	if strings.TrimSpace(tokens.AccessToken) == "" {
		return AuthStatus{}, errors.New("OIDC access token is required")
	}
	target := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if target == "" {
		c.mu.RLock()
		target = c.baseURL
		c.mu.RUnlock()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/v1/me", nil)
	if err != nil {
		return AuthStatus{}, fmt.Errorf("failed to build /api/v1/me request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return AuthStatus{}, fmt.Errorf("failed to verify OIDC session against %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return AuthStatus{}, fmt.Errorf("failed to read /api/v1/me response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return AuthStatus{}, fmt.Errorf("OIDC session rejected by API (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var me models.MeResponse
	if err := json.Unmarshal(body, &me); err != nil {
		return AuthStatus{}, fmt.Errorf("invalid /api/v1/me response: %w", err)
	}

	c.mu.Lock()
	c.baseURL = target
	c.username = me.Username
	c.fullName = me.FullName
	c.authProvider = "oidc"
	c.token = tokens.AccessToken
	c.refreshToken = tokens.RefreshToken
	c.tokenExpiry = tokens.ExpiresAt
	c.refresher = refresher
	c.mu.Unlock()

	c.logger.Info("authenticated against Ayurami API via Authentik OIDC",
		zap.String("target", target),
		zap.String("username", me.Username),
	)
	return c.Status(), nil
}

// Logout clears the in-memory JWT and OIDC refresh token session.
func (c *HTTPAyuramiClient) Logout() {
	c.mu.Lock()
	c.token = ""
	c.refreshToken = ""
	c.tokenExpiry = time.Time{}
	c.refresher = nil
	c.username = ""
	c.fullName = ""
	c.authProvider = ""
	c.mu.Unlock()
}

// Status reports current authentication state without leaking credentials or JWTs.
func (c *HTTPAyuramiClient) Status() AuthStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return AuthStatus{
		Authenticated: c.token != "",
		BaseURL:       c.baseURL,
		Username:      c.username,
		FullName:      c.fullName,
		AuthProvider:  c.authProvider,
	}
}

// FetchCatalog retrieves suppliers, products, units of measure, categories, and purchases.
func (c *HTTPAyuramiClient) FetchCatalog(ctx context.Context) (CatalogSnapshot, error) {
	var snap CatalogSnapshot
	if err := c.getJSON(ctx, "/api/v1/suppliers", &snap.Suppliers); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to fetch suppliers: %w", err)
	}
	if err := c.getJSON(ctx, "/api/v1/products", &snap.Products); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to fetch products: %w", err)
	}
	if err := c.getJSON(ctx, "/api/v1/units-of-measure", &snap.UnitsOfMeasure); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to fetch units of measure: %w", err)
	}
	if err := c.getJSON(ctx, "/api/v1/categories", &snap.Categories); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to fetch categories: %w", err)
	}
	if err := c.getJSON(ctx, "/api/v1/purchases", &snap.Purchases); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to fetch purchases: %w", err)
	}

	// Ensure non-nil slices for clean JSON serialization.
	if snap.Suppliers == nil {
		snap.Suppliers = make([]models.Supplier, 0)
	}
	if snap.Products == nil {
		snap.Products = make([]models.Product, 0)
	}
	if snap.UnitsOfMeasure == nil {
		snap.UnitsOfMeasure = make([]models.UnitOfMeasure, 0)
	}
	if snap.Categories == nil {
		snap.Categories = make([]models.Category, 0)
	}
	if snap.Purchases == nil {
		snap.Purchases = make([]models.Purchase, 0)
	}
	return snap, nil
}

// FetchPurchase retrieves one purchase with its line-item details via GET /api/v1/purchases/{id}.
func (c *HTTPAyuramiClient) FetchPurchase(ctx context.Context, id int64) (models.Purchase, error) {
	if id <= 0 {
		return models.Purchase{}, errors.New("purchase id must be positive")
	}
	var p models.Purchase
	if err := c.getJSON(ctx, fmt.Sprintf("/api/v1/purchases/%d", id), &p); err != nil {
		return models.Purchase{}, fmt.Errorf("failed to fetch purchase %d: %w", id, err)
	}
	return p, nil
}

// CreateSupplier creates a new confirmed supplier via POST /api/v1/suppliers.
func (c *HTTPAyuramiClient) CreateSupplier(ctx context.Context, req service.SupplierRequest) (int64, error) {
	return c.postCreate(ctx, "/api/v1/suppliers", req)
}

// CreateProduct creates a new confirmed product via POST /api/v1/products.
func (c *HTTPAyuramiClient) CreateProduct(ctx context.Context, req service.ProductRequest) (int64, error) {
	return c.postCreate(ctx, "/api/v1/products", req)
}

// CreatePurchase submits a validated purchase order via POST /api/v1/purchases.
func (c *HTTPAyuramiClient) CreatePurchase(ctx context.Context, req service.PurchaseRequest) (int64, error) {
	return c.postCreate(ctx, "/api/v1/purchases", req)
}

func (c *HTTPAyuramiClient) authSnapshot(ctx context.Context) (string, string, error) {
	c.mu.RLock()
	baseURL := c.baseURL
	token := c.token
	refreshTok := c.refreshToken
	expiry := c.tokenExpiry
	refresher := c.refresher
	c.mu.RUnlock()

	if token == "" {
		return "", "", ErrNotAuthenticated
	}

	if refresher != nil && refreshTok != "" && !expiry.IsZero() && time.Now().Add(30*time.Second).After(expiry) {
		fresh, err := refresher.RefreshToken(ctx, refreshTok)
		if err == nil && fresh.AccessToken != "" {
			c.mu.Lock()
			c.token = fresh.AccessToken
			if fresh.RefreshToken != "" {
				c.refreshToken = fresh.RefreshToken
			}
			c.tokenExpiry = fresh.ExpiresAt
			token = c.token
			c.mu.Unlock()
		}
	}

	return baseURL, token, nil
}

func (c *HTTPAyuramiClient) getJSON(ctx context.Context, path string, dest any) error {
	baseURL, token, err := c.authSnapshot(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, dest)
}

func (c *HTTPAyuramiClient) postCreate(ctx context.Context, path string, payload any) (int64, error) {
	baseURL, token, err := c.authSnapshot(ctx)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		return 0, fmt.Errorf("failed to parse creation response: %w", err)
	}
	return created.ID, nil
}
