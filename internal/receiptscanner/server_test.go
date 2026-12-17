package receiptscanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

type mockExtractor struct {
	version    string
	healthErr  error
	extractRes ExtractedReceipt
	extractErr error
}

func (m *mockExtractor) Extract(ctx context.Context, imgBytes []byte, opts ExtractOptions) (ExtractedReceipt, ExtractMeta, error) {
	if m.extractErr != nil {
		return ExtractedReceipt{}, ExtractMeta{}, m.extractErr
	}
	return m.extractRes, ExtractMeta{Model: DefaultModelName, WallSeconds: 3.1, OutputTokens: 150}, nil
}

func (m *mockExtractor) Health(ctx context.Context) (string, error) {
	return m.version, m.healthErr
}

type mockAyuramiClient struct {
	status           AuthStatus
	loginErr         error
	catalog          CatalogSnapshot
	catalogErr       error
	purchasesByID    map[int64]models.Purchase
	fetchPurErr      error
	createSupID      int64
	createSupErr     error
	createProdID     int64
	createProdErr    error
	createPurID      int64
	createPurErr     error
	lastPurchaseReq  *service.PurchaseRequest
}

func (m *mockAyuramiClient) Login(ctx context.Context, baseURL, username, password string) (AuthStatus, error) {
	if m.loginErr != nil {
		return AuthStatus{}, m.loginErr
	}
	m.status = AuthStatus{Authenticated: true, BaseURL: baseURL, Username: username, AuthProvider: "legacy"}
	return m.status, nil
}
func (m *mockAyuramiClient) LoginWithOIDC(ctx context.Context, baseURL string, tokens OIDCTokens, refresher TokenRefresher) (AuthStatus, error) {
	if m.loginErr != nil {
		return AuthStatus{}, m.loginErr
	}
	m.status = AuthStatus{Authenticated: true, BaseURL: baseURL, Username: "oidc-user", FullName: "OIDC User", AuthProvider: "oidc"}
	return m.status, nil
}
func (m *mockAyuramiClient) Logout()            { m.status.Authenticated = false; m.status.Username = "" }
func (m *mockAyuramiClient) Status() AuthStatus { return m.status }
func (m *mockAyuramiClient) FetchCatalog(ctx context.Context) (CatalogSnapshot, error) {
	if !m.status.Authenticated {
		return CatalogSnapshot{}, ErrNotAuthenticated
	}
	return m.catalog, m.catalogErr
}
func (m *mockAyuramiClient) FetchPurchase(ctx context.Context, id int64) (models.Purchase, error) {
	if !m.status.Authenticated {
		return models.Purchase{}, ErrNotAuthenticated
	}
	if m.fetchPurErr != nil {
		return models.Purchase{}, m.fetchPurErr
	}
	if p, ok := m.purchasesByID[id]; ok {
		return p, nil
	}
	return models.Purchase{ID: id}, nil
}
func (m *mockAyuramiClient) CreateSupplier(ctx context.Context, req service.SupplierRequest) (int64, error) {
	return m.createSupID, m.createSupErr
}
func (m *mockAyuramiClient) CreateProduct(ctx context.Context, req service.ProductRequest) (int64, error) {
	return m.createProdID, m.createProdErr
}
func (m *mockAyuramiClient) CreatePurchase(ctx context.Context, req service.PurchaseRequest) (int64, error) {
	m.lastPurchaseReq = &req
	return m.createPurID, m.createPurErr
}

func newTestServer(t *testing.T, ext Extractor, api AyuramiClient) *Server {
	t.Helper()
	mem, err := NewMemoryStore(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatalf("NewMemoryStore() error = %v", err)
	}
	srv := NewServer(ext, api, mem, nil, nil)
	srv.nowFunc = func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) }
	return srv
}

