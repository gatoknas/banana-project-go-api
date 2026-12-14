package receiptscanner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/models"
)

// DefaultEmbedModelName is the default multilingual local embedding model served by Ollama
// (selected over qwen3-embedding:0.6b after RTX 3070 accuracy, latency, and VRAM benchmarking).
const DefaultEmbedModelName = "bge-m3"

// Embedder generates unit-normalized vector embeddings for one or more text strings.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, inputs []string) ([][]float32, error)
}

// SemanticContext carries precomputed unit-normalized embeddings for catalog products
// and receipt line items. A nil SemanticContext triggers graceful fuzzy-only matching.
type SemanticContext struct {
	Model          string
	ProductVectors map[int64][]float32
	ItemVectors    [][]float32
}

// OllamaEmbedder calls a local Ollama instance's /api/embed endpoint to generate embeddings.
type OllamaEmbedder struct {
	baseURL    string
	model      string
	httpClient *http.Client
	logger     *zap.Logger
}

// NewOllamaEmbedder constructs an OllamaEmbedder with sensible local defaults.
func NewOllamaEmbedder(baseURL, model string, httpClient *http.Client, logger *zap.Logger) *OllamaEmbedder {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOllamaURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultEmbedModelName
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &OllamaEmbedder{
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		httpClient: httpClient,
		logger:     logger,
	}
}

// Model returns the configured Ollama embedding model tag.
func (e *OllamaEmbedder) Model() string {
	return e.model
}

