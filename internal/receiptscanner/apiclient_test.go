package receiptscanner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

func TestHTTPAyuramiClient(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		var creds map[string]string
		_ = json.NewDecoder(r.Body).Decode(&creds)
		if creds["username"] == "admin" && creds["password"] == "valid" {
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-test-token"})
			return
		}
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
	})
	mux.HandleFunc("GET /api/v1/suppliers", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt-test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]models.Supplier{{ID: 1, CompanyName: "Victor Plaza Naranja"}})
	})
	mux.HandleFunc("GET /api/v1/products", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]models.Product{{ID: 14, Name: "Naranja"}})
	})
	mux.HandleFunc("GET /api/v1/units-of-measure", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]models.UnitOfMeasure{{ID: 3, Name: "Kilo", Abbreviation: "kg"}})
	})
	mux.HandleFunc("GET /api/v1/categories", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]models.Category{{ID: 2, Name: "Frutas"}})
	})
	mux.HandleFunc("GET /api/v1/purchases", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]models.Purchase{})
	})
	mux.HandleFunc("POST /api/v1/suppliers", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 99})
	})
	mux.HandleFunc("POST /api/v1/products", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 88})
	})
	mux.HandleFunc("POST /api/v1/purchases", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 77})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	tests := []struct {
		name     string
		username string
		password string
		wantErr  bool
	}{
		{name: "Empty credentials fail", username: "", password: "", wantErr: true},
		{name: "Invalid password returns 401", username: "admin", password: "wrong", wantErr: true},
		{name: "Valid login enables catalog and CRUD creates", username: "admin", password: "valid", wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewHTTPAyuramiClient(srv.URL, srv.Client(), nil)

			// Before login, protected calls must fail with ErrNotAuthenticated.
			if _, err := client.FetchCatalog(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
				t.Fatalf("FetchCatalog() before login error = %v, want ErrNotAuthenticated", err)
			}

			status, err := client.Login(context.Background(), "", tt.username, tt.password)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Login() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !status.Authenticated || status.Username != "admin" {
				t.Errorf("unexpected AuthStatus: %+v", status)
			}

			snap, err := client.FetchCatalog(context.Background())
			if err != nil {
				t.Fatalf("FetchCatalog() error = %v", err)
			}
			if len(snap.Suppliers) != 1 || len(snap.Products) != 1 || len(snap.UnitsOfMeasure) != 1 || len(snap.Categories) != 1 {
				t.Errorf("unexpected catalog snapshot counts: %+v", snap)
			}

			phone := "3001234567"
			supID, err := client.CreateSupplier(context.Background(), service.SupplierRequest{CompanyName: "Nuevo", Phone: &phone})
			if err != nil || supID != 99 {
				t.Errorf("CreateSupplier() = (%d, %v), want (99, nil)", supID, err)
			}

			prodID, err := client.CreateProduct(context.Background(), service.ProductRequest{Name: "Limon", CategoryID: 2, UnitOfMeasureID: 3})
			if err != nil || prodID != 88 {
				t.Errorf("CreateProduct() = (%d, %v), want (88, nil)", prodID, err)
			}

			purID, err := client.CreatePurchase(context.Background(), service.PurchaseRequest{SupplierID: 1})
			if err != nil || purID != 77 {
				t.Errorf("CreatePurchase() = (%d, %v), want (77, nil)", purID, err)
			}

			client.Logout()
			if client.Status().Authenticated {
				t.Errorf("expected Authenticated=false after Logout()")
			}
		})
	}
}