func TestServerEndpoints(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		authed     bool
		extErr     error
		wantStatus int
		wantSubstr string
	}{
		{name: "Index serves embedded HTML", method: http.MethodGet, path: "/", wantStatus: http.StatusOK, wantSubstr: "Ayurami"},
		{name: "Favicon returns 404 when not set", method: http.MethodGet, path: "/favicon.png", wantStatus: http.StatusNotFound},
		{name: "Unknown path returns 404", method: http.MethodGet, path: "/nope", wantStatus: http.StatusNotFound},
		{name: "Health reports Ollama and auth status", method: http.MethodGet, path: "/api/health", wantStatus: http.StatusOK, wantSubstr: `"ollamaOk":true`},
		{name: "Login succeeds with valid JSON", method: http.MethodPost, path: "/api/auth/login", body: `{"baseUrl":"https://api.ayurami.com","username":"admin","password":"secret"}`, wantStatus: http.StatusOK, wantSubstr: `"authenticated":true`},
		{name: "Login rejects malformed JSON", method: http.MethodPost, path: "/api/auth/login", body: `{bad`, wantStatus: http.StatusBadRequest},
		{name: "Logout clears session", method: http.MethodPost, path: "/api/auth/logout", authed: true, wantStatus: http.StatusOK, wantSubstr: `"authenticated":false`},
		{name: "Catalog requires auth", method: http.MethodGet, path: "/api/catalog", authed: false, wantStatus: http.StatusUnauthorized},
		{name: "Catalog returns snapshot when authed", method: http.MethodGet, path: "/api/catalog", authed: true, wantStatus: http.StatusOK, wantSubstr: `"suppliers"`},
		{name: "CreateSupplier validates required phone", method: http.MethodPost, path: "/api/suppliers", authed: true, body: `{"companyName":"Test"}`, wantStatus: http.StatusBadRequest},
		{name: "CreateSupplier succeeds", method: http.MethodPost, path: "/api/suppliers", authed: true, body: `{"companyName":"Test","phone":"3001234567"}`, wantStatus: http.StatusCreated, wantSubstr: `"id":55`},
		{name: "CreateProduct validates categoryId", method: http.MethodPost, path: "/api/products", authed: true, body: `{"name":"Mango"}`, wantStatus: http.StatusBadRequest},
		{name: "CreateProduct succeeds", method: http.MethodPost, path: "/api/products", authed: true, body: `{"name":"Mango","categoryId":2,"unitOfMeasureId":3}`, wantStatus: http.StatusCreated, wantSubstr: `"id":66`},
		{name: "CreatePurchase blocks zero-total purchase", method: http.MethodPost, path: "/api/purchases", authed: true, body: `{"supplierId":8,"purchaseDate":"2026-09-25","items":[{"productId":15,"quantityPurchased":4,"unitCost":0,"conversionFactor":1}]}`, wantStatus: http.StatusBadRequest, wantSubstr: "unit cost"},
		{name: "CreatePurchase rejects invalid date", method: http.MethodPost, path: "/api/purchases", authed: true, body: `{"supplierId":8,"purchaseDate":"bad-date","items":[{"productId":15,"quantityPurchased":4,"unitCost":3500,"conversionFactor":1}]}`, wantStatus: http.StatusBadRequest, wantSubstr: "invalid purchaseDate"},
		{name: "CreatePurchase succeeds and records memory", method: http.MethodPost, path: "/api/purchases", authed: true, body: `{"supplierId":8,"purchaseDate":"2026-09-25","invoiceNumber":"0809","notes":"ok","declaredTotal":14000,"items":[{"rawDescription":"Bananas","productId":15,"purchaseUnitId":3,"quantityPurchased":4,"unitCost":3500,"conversionFactor":1}]}`, wantStatus: http.StatusCreated, wantSubstr: `"id":77`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := &mockExtractor{version: "0.40.21", healthErr: tt.extErr}
			api := &mockAyuramiClient{
				status:       AuthStatus{Authenticated: tt.authed, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog:      testCatalog(),
				createSupID:  55,
				createProdID: 66,
				createPurID:  77,
			}
			srv := newTestServer(t, ext, api)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body=%s)", rr.Code, tt.wantStatus, rr.Body.String())
			}
			if tt.wantSubstr != "" && !strings.Contains(rr.Body.String(), tt.wantSubstr) {
				t.Errorf("body = %q, want substring %q", rr.Body.String(), tt.wantSubstr)
			}
		})
	}
}

