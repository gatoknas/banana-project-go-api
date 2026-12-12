package receiptscanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/service"
)

// Server serves the local receipt-scanner companion UI and JSON API.
type Server struct {
	extractor  Extractor
	apiClient  AyuramiClient
	memory     *MemoryStore
	uiHTML     []byte
	faviconPNG []byte
	logger     *zap.Logger
	nowFunc    func() time.Time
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
	}
}

// SetFavicon configures the PNG bytes served at GET /favicon.png.
func (s *Server) SetFavicon(pngBytes []byte) {
	s.faviconPNG = pngBytes
}

// Handler returns the configured http.Handler for the companion app.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /favicon.png", s.handleFavicon)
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

	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"ollamaOk":      ollamaOK,
		"ollamaVersion": ollamaVersion,
		"ollamaError":   ollamaErr,
		"model":         model,
		"auth":          s.apiClient.Status(),
	})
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

	raw, meta, err := s.extractor.Extract(r.Context(), imgBytes, ExtractOptions{
		RotateDeg:    rotateDeg,
		MaxEdgePx:    DefaultMaxEdgePx,
		HighContrast: highContrast,
	})
	if err != nil {
		s.logger.Error("receipt extraction failed", zap.Error(err))
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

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
		}
	} else {
		catalogWarning = "Not logged into Ayurami API — sign in to match suppliers and products."
	}

	var mem MemoryData
	if s.memory != nil {
		mem = s.memory.Snapshot()
	}

	matched := MatchReceipt(norm, catalog, mem)
	writeJSON(w, http.StatusOK, map[string]any{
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

	if s.memory != nil {
		if memErr := s.memory.RecordSubmission(sub.Items); memErr != nil {
			s.logger.Warn("purchase registered, but failed to persist local scanner memory", zap.Error(memErr))
		}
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
