package receiptscanner

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"org.banana.project/api/internal/models"
)

type mockEmbedder struct {
	model   string
	calls   int
	err     error
	vecByIn map[string][]float32
}

func (m *mockEmbedder) Model() string {
	if m.model == "" {
		return DefaultEmbedModelName
	}
	return m.model
}

func (m *mockEmbedder) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	m.calls++
	if m.err != nil {
		return nil, m.err
	}
	out := make([][]float32, len(inputs))
	for i, in := range inputs {
		if v, ok := m.vecByIn[in]; ok {
			out[i] = normalizeVector(v)
		} else {
			out[i] = normalizeVector([]float32{0.1, 0.2, 0.3})
		}
	}
	return out, nil
}

func TestOllamaEmbedder(t *testing.T) {
	tests := []struct {
		name       string
		inputs     []string
		status     int
		body       string
		wantErr    bool
		wantLen    int
		wantFirstX float32
	}{
		{
			name:       "Embeds batch and L2-normalizes vectors",
			inputs:     []string{"palta hass", "aguacate hass"},
			status:     http.StatusOK,
			body:       `{"embeddings":[[3,4],[6,8]]}`,
			wantLen:    2,
			wantFirstX: 0.6,
		},
		{
			name:    "Empty input slice short-circuits without error",
			inputs:  nil,
			status:  http.StatusOK,
			wantLen: 0,
		},
		{
			name:    "HTTP 500 returns error",
			inputs:  []string{"banano"},
			status:  http.StatusInternalServerError,
			body:    `model not found`,
			wantErr: true,
		},
		{
			name:    "Ollama JSON error field returns error",
			inputs:  []string{"banano"},
			status:  http.StatusOK,
			body:    `{"error":"out of memory"}`,
			wantErr: true,
		},
		{
			name:    "Mismatched embeddings count returns error",
			inputs:  []string{"a", "b"},
			status:  http.StatusOK,
			body:    `{"embeddings":[[1,0]]}`,
			wantErr: true,
		},
		{
			name:    "Malformed JSON returns error",
			inputs:  []string{"banano"},
			status:  http.StatusOK,
			body:    `{bad`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/embed" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			emb := NewOllamaEmbedder(srv.URL, "", srv.Client(), nil)
			if emb.Model() != DefaultEmbedModelName {
				t.Errorf("Model() = %q, want %q", emb.Model(), DefaultEmbedModelName)
			}

			got, err := emb.Embed(context.Background(), tt.inputs)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Embed() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(got) != tt.wantLen {
				t.Fatalf("len(got) = %d, want %d", len(got), tt.wantLen)
			}
			if tt.wantLen > 0 && math.Abs(float64(got[0][0]-tt.wantFirstX)) > 1e-4 {
				t.Errorf("got[0][0] = %v, want %v", got[0][0], tt.wantFirstX)
			}
		})
	}
}

func TestEmbeddingCacheHitInvalidationAndRecovery(t *testing.T) {
	baseProds := []models.Product{
		{ID: 14, Name: "Naranja", Description: strPtr("Naranja Valencia"), UnitOfMeasureID: 3},
		{ID: 15, Name: "Banano", UnitOfMeasureID: 3},
	}
	editedProds := []models.Product{
		{ID: 14, Name: "Naranja Tangelo", Description: strPtr("Naranja Tangelo"), UnitOfMeasureID: 3},
		{ID: 15, Name: "Banano", UnitOfMeasureID: 3},
	}

	tests := []struct {
		name           string
		seedCorrupt    bool
		secondProducts []models.Product
		secondModel    string
		wantCalls      int
	}{
		{
			name:           "Cache hit avoids second Embed call when catalog and model are unchanged",
			secondProducts: baseProds,
			secondModel:    "bge-m3",
			wantCalls:      1,
		},
		{
			name:           "Catalog modification invalidates fingerprint and triggers rebuild",
			secondProducts: editedProds,
			secondModel:    "bge-m3",
			wantCalls:      2,
		},
		{
			name:           "Model switch invalidates cache and triggers rebuild",
			secondProducts: baseProds,
			secondModel:    "qwen3-embedding:0.6b",
			wantCalls:      2,
		},
		{
			name:           "Corrupt cache file resets cleanly and rebuilds",
			seedCorrupt:    true,
			secondProducts: baseProds,
			secondModel:    "bge-m3",
			wantCalls:      1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "embeddings.json")
			if tt.seedCorrupt {
				if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			cache, err := NewEmbeddingCache(path)
			if err != nil {
				t.Fatalf("NewEmbeddingCache() error = %v", err)
			}
			if cache.Path() != path {
				t.Errorf("Path() = %q, want %q", cache.Path(), path)
			}

			emb1 := &mockEmbedder{model: "bge-m3"}
			vecs1, err := cache.EnsureCatalogEmbeddings(context.Background(), emb1, baseProds, nil)
			if err != nil {
				t.Fatalf("EnsureCatalogEmbeddings(1) error = %v", err)
			}
			if len(vecs1) != 2 {
				t.Fatalf("len(vecs1) = %d, want 2", len(vecs1))
			}

			// Reload from disk to verify persistence across restarts.
			reloaded, err := NewEmbeddingCache(path)
			if err != nil {
				t.Fatalf("reload NewEmbeddingCache() error = %v", err)
			}
			emb2 := &mockEmbedder{model: tt.secondModel}
			if _, err := reloaded.EnsureCatalogEmbeddings(context.Background(), emb2, tt.secondProducts, nil); err != nil {
				t.Fatalf("EnsureCatalogEmbeddings(2) error = %v", err)
			}

			totalCalls := emb1.calls + emb2.calls
			if totalCalls != tt.wantCalls {
				t.Errorf("total embed calls = %d, want %d", totalCalls, tt.wantCalls)
			}
		})
	}
}