func TestServerErrorPathsAndDateParsing(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		api        *mockAyuramiClient
		ext        *mockExtractor
		wantStatus int
	}{
		{
			name:       "Health when Ollama is offline returns ollamaOk false",
			method:     http.MethodGet,
			path:       "/api/health",
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{healthErr: errors.New("connection refused")},
			wantStatus: http.StatusOK,
		},
		{
			name:       "Login failure returns 401",
			method:     http.MethodPost,
			path:       "/api/auth/login",
			body:       `{"baseUrl":"https://api.ayurami.com","username":"admin","password":"bad"}`,
			api:        &mockAyuramiClient{loginErr: errors.New("invalid credentials")},
			ext:        &mockExtractor{},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "Catalog backend error returns 502",
			method:     http.MethodGet,
			path:       "/api/catalog",
			api:        &mockAyuramiClient{status: AuthStatus{Authenticated: true}, catalogErr: errors.New("upstream 500")},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "CreateSupplier bad JSON returns 400",
			method:     http.MethodPost,
			path:       "/api/suppliers",
			body:       `{bad`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateSupplier missing companyName returns 400",
			method:     http.MethodPost,
			path:       "/api/suppliers",
			body:       `{"companyName":"","phone":"123"}`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateSupplier unauthorized returns 401",
			method:     http.MethodPost,
			path:       "/api/suppliers",
			body:       `{"companyName":"X","phone":"123"}`,
			api:        &mockAyuramiClient{createSupErr: ErrNotAuthenticated},
			ext:        &mockExtractor{},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "CreateProduct bad JSON returns 400",
			method:     http.MethodPost,
			path:       "/api/products",
			body:       `{bad`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateProduct empty name returns 400",
			method:     http.MethodPost,
			path:       "/api/products",
			body:       `{"name":"","categoryId":1,"unitOfMeasureId":1}`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreateProduct unauthorized returns 401",
			method:     http.MethodPost,
			path:       "/api/products",
			body:       `{"name":"X","categoryId":1,"unitOfMeasureId":1}`,
			api:        &mockAyuramiClient{createProdErr: ErrNotAuthenticated},
			ext:        &mockExtractor{},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "CreatePurchase bad JSON returns 400",
			method:     http.MethodPost,
			path:       "/api/purchases",
			body:       `{bad`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "CreatePurchase unauthorized returns 401",
			method:     http.MethodPost,
			path:       "/api/purchases",
			body:       `{"supplierId":8,"purchaseDate":"","items":[{"productId":15,"quantityPurchased":1,"unitCost":5000,"conversionFactor":1}]}`,
			api:        &mockAyuramiClient{createPurErr: ErrNotAuthenticated},
			ext:        &mockExtractor{},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "CreatePurchase RFC3339 date succeeds",
			method:     http.MethodPost,
			path:       "/api/purchases",
			body:       `{"supplierId":8,"purchaseDate":"2026-09-25T12:00:00Z","items":[{"productId":15,"quantityPurchased":1,"unitCost":5000,"conversionFactor":1}]}`,
			api:        &mockAyuramiClient{createPurID: 88},
			ext:        &mockExtractor{},
			wantStatus: http.StatusCreated,
		},
		{
			name:       "Scan with non-multipart body returns 400",
			method:     http.MethodPost,
			path:       "/api/scan",
			body:       `not-multipart`,
			api:        &mockAyuramiClient{},
			ext:        &mockExtractor{},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, tt.ext, tt.api)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)
			if rr.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body=%s)", rr.Code, tt.wantStatus, rr.Body.String())
			}
		})
	}

	t.Run("Favicon serves PNG bytes when configured", func(t *testing.T) {
		srv := newTestServer(t, &mockExtractor{}, &mockAyuramiClient{})
		srv.SetFavicon([]byte{0x89, 0x50, 0x4E, 0x47})
		req := httptest.NewRequest(http.MethodGet, "/favicon.png", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "image/png" {
			t.Errorf("got status=%d content-type=%q, want 200 image/png", rr.Code, rr.Header().Get("Content-Type"))
		}
	})
}

