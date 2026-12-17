package receiptscanner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOIDCClient_PKCEFlow(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") == "good-code" && r.Form.Get("code_verifier") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "oidc-access-1",
					"refresh_token": "oidc-refresh-1",
					"expires_in":    1800,
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_grant",
				"error_description": "code expired",
			})
		case "refresh_token":
			if r.Form.Get("refresh_token") == "oidc-refresh-1" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "oidc-access-2",
					"expires_in":   1800,
				})
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
		default:
			http.Error(w, "unsupported grant", http.StatusBadRequest)
		}
	}))
	defer tokenServer.Close()

	client, err := NewOIDCClient(OIDCConfig{
		IssuerURL:   DefaultOIDCIssuerURL,
		ClientID:    "ayurami-receipt-scanner",
		RedirectURI: "http://127.0.0.1:8095/auth/callback",
		TokenURL:    tokenServer.URL,
	})
	if err != nil {
		t.Fatalf("NewOIDCClient: %v", err)
	}

	authURL, state, err := client.StartAuth("https://api.ayurami.com")
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	parsedAuth, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	if !strings.HasSuffix(parsedAuth.Path, "/application/o/authorize/") {
		t.Errorf("unexpected authorize path %q", parsedAuth.Path)
	}
	if parsedAuth.Query().Get("code_challenge_method") != "S256" {
		t.Errorf("expected S256 PKCE challenge method")
	}

	tests := []struct {
		name    string
		run     func() error
		wantErr bool
	}{
		{
			name: "ExchangeCode succeeds with valid state and code",
			run: func() error {
				toks, target, err := client.ExchangeCode(context.Background(), state, "good-code")
				if err != nil {
					return err
				}
				if toks.AccessToken != "oidc-access-1" || toks.RefreshToken != "oidc-refresh-1" || target != "https://api.ayurami.com" {
					t.Errorf("unexpected exchange result: %+v target=%q", toks, target)
				}
				return nil
			},
		},
		{
			name: "ExchangeCode rejects reused state",
			run: func() error {
				_, _, err := client.ExchangeCode(context.Background(), state, "good-code")
				return err
			},
			wantErr: true,
		},
		{
			name: "ExchangeCode rejects empty code",
			run: func() error {
				_, _, err := client.ExchangeCode(context.Background(), "any", "")
				return err
			},
			wantErr: true,
		},
		{
			name: "ExchangeCode surfaces token endpoint error",
			run: func() error {
				_, st, _ := client.StartAuth("http://localhost:8082")
				_, _, err := client.ExchangeCode(context.Background(), st, "bad-code")
				return err
			},
			wantErr: true,
		},
		{
			name: "RefreshToken succeeds and preserves refresh token when not rotated",
			run: func() error {
				toks, err := client.RefreshToken(context.Background(), "oidc-refresh-1")
				if err != nil {
					return err
				}
				if toks.AccessToken != "oidc-access-2" || toks.RefreshToken != "oidc-refresh-1" {
					t.Errorf("unexpected refreshed tokens: %+v", toks)
				}
				return nil
			},
		},
		{
			name: "RefreshToken rejects empty refresh token",
			run: func() error {
				_, err := client.RefreshToken(context.Background(), "   ")
				return err
			},
			wantErr: true,
		},
		{
			name: "RefreshToken returns error on revoked token",
			run: func() error {
				_, err := client.RefreshToken(context.Background(), "revoked-refresh")
				return err
			},
			wantErr: true,
		},
		{
			name: "Expired PKCE state is rejected",
			run: func() error {
				_, st, _ := client.StartAuth("http://localhost:8082")
				client.mu.Lock()
				entry := client.pending[st]
				entry.createdAt = time.Now().Add(-pkceStateTTL - time.Minute)
				client.pending[st] = entry
				client.mu.Unlock()
				_, _, err := client.ExchangeCode(context.Background(), st, "good-code")
				return err
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