func TestHTTPAyuramiClientErrorPaths(t *testing.T) {
	defaultClient := NewHTTPAyuramiClient("", nil, nil)
	if defaultClient.Status().BaseURL != "https://api.ayurami.com" {
		t.Errorf("default BaseURL = %q, want https://api.ayurami.com", defaultClient.Status().BaseURL)
	}

	tests := []struct {
		name      string
		failRoute string
		wantErr   bool
	}{
		{name: "Suppliers endpoint HTTP 500", failRoute: "/api/v1/suppliers", wantErr: true},
		{name: "Products endpoint HTTP 500", failRoute: "/api/v1/products", wantErr: true},
		{name: "Units endpoint HTTP 500", failRoute: "/api/v1/units-of-measure", wantErr: true},
		{name: "Categories endpoint HTTP 500", failRoute: "/api/v1/categories", wantErr: true},
		{name: "Purchases endpoint HTTP 500", failRoute: "/api/v1/purchases", wantErr: true},
		{name: "CreateSupplier HTTP 500", failRoute: "POST /api/v1/suppliers", wantErr: true},
		{name: "CreateSupplier invalid JSON response", failRoute: "BADJSON /api/v1/suppliers", wantErr: true},
		{name: "Login missing token returns error", failRoute: "EMPTYTOKEN", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/login" {
					if tt.failRoute == "EMPTYTOKEN" {
						_ = json.NewEncoder(w).Encode(map[string]string{"token": ""})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"token": "tok"})
					return
				}
				if r.Method == http.MethodPost && tt.failRoute == "POST "+r.URL.Path {
					http.Error(w, "boom", http.StatusInternalServerError)
					return
				}
				if r.Method == http.MethodPost && tt.failRoute == "BADJSON "+r.URL.Path {
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte("{bad"))
					return
				}
				if r.URL.Path == tt.failRoute {
					http.Error(w, "db down", http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte("null"))
			}))
			defer srv.Close()

			c := NewHTTPAyuramiClient(srv.URL, srv.Client(), nil)
			if _, err := c.Login(context.Background(), srv.URL, "admin", "pw"); err != nil {
				if tt.failRoute == "EMPTYTOKEN" {
					return
				}
				t.Fatalf("unexpected login error: %v", err)
			}

			var err error
			if tt.failRoute == "POST /api/v1/suppliers" || tt.failRoute == "BADJSON /api/v1/suppliers" {
				phone := "300"
				_, err = c.CreateSupplier(context.Background(), service.SupplierRequest{CompanyName: "X", Phone: &phone})
			} else {
				_, err = c.FetchCatalog(context.Background())
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("got err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFetchPurchase(t *testing.T) {
	tests := []struct {
		name       string
		authed     bool
		purchaseID int64
		status     int
		body       string
		wantErr    bool
		wantItems  int
	}{
		{
			name:       "Fetches purchase with details successfully",
			authed:     true,
			purchaseID: 42,
			status:     http.StatusOK,
			body:       `{"id":42,"supplierId":8,"details":[{"id":1,"productId":15,"quantityPurchased":4,"unitCost":3500}]}`,
			wantItems:  1,
		},
		{
			name:       "Non-positive purchase ID returns error",
			authed:     true,
			purchaseID: 0,
			wantErr:    true,
		},
		{
			name:       "Unauthenticated returns ErrNotAuthenticated",
			authed:     false,
			purchaseID: 42,
			wantErr:    true,
		},
		{
			name:       "HTTP 404 returns error",
			authed:     true,
			purchaseID: 99,
			status:     http.StatusNotFound,
			body:       `not found`,
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/login" {
					_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-ok"})
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			c := NewHTTPAyuramiClient(srv.URL, srv.Client(), nil)
			if tt.authed {
				if _, err := c.Login(context.Background(), srv.URL, "admin", "pw"); err != nil {
					t.Fatalf("Login() error = %v", err)
				}
			}

			got, err := c.FetchPurchase(context.Background(), tt.purchaseID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("FetchPurchase() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && len(got.Details) != tt.wantItems {
				t.Errorf("len(Details) = %d, want %d", len(got.Details), tt.wantItems)
			}
		})
	}
}

type mockTokenRefresher struct {
	tokens OIDCTokens
	err    error
	called bool
}

func (m *mockTokenRefresher) RefreshToken(ctx context.Context, refreshToken string) (OIDCTokens, error) {
	m.called = true
	return m.tokens, m.err
}

func TestHTTPAyuramiClient_LoginWithOIDCAndRefresh(t *testing.T) {
	tests := []struct {
		name         string
		meStatus     int
		meBody       string
		accessToken  string
		wantErr      bool
		wantUsername string
	}{
		{
			name:         "hydrates operator identity from /api/v1/me and refreshes expiring token in memory",
			meStatus:     http.StatusOK,
			meBody:       `{"id":7,"fullName":"Ana Admin","username":"ana","role":"ayurami-admin","isActive":true,"authProvider":"oidc"}`,
			accessToken:  "tok-1",
			wantUsername: "ana",
		},
		{
			name:        "empty access token rejected",
			accessToken: "",
			wantErr:     true,
		},
		{
			name:        "HTTP 403 from /api/v1/me rejected",
			meStatus:    http.StatusForbidden,
			meBody:      "Forbidden",
			accessToken: "tok-deny",
			wantErr:     true,
		},
		{
			name:        "invalid JSON from /api/v1/me rejected",
			meStatus:    http.StatusOK,
			meBody:      "{bad",
			accessToken: "tok-bad",
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotAuthHeader string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuthHeader = r.Header.Get("Authorization")
				if r.URL.Path == "/api/v1/me" {
					w.WriteHeader(tt.meStatus)
					_, _ = w.Write([]byte(tt.meBody))
					return
				}
				_, _ = w.Write([]byte("[]"))
			}))
			defer srv.Close()

			refresher := &mockTokenRefresher{
				tokens: OIDCTokens{
					AccessToken:  "tok-new",
					RefreshToken: "ref-2",
					ExpiresAt:    time.Now().Add(30 * time.Minute),
				},
			}

			c := NewHTTPAyuramiClient(srv.URL, srv.Client(), nil)
			status, err := c.LoginWithOIDC(context.Background(), srv.URL, OIDCTokens{
				AccessToken:  tt.accessToken,
				RefreshToken: "ref-1",
				ExpiresAt:    time.Now().Add(-1 * time.Second), // force refresh on next API call
			}, refresher)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoginWithOIDC() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if status.Username != tt.wantUsername || status.AuthProvider != "oidc" {
				t.Errorf("unexpected status: %+v", status)
			}

			if _, err := c.FetchCatalog(context.Background()); err != nil {
				t.Fatalf("FetchCatalog() after OIDC login failed: %v", err)
			}
			if !refresher.called {
				t.Errorf("expected expiring OIDC token to be refreshed automatically")
			}
			if gotAuthHeader != "Bearer tok-new" {
				t.Errorf("expected refreshed bearer header, got %q", gotAuthHeader)
			}

			c.Logout()
			if c.Status().Authenticated {
				t.Errorf("expected Logout to clear in-memory OIDC session")
			}
		})
	}
}