func TestServerScanEndpoint(t *testing.T) {
	tests := []struct {
		name       string
		withFile   bool
		authed     bool
		extractErr error
		wantStatus int
		wantSubstr string
	}{
		{
			name:       "Missing image returns 400",
			withFile:   false,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "Extractor error returns 502",
			withFile:   true,
			extractErr: errors.New("ollama offline"),
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "Successful scan with authenticated catalog matches supplier",
			withFile:   true,
			authed:     true,
			wantStatus: http.StatusOK,
			wantSubstr: `"matchedId":8`,
		},
		{
			name:       "Successful scan without login returns catalog warning",
			withFile:   true,
			authed:     false,
			wantStatus: http.StatusOK,
			wantSubstr: `"catalogWarning":"Not logged into Ayurami API`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := &mockExtractor{
				version:    "0.40.21",
				extractErr: tt.extractErr,
				extractRes: ExtractedReceipt{
					SupplierName:  "VERGREEN S.A.S.",
					SupplierTaxID: "901246091-5",
					PurchaseDate:  "2026-09-25",
					InvoiceNumber: "0809",
					DeclaredTotal: 14000,
					Items:         []ExtractedItem{{RawDescription: "Bananas", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000}},
				},
			}
			api := &mockAyuramiClient{
				status:  AuthStatus{Authenticated: tt.authed, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog: testCatalog(),
			}
			srv := newTestServer(t, ext, api)

			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			_ = mw.WriteField("rotate", "270")
			_ = mw.WriteField("highContrast", "true")
			if tt.withFile {
				fw, _ := mw.CreateFormFile("image", "receipt.png")
				_, _ = fw.Write(makeTestPNG(t, 16, 16))
			}
			_ = mw.Close()

			req := httptest.NewRequest(http.MethodPost, "/api/scan", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body=%s)", rr.Code, tt.wantStatus, rr.Body.String())
			}
			if tt.wantSubstr != "" && !strings.Contains(rr.Body.String(), tt.wantSubstr) {
				t.Errorf("body = %q, want substring %q", rr.Body.String(), tt.wantSubstr)
			}
		})
	}
}

func TestServerGoldenDatasetCapture(t *testing.T) {
	tests := []struct {
		name           string
		attachDataset  bool
		sendScanID     bool
		unknownScanID  bool
		wantSampleCnt  int
		wantCatalogCnt int
	}{
		{
			name:           "Captures image, raw extraction, confirmed submission and catalog on submit",
			attachDataset:  true,
			sendScanID:     true,
			wantSampleCnt:  1,
			wantCatalogCnt: len(testCatalog().Products),
		},
		{
			name:           "Skips sample capture cleanly when scanId is unknown",
			attachDataset:  true,
			unknownScanID:  true,
			wantSampleCnt:  0,
			wantCatalogCnt: len(testCatalog().Products),
		},
		{
			name:          "Skips capture cleanly when no DatasetStore is attached",
			attachDataset: false,
			sendScanID:    true,
			wantSampleCnt: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := &mockExtractor{
				version: "0.40.22",
				extractRes: ExtractedReceipt{
					SupplierName:  "VERGREEN S.A.S.",
					SupplierTaxID: "901246091-5",
					PurchaseDate:  "2026-12-13",
					InvoiceNumber: "0809",
					DeclaredTotal: 14000,
					Items:         []ExtractedItem{{RawDescription: "Bananas", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000}},
				},
			}
			api := &mockAyuramiClient{
				status:      AuthStatus{Authenticated: true, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog:     testCatalog(),
				createPurID: 99,
			}
			srv := newTestServer(t, ext, api)

			var ds *DatasetStore
			if tt.attachDataset {
				var err error
				ds, err = NewDatasetStore(t.TempDir())
				if err != nil {
					t.Fatalf("NewDatasetStore() error = %v", err)
				}
				srv.SetDataset(ds)
			}

			// Step 1: Scan receipt to populate scanCache and receive scanId.
			var scanBody bytes.Buffer
			mw := multipart.NewWriter(&scanBody)
			_ = mw.WriteField("rotate", "270")
			fw, _ := mw.CreateFormFile("image", "receipt.png")
			_, _ = fw.Write(makeTestPNG(t, 16, 16))
			_ = mw.Close()

			scanReq := httptest.NewRequest(http.MethodPost, "/api/scan", &scanBody)
			scanReq.Header.Set("Content-Type", mw.FormDataContentType())
			scanRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(scanRR, scanReq)
			if scanRR.Code != http.StatusOK {
				t.Fatalf("scan status = %d, want 200 (body=%s)", scanRR.Code, scanRR.Body.String())
			}

			var scanResp struct {
				ScanID string `json:"scanId"`
			}
			if err := json.Unmarshal(scanRR.Body.Bytes(), &scanResp); err != nil {
				t.Fatalf("unmarshal scan response: %v", err)
			}
			if scanResp.ScanID == "" {
				t.Fatalf("expected non-empty scanId in scan response")
			}

			// Step 2: Submit confirmed purchase.
			subScanID := ""
			if tt.sendScanID {
				subScanID = scanResp.ScanID
			} else if tt.unknownScanID {
				subScanID = "non-existent-scan-id"
			}
			subPayload := PurchaseSubmission{
				ScanID:        subScanID,
				SupplierID:    8,
				PurchaseDate:  "2026-12-13",
				InvoiceNumber: "0809",
				DeclaredTotal: 14000,
				Items: []PurchaseSubmissionItem{
					{RawDescription: "Bananas", ProductID: 15, QuantityPurchased: 4, UnitCost: 3500, ConversionFactor: 1},
				},
			}
			subBytes, _ := json.Marshal(subPayload)
			subReq := httptest.NewRequest(http.MethodPost, "/api/purchases", bytes.NewReader(subBytes))
			subReq.Header.Set("Content-Type", "application/json")
			subRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(subRR, subReq)
			if subRR.Code != http.StatusCreated {
				t.Fatalf("purchase status = %d, want 201 (body=%s)", subRR.Code, subRR.Body.String())
			}

			if ds == nil {
				return
			}
			samples, err := ds.LoadSamples()
			if err != nil {
				t.Fatalf("LoadSamples() error = %v", err)
			}
			if len(samples) != tt.wantSampleCnt {
				t.Fatalf("len(samples) = %d, want %d", len(samples), tt.wantSampleCnt)
			}
			if tt.wantSampleCnt == 1 {
				got := samples[0].Sample
				if got.PurchaseID != 99 || got.ExtractOpts.RotateDeg != 270 || got.Confirmed.SupplierID != 8 {
					t.Errorf("unexpected captured sample: %+v", got)
				}
			}
			if tt.wantCatalogCnt > 0 {
				cat, err := ds.LoadCatalog("")
				if err != nil {
					t.Fatalf("LoadCatalog() error = %v", err)
				}
				if len(cat.Products) != tt.wantCatalogCnt {
					t.Errorf("catalog products = %d, want %d", len(cat.Products), tt.wantCatalogCnt)
				}
			}
		})
	}
}