// Embed computes L2-normalized dense embeddings for a batch of input strings in one /api/embed call.
func (e *OllamaEmbedder) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return make([][]float32, 0), nil
	}

	payload, err := json.Marshal(map[string]any{
		"model": e.model,
		"input": inputs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal embed request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/api/embed", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to build embed request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama embed request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read ollama embed response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama embed HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Embeddings [][]float32 `json:"embeddings"`
		Error      string      `json:"error,omitempty"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("failed to decode ollama embed response: %w", err)
	}
	if parsed.Error != "" {
		return nil, fmt.Errorf("ollama embed error: %s", parsed.Error)
	}
	if len(parsed.Embeddings) != len(inputs) {
		return nil, fmt.Errorf("ollama embed returned %d vectors for %d inputs", len(parsed.Embeddings), len(inputs))
	}

	normalized := make([][]float32, len(parsed.Embeddings))
	for i, vec := range parsed.Embeddings {
		normalized[i] = normalizeVector(vec)
	}
	return normalized, nil
}

// EmbeddingCacheData is the persisted JSON structure for local catalog embeddings.
type EmbeddingCacheData struct {
	Model       string               `json:"model"`
	Fingerprint string               `json:"fingerprint"`
	UpdatedAt   time.Time            `json:"updatedAt"`
	Vectors     map[string][]float32 `json:"vectors"`
}

// EmbeddingCache persists catalog product embeddings outside git and invalidates them
// automatically whenever the product catalog or embedding model changes.
type EmbeddingCache struct {
	path string
	mu   sync.Mutex
	data EmbeddingCacheData
}

// DefaultEmbeddingCachePath resolves the default user-local embeddings.json path outside git.
func DefaultEmbeddingCachePath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to locate user config directory: %w", err)
	}
	return filepath.Join(cfgDir, "ayurami-receipt-scanner", "embeddings.json"), nil
}

// NewEmbeddingCache initializes an EmbeddingCache backed by path (defaults to DefaultEmbeddingCachePath).
func NewEmbeddingCache(path string) (*EmbeddingCache, error) {
	if path == "" {
		resolved, err := DefaultEmbeddingCachePath()
		if err != nil {
			return nil, err
		}
		path = resolved
	}
	c := &EmbeddingCache{
		path: path,
		data: EmbeddingCacheData{
			Vectors: make(map[string][]float32),
		},
	}
	if err := c.Load(); err != nil {
		return nil, err
	}
	return c, nil
}

// Path returns the filesystem path of embeddings.json.
func (c *EmbeddingCache) Path() string {
	return c.path
}

// Load reads cached catalog embeddings from disk if present; corrupt caches are reset cleanly.
func (c *EmbeddingCache) Load() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	raw, err := os.ReadFile(c.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("failed to read embedding cache: %w", err)
	}

	var loaded EmbeddingCacheData
	if err := json.Unmarshal(raw, &loaded); err != nil {
		// Corrupted cache can safely be rebuilt on next scan instead of blocking startup.
		c.data = EmbeddingCacheData{Vectors: make(map[string][]float32)}
		return nil
	}
	if loaded.Vectors == nil {
		loaded.Vectors = make(map[string][]float32)
	}
	c.data = loaded
	return nil
}

// EnsureCatalogEmbeddings returns unit-normalized vectors for all catalog products,
// serving from cache when model + catalog fingerprint match and rebuilding atomically otherwise.
func (c *EmbeddingCache) EnsureCatalogEmbeddings(ctx context.Context, embedder Embedder, products []models.Product, synonyms map[string]string) (map[int64][]float32, error) {
	if embedder == nil || len(products) == 0 {
		return nil, nil
	}
	model := embedder.Model()
	fp := CatalogFingerprint(products)

	c.mu.Lock()
	if c.data.Model == model && c.data.Fingerprint == fp && len(c.data.Vectors) == len(products) {
		hit := decodeProductVectors(c.data.Vectors, products)
		c.mu.Unlock()
		return hit, nil
	}
	c.mu.Unlock()

	texts := make([]string, len(products))
	for i, p := range products {
		texts[i] = buildProductEmbeddingText(p, synonyms)
	}

	vecs, err := embedder.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}

	rawMap := make(map[string][]float32, len(products))
	typedMap := make(map[int64][]float32, len(products))
	for i, p := range products {
		rawMap[strconv.FormatInt(p.ID, 10)] = vecs[i]
		typedMap[p.ID] = vecs[i]
	}

	c.mu.Lock()
	c.data = EmbeddingCacheData{
		Model:       model,
		Fingerprint: fp,
		UpdatedAt:   time.Now().UTC(),
		Vectors:     rawMap,
	}
	saveErr := c.saveLocked()
	c.mu.Unlock()
	if saveErr != nil {
		// Return computed embeddings even if disk persistence failed.
		return typedMap, saveErr
	}
	return typedMap, nil
}

// BuildSemanticContext prepares product and receipt-item embeddings for one MatchReceiptWithContext call.
// If embedder is nil or fails, callers should log a warning and fall back to fuzzy-only matching.
func BuildSemanticContext(ctx context.Context, embedder Embedder, cache *EmbeddingCache, norm NormalizedReceipt, products []models.Product, synonyms map[string]string) (*SemanticContext, error) {
	if embedder == nil || len(products) == 0 || len(norm.Items) == 0 {
		return nil, nil
	}

	var prodVecs map[int64][]float32
	if cache != nil {
		var err error
		prodVecs, err = cache.EnsureCatalogEmbeddings(ctx, embedder, products, synonyms)
		if err != nil && prodVecs == nil {
			return nil, err
		}
	} else {
		texts := make([]string, len(products))
		for i, p := range products {
			texts[i] = buildProductEmbeddingText(p, synonyms)
		}
		vecs, err := embedder.Embed(ctx, texts)
		if err != nil {
			return nil, err
		}
		prodVecs = make(map[int64][]float32, len(products))
		for i, p := range products {
			prodVecs[p.ID] = vecs[i]
		}
	}

	itemTexts := make([]string, 0, len(norm.Items))
	itemIndices := make([]int, 0, len(norm.Items))
	for i, it := range norm.Items {
		txt := ExpandSynonyms(it.CleanDescription, synonyms)
		if txt == "" {
			txt = NormalizeText(it.RawDescription)
		}
		if txt != "" {
			itemTexts = append(itemTexts, txt)
			itemIndices = append(itemIndices, i)
		}
	}

	itemVecs := make([][]float32, len(norm.Items))
	if len(itemTexts) > 0 {
		embedded, err := embedder.Embed(ctx, itemTexts)
		if err != nil {
			return nil, err
		}
		for k, idx := range itemIndices {
			itemVecs[idx] = embedded[k]
		}
	}

	return &SemanticContext{
		Model:          embedder.Model(),
		ProductVectors: prodVecs,
		ItemVectors:    itemVecs,
	}, nil
}

// CatalogFingerprint produces a deterministic SHA-256 hash over product IDs, names, descriptions, and units.
func CatalogFingerprint(products []models.Product) string {
	sorted := make([]models.Product, len(products))
	copy(sorted, products)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})

	h := sha256.New()
	for _, p := range sorted {
		_, _ = fmt.Fprintf(h, "%d|%s|%s|%d\n", p.ID, strings.TrimSpace(p.Name), strings.TrimSpace(deref(p.Description)), p.UnitOfMeasureID)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CosineSimilarity computes the cosine similarity between two unit-normalized vectors in [0, 1].
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	if dot < 0 {
		return 0
	}
	if dot > 1 {
		return 1
	}
	return dot
}

func (c *EmbeddingCache) saveLocked() error {
	raw, err := json.Marshal(c.data)
	if err != nil {
		return fmt.Errorf("failed to marshal embedding cache: %w", err)
	}
	return writeFileAtomic(c.path, raw)
}

func decodeProductVectors(raw map[string][]float32, products []models.Product) map[int64][]float32 {
	out := make(map[int64][]float32, len(products))
	for _, p := range products {
		if vec, ok := raw[strconv.FormatInt(p.ID, 10)]; ok {
			out[p.ID] = vec
		}
	}
	return out
}

func buildProductEmbeddingText(p models.Product, synonyms map[string]string) string {
	name := ExpandSynonyms(p.Name, synonyms)
	desc := ""
	if p.Description != nil {
		desc = ExpandSynonyms(*p.Description, synonyms)
	}
	if desc != "" && desc != name && !strings.Contains(desc, name) {
		return name + " - " + desc
	}
	if desc != "" && len(desc) > len(name) {
		return desc
	}
	return name
}

func normalizeVector(v []float32) []float32 {
	if len(v) == 0 {
		return v
	}
	var sumSq float64
	for _, x := range v {
		sumSq += float64(x) * float64(x)
	}
	norm := math.Sqrt(sumSq)
	if norm == 0 {
		return v
	}
	out := make([]float32, len(v))
	inv := float32(1.0 / norm)
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}
