package receiptscanner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
)

type mockReranker struct {
	model     string
	calls     int
	lastReq   RerankRequest
	decisions []RerankDecision
	err       error
}

func (m *mockReranker) Model() string {
	if m.model == "" {
		return DefaultModelName
	}
	return m.model
}

func (m *mockReranker) Rerank(ctx context.Context, req RerankRequest) ([]RerankDecision, error) {
	m.calls++
	m.lastReq = req
	if m.err != nil {
		return nil, m.err
	}
	return m.decisions, nil
}

func TestOllamaReranker(t *testing.T) {
	sampleReq := RerankRequest{
		SupplierName: "VERGREEN S.A.S.",
		Items: []RerankItemInput{
			{
				LineNo:         1,
				RawDescription: "PATATA AMARILLA LAVADA",
				Quantity:       3,
				RawUnit:        "kg",
				UnitCost:       4000,
				Candidates: []RerankCandidate{
					{Index: 1, ProductID: 95, Name: "Papa criolla", Description: "Papa amarilla", UnitName: "Kilogramo (kg)", BoughtFromSupplier: true, Score: 0.46},
				},
			},
		},
	}

	tests := []struct {
		name       string
		req        RerankRequest
		status     int
		body       string
		wantErr    bool
		wantCount  int
		wantChoice string
	}{
		{
			name:   "Valid batched JSON response parses decisions cleanly",
			req:    sampleReq,
			status: http.StatusOK,
			body: func() string {
				b, _ := json.Marshal(map[string]any{
					"message": map[string]string{
						"content": `{"decisions":[{"line_no":1,"choice":"1","confidence":0.92}]}`,
					},
				})
				return string(b)
			}(),
			wantCount:  1,
			wantChoice: "1",
		},
		{
			name:      "Empty items slice short-circuits without calling Ollama",
			req:       RerankRequest{SupplierName: "Test"},
			status:    http.StatusOK,
			wantCount: 0,
		},
		{
			name:    "HTTP 500 returns error",
			req:     sampleReq,
			status:  http.StatusInternalServerError,
			body:    `server error`,
			wantErr: true,
		},
		{
			name:    "Ollama JSON error field returns error",
			req:     sampleReq,
			status:  http.StatusOK,
			body:    `{"error":"model busy"}`,
			wantErr: true,
		},
		{
			name:    "Malformed model JSON content returns error",
			req:     sampleReq,
			status:  http.StatusOK,
			body:    `{"message":{"content":"{not-json"}}`,
			wantErr: true,
		},
		{
			name:    "Malformed outer JSON returns error",
			req:     sampleReq,
			status:  http.StatusOK,
			body:    `{bad`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var capturedBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var raw map[string]any
				_ = json.NewDecoder(r.Body).Decode(&raw)
				b, _ := json.Marshal(raw)
				capturedBody = string(b)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			rr := NewOllamaReranker(srv.URL, "", srv.Client(), nil)
			if rr.Model() != DefaultModelName {
				t.Errorf("Model() = %q, want %q", rr.Model(), DefaultModelName)
			}

			got, err := rr.Rerank(context.Background(), tt.req)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Rerank() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(got) != tt.wantCount {
				t.Fatalf("len(decisions) = %d, want %d", len(got), tt.wantCount)
			}
			if tt.wantCount > 0 {
				if got[0].Choice != tt.wantChoice {
					t.Errorf("choice = %q, want %q", got[0].Choice, tt.wantChoice)
				}
				if !strings.Contains(capturedBody, "bought_before=true") || !strings.Contains(capturedBody, "PATATA AMARILLA") {
					t.Errorf("prompt missing expected candidate enrichment: %s", capturedBody)
				}
			}
		})
	}
}