func TestServerBackfillHistoryAndSynonyms(t *testing.T) {
	fixedDate := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		purchases      []models.Purchase
		fetchErr       error
		wantRecorded   int
		wantHistCount  int
		wantNeedAfter  bool
	}{
		{
			name: "Backfills purchase details via FetchPurchase once",
			purchases: []models.Purchase{
				{ID: 42, SupplierID: 8, PurchaseDate: fixedDate},
				{ID: 43, SupplierID: 8, PurchaseDate: fixedDate, Details: []models.PurchaseDetail{{ProductID: 15, QuantityPurchased: 1}}},
			},
			wantRecorded:  2,
			wantHistCount: 2,
			wantNeedAfter: false,
		},
		{
			name:          "Empty purchases list is a no-op",
			purchases:     nil,
			wantRecorded:  0,
			wantHistCount: 0,
			wantNeedAfter: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &mockAyuramiClient{
				status:      AuthStatus{Authenticated: true, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog:     testCatalog(),
				fetchPurErr: tt.fetchErr,
				purchasesByID: map[int64]models.Purchase{
					42: {
						ID:           42,
						SupplierID:   8,
						PurchaseDate: fixedDate,
						Details:      []models.PurchaseDetail{{ProductID: 15, QuantityPurchased: 4}},
					},
				},
			}
			srv := newTestServer(t, &mockExtractor{version: "0.40.22"}, api)
			synStore, err := NewSynonymStore(filepath.Join(t.TempDir(), "synonyms.json"))
			if err != nil {
				t.Fatalf("NewSynonymStore() error = %v", err)
			}
			srv.SetSynonyms(synStore)

			got := srv.BackfillHistory(context.Background(), tt.purchases)
			if got != tt.wantRecorded {
				t.Errorf("BackfillHistory() = %d, want %d", got, tt.wantRecorded)
			}
			if srv.memory.NeedsHistoryBackfill() != tt.wantNeedAfter {
				t.Errorf("NeedsHistoryBackfill() = %v, want %v", srv.memory.NeedsHistoryBackfill(), tt.wantNeedAfter)
			}
			snap := srv.memory.Snapshot()
			if snap.SupplierHistory["8"]["15"].Count != tt.wantHistCount {
				t.Errorf("SupplierHistory[8][15].Count = %d, want %d", snap.SupplierHistory["8"]["15"].Count, tt.wantHistCount)
			}
		})
	}
}

