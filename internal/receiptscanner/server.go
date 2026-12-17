package receiptscanner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

const (
	maxCachedScans       = 64
	maxBackfillPurchases = 200
)

type cachedScan struct {
	imgBytes []byte
	opts     ExtractOptions
	meta     ExtractMeta
	raw      ExtractedReceipt
}

// Server serves the local receipt-scanner companion UI and JSON API.
type Server struct {
	extractor  Extractor
	embedder   Embedder
	embedCache *EmbeddingCache
	reranker   Reranker
	apiClient  AyuramiClient
	oidc       *OIDCClient
	memory     *MemoryStore
	synonyms   *SynonymStore
	dataset    *DatasetStore
	uiHTML     []byte
	faviconPNG []byte
	logger     *zap.Logger
	nowFunc    func() time.Time
	scanMu     sync.Mutex
	scanCache  map[string]cachedScan
	scanOrder  []string
	backfillMu sync.Mutex
}

// NewServer constructs a receiptscanner HTTP Server with injected dependencies.
func NewServer(extractor Extractor, apiClient AyuramiClient, memory *MemoryStore, uiHTML []byte, logger *zap.Logger) *Server {
	if logger == nil {
		logger = zap.NewNop()
	}
	if len(uiHTML) == 0 {
		uiHTML = []byte("<!DOCTYPE html><html><body><h1>Ayurami Receipt Scanner</h1></body></html>")
	}
	return &Server{
		extractor: extractor,
		apiClient: apiClient,
		memory:    memory,
		uiHTML:    uiHTML,
		logger:    logger,
		nowFunc:   time.Now,
		scanCache: make(map[string]cachedScan, 16),
		scanOrder: make([]string, 0, 16),
	}
}

// SetFavicon configures the PNG bytes served at GET /favicon.png.
func (s *Server) SetFavicon(pngBytes []byte) {
	s.faviconPNG = pngBytes
}

// SetDataset attaches a local DatasetStore to auto-capture confirmed purchases as golden samples.
func (s *Server) SetDataset(ds *DatasetStore) {
	s.dataset = ds
}

// SetSynonyms attaches a local editable SynonymStore used during product matching.
func (s *Server) SetSynonyms(ss *SynonymStore) {
	s.synonyms = ss
}

// SetEmbedder attaches a local semantic Embedder and catalog EmbeddingCache for hybrid scoring.
func (s *Server) SetEmbedder(embedder Embedder, cache *EmbeddingCache) {
	s.embedder = embedder
	s.embedCache = cache
}

// SetReranker attaches a local text-only LLM Reranker for resolving uncertain product lines.
func (s *Server) SetReranker(reranker Reranker) {
	s.reranker = reranker
}

// SetOIDC attaches a local loopback Authentik OIDC PKCE client.
func (s *Server) SetOIDC(oidc *OIDCClient) {
	s.oidc = oidc
}