func TestApplyReranker(t *testing.T) {
	cat := CatalogSnapshot{
		Suppliers: []models.Supplier{{ID: 8, CompanyName: "vergreen sas"}},
		Products: []models.Product{
			{ID: 15, Name: "Banano", UnitOfMeasureID: 3},
			{ID: 44, Name: "Vaso 7 blanco", UnitOfMeasureID: 1},
			{ID: 95, Name: "Papa criolla", Description: strPtr("Papa amarilla"), UnitOfMeasureID: 3},
		},
		UnitsOfMeasure: []models.UnitOfMeasure{
			{ID: 1, Name: "Unidad", Abbreviation: "und"},
			{ID: 3, Name: "Kilogramo", Abbreviation: "kg"},
		},
	}
	mem := MemoryData{
		SupplierHistory: map[string]map[string]SupplierProductStat{
			"8": {"95": {Count: 3, LastSeen: time.Now().UTC()}},
		},
		ConversionFactors: map[string]float64{"95:3": 2.5},
	}

	tests := []struct {
		name           string
		item           MatchedItem
		reranker       *mockReranker
		wantCalls      int
		wantSent       int
		wantProdID     int64
		wantStatus     string
		wantSource     string
		wantConvFactor float64
		wantErr        bool
	}{
		{
			name: "Promotes corroborated uncertain item to matched and recalls conversion factor",
			item: MatchedItem{
				NormalizedItem:    NormalizedItem{RawDescription: "PATATA AMARILLA", CleanDescription: "PATATA AMARILLA", RawUnit: "kg", Quantity: 3, UnitCost: 4000},
				ProductStatus:     MatchStatusCandidate,
				ProductConfidence: 0.46,
				Alternatives:      []ProductMatch{{ProductID: 95, Name: "Papa criolla", Confidence: 0.46}},
				ConversionFactor:  1,
			},
			reranker: &mockReranker{
				decisions: []RerankDecision{{LineNo: 1, Choice: "1", Confidence: 0.90}},
			},
			wantCalls:      1,
			wantSent:       1,
			wantProdID:     95,
			wantStatus:     MatchStatusMatched,
			wantSource:     MatchSourceReranker,
			wantConvFactor: 2.5,
		},
		{
			name: "Zero-prior LLM pick stays suggested to prevent false-confident matches",
			item: MatchedItem{
				NormalizedItem:    NormalizedItem{RawDescription: "TUBERCULO AMARILLO", CleanDescription: "TUBERCULO AMARILLO", RawUnit: "kg", Quantity: 2, UnitCost: 3000},
				ProductStatus:     MatchStatusCandidate,
				ProductConfidence: 0.0,
				Alternatives:      []ProductMatch{{ProductID: 95, Name: "Papa criolla", Confidence: 0.0}},
				ConversionFactor:  1,
			},
			reranker: &mockReranker{
				decisions: []RerankDecision{{LineNo: 1, Choice: "1", Confidence: 0.92}},
			},
			wantCalls:      1,
			wantSent:       1,
			wantProdID:     95,
			wantStatus:     MatchStatusSuggested,
			wantSource:     MatchSourceReranker,
			wantConvFactor: 2.5,
		},
		{
			name: "NONE routes weak uncertain item to ask-before-create candidate flow",
			item: MatchedItem{
				NormalizedItem:    NormalizedItem{RawDescription: "CANDELABRO BRONCE", CleanDescription: "CANDELABRO BRONCE", Quantity: 1, UnitCost: 50000},
				ProductStatus:     MatchStatusSuggested,
				MatchedProductID:  15,
				ProductConfidence: 0.49,
				Alternatives:      []ProductMatch{{ProductID: 15, Name: "Banano", Confidence: 0.49}},
				ConversionFactor:  1,
			},
			reranker: &mockReranker{
				decisions: []RerankDecision{{LineNo: 1, Choice: "NONE", Confidence: 0.20}},
			},
			wantCalls:      1,
			wantSent:       1,
			wantProdID:     0,
			wantStatus:     MatchStatusCandidate,
			wantSource:     MatchSourceReranker,
			wantConvFactor: 1,
		},
		{
			name: "NONE preserves solid hybrid suggestion (>= 0.58) as suggested",
			item: MatchedItem{
				NormalizedItem:     NormalizedItem{RawDescription: "BANANO CRIOLLO", CleanDescription: "BANANO CRIOLLO", Quantity: 1, UnitCost: 5000},
				ProductStatus:      MatchStatusSuggested,
				MatchedProductID:   15,
				ProductConfidence:  0.68,
				ProductMatchSource: MatchSourceSemantic,
				Alternatives:       []ProductMatch{{ProductID: 15, Name: "Banano", Confidence: 0.68}},
				ConversionFactor:   1,
			},
			reranker: &mockReranker{
				decisions: []RerankDecision{{LineNo: 1, Choice: "NONE", Confidence: 0.30}},
			},
			wantCalls:      1,
			wantSent:       1,
			wantProdID:     15,
			wantStatus:     MatchStatusSuggested,
			wantSource:     MatchSourceSemantic,
			wantConvFactor: 1,
		},
		{
			name: "Skips already-matched items with zero LLM calls",
			item: MatchedItem{
				NormalizedItem:     NormalizedItem{RawDescription: "Banano", CleanDescription: "Banano", Quantity: 2, UnitCost: 3000},
				ProductStatus:      MatchStatusMatched,
				MatchedProductID:   15,
				ProductConfidence:  0.98,
				ProductMatchSource: MatchSourceMemory,
				Alternatives:       []ProductMatch{{ProductID: 15, Name: "Banano", Confidence: 0.98}},
				ConversionFactor:   1,
			},
			reranker:       &mockReranker{},
			wantCalls:      0,
			wantSent:       0,
			wantProdID:     15,
			wantStatus:     MatchStatusMatched,
			wantSource:     MatchSourceMemory,
			wantConvFactor: 1,
		},
		{
			name: "Reranker error keeps original hybrid match intact",
			item: MatchedItem{
				NormalizedItem:     NormalizedItem{RawDescription: "PATATA", CleanDescription: "PATATA", Quantity: 1, UnitCost: 4000},
				ProductStatus:      MatchStatusSuggested,
				MatchedProductID:   95,
				ProductConfidence:  0.55,
				ProductMatchSource: MatchSourceFuzzy,
				Alternatives:       []ProductMatch{{ProductID: 95, Name: "Papa criolla", Confidence: 0.55}},
				ConversionFactor:   1,
			},
			reranker:       &mockReranker{err: errors.New("ollama timeout")},
			wantCalls:      1,
			wantSent:       1,
			wantProdID:     95,
			wantStatus:     MatchStatusSuggested,
			wantSource:     MatchSourceFuzzy,
			wantConvFactor: 1,
			wantErr:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := &MatchResult{
				Receipt:  NormalizedReceipt{SupplierName: "VERGREEN S.A.S."},
				Supplier: SupplierMatchResult{MatchedID: 8, Status: MatchStatusMatched},
				Items:    []MatchedItem{tt.item},
			}
			sent, err := ApplyReranker(context.Background(), tt.reranker, res, cat, mem)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ApplyReranker() error = %v, wantErr %v", err, tt.wantErr)
			}
			if sent != tt.wantSent {
				t.Errorf("sent = %d, want %d", sent, tt.wantSent)
			}
			if tt.reranker.calls != tt.wantCalls {
				t.Errorf("reranker calls = %d, want %d", tt.reranker.calls, tt.wantCalls)
			}
			got := res.Items[0]
			if got.MatchedProductID != tt.wantProdID {
				t.Errorf("MatchedProductID = %d, want %d", got.MatchedProductID, tt.wantProdID)
			}
			if got.ProductStatus != tt.wantStatus {
				t.Errorf("ProductStatus = %q, want %q", got.ProductStatus, tt.wantStatus)
			}
			if got.ProductMatchSource != tt.wantSource {
				t.Errorf("ProductMatchSource = %q, want %q", got.ProductMatchSource, tt.wantSource)
			}
			if got.ConversionFactor != tt.wantConvFactor {
				t.Errorf("ConversionFactor = %v, want %v", got.ConversionFactor, tt.wantConvFactor)
			}
		})
	}
}