func TestServerEmbedderIntegrationAndGracefulFallback(t *testing.T) {
	tests := []struct {
		name           string
		embedder       Embedder
		wantHealthPart string
		wantStatus     int
	}{
		{
			name:           "Healthy embedder reported in health and used on scan",
			embedder:       &mockEmbedder{model: "bge-m3"},
			wantHealthPart: `"embedModel":"bge-m3"`,
			wantStatus:     http.StatusOK,
		},
		{
			name:           "Failing embedder degrades gracefully to fuzzy-only on scan",
			embedder:       &mockEmbedder{model: "bge-m3", err: errors.New("embed offline")},
			wantHealthPart: `"embedModel":"bge-m3"`,
			wantStatus:     http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := &mockExtractor{
				version: "0.40.22",
				extractRes: ExtractedReceipt{
					SupplierName:  "VERGREEN S.A.S.",
					SupplierTaxID: "901246091-5",
					PurchaseDate:  "2026-12-13",
					DeclaredTotal: 14000,
					Items:         []ExtractedItem{{RawDescription: "Bananas", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000}},
				},
			}
			api := &mockAyuramiClient{
				status:  AuthStatus{Authenticated: true, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog: testCatalog(),
			}
			srv := newTestServer(t, ext, api)
			cache, err := NewEmbeddingCache(filepath.Join(t.TempDir(), "emb.json"))
			if err != nil {
				t.Fatalf("NewEmbeddingCache() error = %v", err)
			}
			srv.SetEmbedder(tt.embedder, cache)

			hRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(hRR, httptest.NewRequest(http.MethodGet, "/api/health", nil))
			if !strings.Contains(hRR.Body.String(), tt.wantHealthPart) {
				t.Errorf("health body = %s, want %s", hRR.Body.String(), tt.wantHealthPart)
			}

			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("image", "receipt.png")
			_, _ = fw.Write(makeTestPNG(t, 12, 12))
			_ = mw.Close()

			scanReq := httptest.NewRequest(http.MethodPost, "/api/scan", &body)
			scanReq.Header.Set("Content-Type", mw.FormDataContentType())
			scanRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(scanRR, scanReq)
			if scanRR.Code != tt.wantStatus {
				t.Errorf("scan status = %d, want %d (body=%s)", scanRR.Code, tt.wantStatus, scanRR.Body.String())
			}
		})
	}
}

func TestServerRerankerIntegrationAndFallback(t *testing.T) {
	tests := []struct {
		name           string
		reranker       Reranker
		wantHealthPart string
		wantScanPart   string
	}{
		{
			name: "Healthy reranker resolves uncertain item and reports rerankModel",
			reranker: &mockReranker{
				model:     "qwen3-vl:4b-instruct",
				decisions: []RerankDecision{{LineNo: 1, Choice: "1", Confidence: 0.91}},
			},
			wantHealthPart: `"rerankModel":"qwen3-vl:4b-instruct"`,
			wantScanPart:   `"productMatchSource":"reranker"`,
		},
		{
			name:           "Failing reranker falls back cleanly without breaking scan",
			reranker:       &mockReranker{model: "qwen3-vl:4b-instruct", err: errors.New("timeout")},
			wantHealthPart: `"rerankModel":"qwen3-vl:4b-instruct"`,
			wantScanPart:   `"match":`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := &mockExtractor{
				version: "0.40.22",
				extractRes: ExtractedReceipt{
					SupplierName:  "VERGREEN S.A.S.",
					SupplierTaxID: "901246091-5",
					PurchaseDate:  "2026-12-13",
					DeclaredTotal: 14000,
					// Ambiguous description ("Ban") stays uncertain (< matched) so reranker runs.
					Items: []ExtractedItem{{RawDescription: "Ban fresco", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000}},
				},
			}
			api := &mockAyuramiClient{
				status:  AuthStatus{Authenticated: true, BaseURL: "https://api.ayurami.com", Username: "admin"},
				catalog: testCatalog(),
			}
			srv := newTestServer(t, ext, api)
			srv.SetReranker(tt.reranker)

			hRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(hRR, httptest.NewRequest(http.MethodGet, "/api/health", nil))
			if !strings.Contains(hRR.Body.String(), tt.wantHealthPart) {
				t.Errorf("health body = %s, want %s", hRR.Body.String(), tt.wantHealthPart)
			}

			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("image", "receipt.png")
			_, _ = fw.Write(makeTestPNG(t, 12, 12))
			_ = mw.Close()

			scanReq := httptest.NewRequest(http.MethodPost, "/api/scan", &body)
			scanReq.Header.Set("Content-Type", mw.FormDataContentType())
			scanRR := httptest.NewRecorder()
			srv.Handler().ServeHTTP(scanRR, scanReq)
			if scanRR.Code != http.StatusOK {
				t.Fatalf("scan status = %d, want 200 (body=%s)", scanRR.Code, scanRR.Body.String())
			}
			if !strings.Contains(scanRR.Body.String(), tt.wantScanPart) {
				t.Errorf("scan body missing %q: %s", tt.wantScanPart, scanRR.Body.String())
			}
		})
	}
}