// Handler returns the configured http.Handler for the companion app.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /favicon.png", s.handleFavicon)
	mux.HandleFunc("GET /auth/login", s.handleOIDCLogin)
	mux.HandleFunc("GET /auth/callback", s.handleOIDCCallback)
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/catalog", s.handleCatalog)
	mux.HandleFunc("POST /api/scan", s.handleScan)
	mux.HandleFunc("POST /api/suppliers", s.handleCreateSupplier)
	mux.HandleFunc("POST /api/products", s.handleCreateProduct)
	mux.HandleFunc("POST /api/purchases", s.handleCreatePurchase)
	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(s.uiHTML)
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	if len(s.faviconPNG) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(s.faviconPNG)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	ollamaOK := false
	ollamaVersion := ""
	ollamaErr := ""
	if s.extractor != nil {
		ver, err := s.extractor.Health(ctx)
		if err != nil {
			ollamaErr = err.Error()
		} else {
			ollamaOK = true
			ollamaVersion = ver
		}
	}

	model := DefaultModelName
	if oe, ok := s.extractor.(*OllamaExtractor); ok {
		model = oe.Model()
	}

	embedModel := ""
	if s.embedder != nil {
		embedModel = s.embedder.Model()
	}
	rerankModel := ""
	if s.reranker != nil {
		rerankModel = s.reranker.Model()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"ollamaOk":      ollamaOK,
		"ollamaVersion": ollamaVersion,
		"ollamaError":   ollamaErr,
		"model":         model,
		"embedModel":    embedModel,
		"rerankModel":   rerankModel,
		"oidcEnabled":   s.oidc != nil,
		"auth":          s.apiClient.Status(),
	})
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeError(w, http.StatusServiceUnavailable, "OIDC authentication is not configured")
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	authURL, _, err := s.oidc.StartAuth(target)
	if err != nil {
		s.logger.Error("failed to start OIDC PKCE login", zap.Error(err))
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeError(w, http.StatusServiceUnavailable, "OIDC authentication is not configured")
		return
	}
	if errCode := strings.TrimSpace(r.URL.Query().Get("error")); errCode != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = errCode
		}
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(desc), http.StatusFound)
		return
	}

	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	tokens, targetAPI, err := s.oidc.ExchangeCode(r.Context(), state, code)
	if err != nil {
		s.logger.Warn("OIDC callback token exchange failed", zap.Error(err))
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}

	if _, err := s.apiClient.LoginWithOIDC(r.Context(), targetAPI, tokens, s.oidc); err != nil {
		s.logger.Warn("OIDC session verification against Ayurami API failed", zap.Error(err))
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}

	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL  string `json:"baseUrl"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	status, err := s.apiClient.Login(r.Context(), req.BaseURL, req.Username, req.Password)
	if err != nil {
		s.logger.Warn("companion login failed", zap.Error(err), zap.String("baseUrl", req.BaseURL))
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.apiClient.Logout()
	writeJSON(w, http.StatusOK, s.apiClient.Status())
}

func (s *Server) handleCatalog(w http.ResponseWriter, r *http.Request) {
	snap, err := s.apiClient.FetchCatalog(r.Context())
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrNotAuthenticated) {
			status = http.StatusUnauthorized
		}
		s.logger.Warn("failed to fetch catalog snapshot", zap.Error(err))
		writeError(w, status, err.Error())
		return
	}
	s.persistDatasetCatalog(snap)
	if s.memory != nil && s.memory.NeedsHistoryBackfill() && len(snap.Purchases) > 0 {
		purchasesCopy := append([]models.Purchase(nil), snap.Purchases...)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			s.BackfillHistory(ctx, purchasesCopy)
		}()
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
		return
	}
	file, _, err := r.FormFile("image")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing image field")
		return
	}
	defer file.Close()

	imgBytes, err := io.ReadAll(io.LimitReader(file, 25<<20))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read uploaded image")
		return
	}

	rotateDeg, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("rotate")))
	highContrast := strings.EqualFold(strings.TrimSpace(r.FormValue("highContrast")), "true") || r.FormValue("highContrast") == "1"

	extractOpts := ExtractOptions{
		RotateDeg:    rotateDeg,
		MaxEdgePx:    DefaultMaxEdgePx,
		HighContrast: highContrast,
	}
	raw, meta, err := s.extractor.Extract(r.Context(), imgBytes, extractOpts)
	if err != nil {
		s.logger.Error("receipt extraction failed", zap.Error(err))
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	scanID := s.cacheScan(cachedScan{
		imgBytes: imgBytes,
		opts:     extractOpts,
		meta:     meta,
		raw:      raw,
	})

	norm := NormalizeAndValidate(raw, s.nowFunc())

	var catalog CatalogSnapshot
	catalogWarning := ""
	if s.apiClient.Status().Authenticated {
		fetched, catErr := s.apiClient.FetchCatalog(r.Context())
		if catErr != nil {
			s.logger.Warn("could not fetch catalog for matching", zap.Error(catErr))
			catalogWarning = "Catalog unavailable: " + catErr.Error()
		} else {
			catalog = fetched
			s.persistDatasetCatalog(catalog)
		}
	} else {
		catalogWarning = "Not logged into Ayurami API — sign in to match suppliers and products."
	}

	var mem MemoryData
	if s.memory != nil {
		mem = s.memory.Snapshot()
	}
	if s.synonyms != nil {
		mem.Synonyms = s.synonyms.Snapshot()
	}

	var semCtx *SemanticContext
	if s.embedder != nil && len(catalog.Products) > 0 && len(norm.Items) > 0 {
		embedCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		built, embErr := BuildSemanticContext(embedCtx, s.embedder, s.embedCache, norm, catalog.Products, mem.Synonyms)
		cancel()
		if embErr != nil {
			s.logger.Warn("semantic embeddings unavailable; falling back to fuzzy-only matching", zap.Error(embErr))
		} else {
			semCtx = built
		}
	}

	matched := MatchReceiptWithContext(norm, catalog, mem, semCtx)
	if s.reranker != nil && len(catalog.Products) > 0 && len(matched.Items) > 0 {
		rrCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		_, rrErr := ApplyReranker(rrCtx, s.reranker, &matched, catalog, mem)
		cancel()
		if rrErr != nil {
			s.logger.Warn("LLM re-ranker failed; keeping hybrid matching results", zap.Error(rrErr))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scanId":         scanID,
		"meta":           meta,
		"match":          matched,
		"catalogWarning": catalogWarning,
	})
}

func (s *Server) handleCreateSupplier(w http.ResponseWriter, r *http.Request) {
	var req service.SupplierRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid supplier payload")
		return
	}
	if strings.TrimSpace(req.CompanyName) == "" {
		writeError(w, http.StatusBadRequest, "companyName is required")
		return
	}
	if req.Phone == nil || strings.TrimSpace(*req.Phone) == "" {
		writeError(w, http.StatusBadRequest, "phone is required")
		return
	}

	id, err := s.apiClient.CreateSupplier(r.Context(), req)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrNotAuthenticated) {
			status = http.StatusUnauthorized
		}
		s.logger.Error("failed to create candidate supplier", zap.Error(err))
		writeError(w, status, err.Error())
		return
	}

	s.logger.Info("candidate supplier created via receipt scanner", zap.Int64("id", id), zap.String("companyName", req.CompanyName))
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":  "success",
		"id":      id,
		"message": "Supplier created successfully",
	})
}

func (s *Server) handleCreateProduct(w http.ResponseWriter, r *http.Request) {
	var req service.ProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid product payload")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.CategoryID <= 0 || req.UnitOfMeasureID <= 0 {
		writeError(w, http.StatusBadRequest, "categoryId and unitOfMeasureId are required")
		return
	}

	id, err := s.apiClient.CreateProduct(r.Context(), req)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrNotAuthenticated) {
			status = http.StatusUnauthorized
		}
		s.logger.Error("failed to create candidate product", zap.Error(err))
		writeError(w, status, err.Error())
		return
	}

	s.logger.Info("candidate product created via receipt scanner", zap.Int64("id", id), zap.String("name", req.Name))
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":  "success",
		"id":      id,
		"message": "Product created successfully",
	})
}

func (s *Server) handleCreatePurchase(w http.ResponseWriter, r *http.Request) {
	var sub PurchaseSubmission
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		writeError(w, http.StatusBadRequest, "invalid purchase submission payload")
		return
	}

	if err := ValidateSubmission(sub); err != nil {
		s.logger.Warn("purchase submission rejected by validation gate", zap.Error(err))
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	purchaseDate, err := parseSubmissionDate(sub.PurchaseDate, s.nowFunc())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	items := make([]service.PurchaseItemRequest, 0, len(sub.Items))
	for _, it := range sub.Items {
		items = append(items, service.PurchaseItemRequest{
			ProductID:         it.ProductID,
			PurchaseUnitID:    it.PurchaseUnitID,
			QuantityPurchased: it.QuantityPurchased,
			UnitCost:          it.UnitCost,
			ConversionFactor:  it.ConversionFactor,
			TaxRate:           it.TaxRate,
			TaxAmount:         it.TaxAmount,
		})
	}

	var invPtr *string
	if trimmed := strings.TrimSpace(sub.InvoiceNumber); trimmed != "" {
		invPtr = &trimmed
	}
	var notesPtr *string
	if trimmed := strings.TrimSpace(sub.Notes); trimmed != "" {
		notesPtr = &trimmed
	}

	apiReq := service.PurchaseRequest{
		SupplierID:    sub.SupplierID,
		PurchaseDate:  &purchaseDate,
		InvoiceNumber: invPtr,
		TaxAmount:     sub.TaxAmount,
		TaxIncluded:   sub.TaxIncluded,
		Notes:         notesPtr,
		Items:         items,
	}

	id, err := s.apiClient.CreatePurchase(r.Context(), apiReq)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrNotAuthenticated) {
			status = http.StatusUnauthorized
		}
		s.logger.Error("failed to register purchase in Ayurami API", zap.Error(err))
		writeError(w, status, err.Error())
		return
	}

	cached, hasCached := s.popCachedScan(strings.TrimSpace(sub.ScanID))
	rawSupName := strings.TrimSpace(sub.RawSupplierName)
	rawSupNIT := strings.TrimSpace(sub.RawSupplierTaxID)
	if hasCached {
		if rawSupName == "" {
			rawSupName = cached.raw.SupplierName
		}
		if rawSupNIT == "" {
			rawSupNIT = cached.raw.SupplierTaxID
		}
	}

	if s.memory != nil {
		memIn := PurchaseMemoryInput{
			SupplierID:      sub.SupplierID,
			RawSupplierName: rawSupName,
			RawSupplierNIT:  rawSupNIT,
			PurchaseDate:    purchaseDate,
			Items:           sub.Items,
		}
		if memErr := s.memory.RecordPurchaseSubmission(memIn); memErr != nil {
			s.logger.Warn("purchase registered, but failed to persist local scanner memory", zap.Error(memErr))
		}
	}

	if hasCached {
		s.captureDatasetSample(id, sub, cached)
	}

	s.logger.Info("purchase registered via receipt scanner",
		zap.Int64("id", id),
		zap.Int64("supplierId", sub.SupplierID),
		zap.Int("itemsCount", len(sub.Items)),
	)
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":  "success",
		"id":      id,
		"message": "Purchase registered successfully",
	})
}

// BackfillHistory fetches line-item details for up to maxBackfillPurchases historical purchases
// via GET /api/v1/purchases/{id} and populates MemoryStore.SupplierHistory once.
func (s *Server) BackfillHistory(ctx context.Context, purchases []models.Purchase) int {
	if s.memory == nil || !s.memory.NeedsHistoryBackfill() || len(purchases) == 0 {
		return 0
	}
	if !s.backfillMu.TryLock() {
		return 0
	}
	defer s.backfillMu.Unlock()

	if !s.memory.NeedsHistoryBackfill() {
		return 0
	}
	limit := len(purchases)
	if limit > maxBackfillPurchases {
		limit = maxBackfillPurchases
	}
	detailed := make([]models.Purchase, 0, limit)
	for i := 0; i < limit; i++ {
		p := purchases[i]
		if len(p.Details) > 0 {
			detailed = append(detailed, p)
			continue
		}
		if p.ID <= 0 {
			continue
		}
		full, err := s.apiClient.FetchPurchase(ctx, p.ID)
		if err != nil {
			s.logger.Debug("skipping purchase during history backfill", zap.Int64("purchaseId", p.ID), zap.Error(err))
			continue
		}
		detailed = append(detailed, full)
	}

	recorded, err := s.memory.RecordBackfillPurchases(detailed)
	if err != nil {
		s.logger.Warn("failed to persist backfilled supplier purchase history", zap.Error(err))
		return 0
	}
	s.logger.Info("backfilled supplier purchase history",
		zap.Int("purchasesFetched", len(detailed)),
		zap.Int("itemsRecorded", recorded),
	)
	return recorded
}

func (s *Server) persistDatasetCatalog(snap CatalogSnapshot) {
	if s.dataset == nil || (len(snap.Products) == 0 && len(snap.Suppliers) == 0) {
		return
	}
	if err := s.dataset.SaveCatalog(snap); err != nil {
		s.logger.Warn("failed to update local golden dataset catalog", zap.Error(err))
	}
}

func (s *Server) cacheScan(entry cachedScan) string {
	var rawID [8]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return fmt.Sprintf("scan-%d", s.nowFunc().UnixNano())
	}
	id := hex.EncodeToString(rawID[:])

	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scanCache == nil {
		s.scanCache = make(map[string]cachedScan, 16)
	}
	s.scanCache[id] = entry
	s.scanOrder = append(s.scanOrder, id)
	for len(s.scanOrder) > maxCachedScans {
		evict := s.scanOrder[0]
		s.scanOrder = s.scanOrder[1:]
		delete(s.scanCache, evict)
	}
	return id
}

func (s *Server) popCachedScan(id string) (cachedScan, bool) {
	if id == "" {
		return cachedScan{}, false
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	entry, ok := s.scanCache[id]
	if ok {
		delete(s.scanCache, id)
	}
	return entry, ok
}

func (s *Server) captureDatasetSample(purchaseID int64, sub PurchaseSubmission, cached cachedScan) {
	if s.dataset == nil {
		return
	}
	sample := DatasetSample{
		SavedAt:       s.nowFunc().UTC(),
		PurchaseID:    purchaseID,
		ExtractOpts:   cached.opts,
		ExtractMeta:   cached.meta,
		RawExtraction: cached.raw,
		Confirmed:     sub,
	}
	sampleDir, err := s.dataset.SaveSample(sample, cached.imgBytes)
	if err != nil {
		s.logger.Warn("purchase registered, but failed to save golden dataset sample", zap.Error(err), zap.Int64("purchaseId", purchaseID))
		return
	}
	s.logger.Info("golden dataset sample captured", zap.Int64("purchaseId", purchaseID), zap.String("sampleDir", sampleDir))
}

func parseSubmissionDate(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC), nil
	}
	return time.Time{}, fmt.Errorf("invalid purchaseDate %q: expected YYYY-MM-DD or RFC3339", raw)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