func TestBuildSemanticContextAndCosine(t *testing.T) {
	prods := []models.Product{{ID: 60, Name: "Aguacate Hass", UnitOfMeasureID: 3}}
	norm := NormalizedReceipt{Items: []NormalizedItem{{RawDescription: "PALTA HASS", CleanDescription: "PALTA HASS"}}}

	tests := []struct {
		name     string
		embedder Embedder
		useCache bool
		wantNil  bool
		wantErr  bool
	}{
		{name: "Nil embedder returns nil cleanly", embedder: nil, wantNil: true},
		{name: "With cache builds product and item vectors", embedder: &mockEmbedder{model: "bge-m3"}, useCache: true},
		{name: "Without cache builds vectors directly", embedder: &mockEmbedder{model: "bge-m3"}, useCache: false},
		{name: "Embedder error propagates for graceful fallback", embedder: &mockEmbedder{err: errors.New("ollama down")}, useCache: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cache *EmbeddingCache
			if tt.useCache {
				var err error
				cache, err = NewEmbeddingCache(filepath.Join(t.TempDir(), "emb.json"))
				if err != nil {
					t.Fatalf("NewEmbeddingCache() error = %v", err)
				}
			}
			got, err := BuildSemanticContext(context.Background(), tt.embedder, cache, norm, prods, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("BuildSemanticContext() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if (got == nil) != tt.wantNil {
				t.Fatalf("got nil = %v, wantNil %v", got == nil, tt.wantNil)
			}
			if got != nil && (len(got.ProductVectors) != 1 || len(got.ItemVectors) != 1) {
				t.Errorf("unexpected semantic context sizes: prods=%d items=%d", len(got.ProductVectors), len(got.ItemVectors))
			}
		})
	}

	if defCache, err := NewEmbeddingCache(""); err != nil || !strings.HasSuffix(defCache.Path(), filepath.Join("ayurami-receipt-scanner", "embeddings.json")) {
		t.Errorf("default EmbeddingCache = (%v, %v)", defCache, err)
	}
	if s := CosineSimilarity([]float32{1, 0}, []float32{1, 0}); math.Abs(s-1.0) > 1e-6 {
		t.Errorf("identical cosine = %v, want 1", s)
	}
	if s := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); s != 0 {
		t.Errorf("orthogonal cosine = %v, want 0", s)
	}
	if s := CosineSimilarity([]float32{1, 0}, []float32{-1, 0}); s != 0 {
		t.Errorf("negative cosine should clamp to 0, got %v", s)
	}
	if s := CosineSimilarity([]float32{1}, []float32{1, 2}); s != 0 {
		t.Errorf("mismatched length cosine = %v, want 0", s)
	}
	// Verify valid JSON serialization of EmbeddingCacheData.
	raw, err := json.Marshal(EmbeddingCacheData{Model: "bge-m3", Fingerprint: "abc"})
	if err != nil || !strings.Contains(string(raw), "bge-m3") {
		t.Errorf("unexpected marshal output: %s, err=%v", raw, err)
	}
}