func TestServer_OIDCRoutes(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") == "valid-code" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "oidc-tok",
				"refresh_token": "oidc-ref",
				"expires_in":    1800,
			})
			return
		}
		http.Error(w, "invalid_grant", http.StatusBadRequest)
	}))
	defer tokenServer.Close()

	oidcClient, err := NewOIDCClient(OIDCConfig{
		IssuerURL:   DefaultOIDCIssuerURL,
		ClientID:    "ayurami-receipt-scanner",
		RedirectURI: "http://127.0.0.1:8095/auth/callback",
		TokenURL:    tokenServer.URL,
	})
	if err != nil {
		t.Fatalf("NewOIDCClient: %v", err)
	}

	t.Run("unconfigured OIDC returns 503 on /auth/login and /auth/callback", func(t *testing.T) {
		srv := NewServer(&mockExtractor{}, &mockAyuramiClient{}, nil, nil, nil)
		for _, path := range []string{"/auth/login", "/auth/callback"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("%s status = %d, want 503", path, w.Code)
			}
		}
	})

	t.Run("login redirects to Authentik and callback completes OIDC session", func(t *testing.T) {
		apiMock := &mockAyuramiClient{}
		srv := NewServer(&mockExtractor{}, apiMock, nil, nil, nil)
		srv.SetOIDC(oidcClient)

		// 1. GET /auth/login
		req := httptest.NewRequest(http.MethodGet, "/auth/login?target=https://api.ayurami.com", nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatalf("expected 302 redirect, got %d", w.Code)
		}
		loc := w.Header().Get("Location")
		if !strings.Contains(loc, "code_challenge_method=S256") {
			t.Fatalf("expected PKCE S256 in redirect URL, got %q", loc)
		}
		// Extract state from redirect location
		stateIdx := strings.Index(loc, "state=")
		stateVal := loc[stateIdx+len("state="):]
		if amp := strings.Index(stateVal, "&"); amp >= 0 {
			stateVal = stateVal[:amp]
		}

		// 2. GET /auth/callback with valid code & state
		cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?state="+stateVal+"&code=valid-code", nil)
		cbW := httptest.NewRecorder()
		srv.Handler().ServeHTTP(cbW, cbReq)
		if cbW.Code != http.StatusFound || cbW.Header().Get("Location") != "/" {
			t.Fatalf("expected redirect to /, got %d -> %q", cbW.Code, cbW.Header().Get("Location"))
		}
		if !apiMock.Status().Authenticated || apiMock.Status().AuthProvider != "oidc" {
			t.Errorf("expected authenticated OIDC session, got %+v", apiMock.Status())
		}

		// 3. GET /auth/callback with IdP error redirects with auth_error
		errReq := httptest.NewRequest(http.MethodGet, "/auth/callback?error=access_denied&error_description=cancelled", nil)
		errW := httptest.NewRecorder()
		srv.Handler().ServeHTTP(errW, errReq)
		if errW.Code != http.StatusFound || !strings.Contains(errW.Header().Get("Location"), "auth_error=cancelled") {
			t.Errorf("expected auth_error redirect, got %d -> %q", errW.Code, errW.Header().Get("Location"))
		}

		// 4. GET /auth/callback with invalid state redirects with auth_error
		badReq := httptest.NewRequest(http.MethodGet, "/auth/callback?state=bad&code=valid-code", nil)
		badW := httptest.NewRecorder()
		srv.Handler().ServeHTTP(badW, badReq)
		if badW.Code != http.StatusFound || !strings.Contains(badW.Header().Get("Location"), "auth_error=") {
			t.Errorf("expected auth_error redirect on bad state, got %d -> %q", badW.Code, badW.Header().Get("Location"))
		}
	})
}
