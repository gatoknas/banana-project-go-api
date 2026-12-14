package receiptscanner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/models"
)

// RerankCandidate describes one catalog product option (1..5) shown to the LLM re-ranker.
type RerankCandidate struct {
	Index              int     `json:"index"`
	ProductID          int64   `json:"productId"`
	Name               string  `json:"name"`
	Description        string  `json:"description,omitempty"`
	UnitName           string  `json:"unitName,omitempty"`
	BoughtFromSupplier bool    `json:"boughtFromSupplier"`
	Score              float64 `json:"score"`
}

// RerankItemInput packages one uncertain receipt line and its top-5 catalog candidates.
type RerankItemInput struct {
	ItemIndex      int               `json:"-"`
	LineNo         int               `json:"lineNo"`
	RawDescription string            `json:"rawDescription"`
	Quantity       float64           `json:"quantity"`
	RawUnit        string            `json:"rawUnit,omitempty"`
	UnitCost       float64           `json:"unitCost"`
	Candidates     []RerankCandidate `json:"candidates"`
}

// RerankRequest batches all uncertain lines from one receipt into a single text-only LLM call.
type RerankRequest struct {
	SupplierName string            `json:"supplierName"`
	Items        []RerankItemInput `json:"items"`
}

// RerankDecision is one structured decision returned by the local LLM for a single receipt line.
type RerankDecision struct {
	LineNo     int     `json:"line_no"`
	Choice     string  `json:"choice"`
	Confidence float64 `json:"confidence"`
}

// Reranker resolves uncertain product matches against top-5 catalog candidates in one batched call.
type Reranker interface {
	Model() string
	Rerank(ctx context.Context, req RerankRequest) ([]RerankDecision, error)
}

// OllamaReranker reuses the local Ollama model (default qwen3-vl:4b-instruct) in text-only mode
// with strict JSON schema output so zero extra VRAM or model swapping is needed.
type OllamaReranker struct {
	baseURL    string
	model      string
	httpClient *http.Client
	logger     *zap.Logger
}

// NewOllamaReranker constructs an OllamaReranker pointing at the local Ollama server.
func NewOllamaReranker(baseURL, model string, httpClient *http.Client, logger *zap.Logger) *OllamaReranker {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOllamaURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultModelName
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &OllamaReranker{
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		httpClient: httpClient,
		logger:     logger,
	}
}

// Model returns the configured Ollama model tag used for text-only re-ranking.
func (r *OllamaReranker) Model() string {
	return r.model
}

// Rerank sends all uncertain lines in one batched text-only /api/chat call and returns strict JSON decisions.
func (r *OllamaReranker) Rerank(ctx context.Context, req RerankRequest) ([]RerankDecision, error) {
	if len(req.Items) == 0 {
		return make([]RerankDecision, 0), nil
	}

	reqBody := map[string]any{
		"model":  r.model,
		"stream": false,
		"format": buildRerankJSONSchema(),
		"options": map[string]any{
			"temperature":    0,
			"repeat_penalty": 1.05,
			"num_ctx":        4096,
			"num_predict":    512,
		},
		"messages": []map[string]any{
			{"role": "system", "content": buildRerankSystemPrompt()},
			{"role": "user", "content": formatRerankUserPrompt(req)},
		},
	}

	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal rerank request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/api/chat", bytes.NewReader(rawReq))
	if err != nil {
		return nil, fmt.Errorf("failed to build rerank request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := r.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("ollama rerank request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read ollama rerank response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama rerank HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var oResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error,omitempty"`
	}
	if err := json.Unmarshal(body, &oResp); err != nil {
		return nil, fmt.Errorf("failed to decode ollama rerank response: %w", err)
	}
	if oResp.Error != "" {
		return nil, fmt.Errorf("ollama rerank error: %s", oResp.Error)
	}

	var parsed struct {
		Decisions []RerankDecision `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(oResp.Message.Content), &parsed); err != nil {
		return nil, fmt.Errorf("reranker returned invalid JSON: %w", err)
	}

	r.logger.Info("uncertain receipt items re-ranked via local ollama",
		zap.String("model", r.model),
		zap.Int("items_sent", len(req.Items)),
		zap.Int("decisions", len(parsed.Decisions)),
		zap.Float64("wall_seconds", roundCurrency(time.Since(start).Seconds())),
	)
	return parsed.Decisions, nil
}

// ApplyReranker collects all uncertain lines (ProductStatus != matched) from res, invokes reranker
// in ONE batched call with enriched top-5 catalog candidates, and applies the returned decisions.
// Returns the number of uncertain lines evaluated.
func ApplyReranker(ctx context.Context, reranker Reranker, res *MatchResult, catalog CatalogSnapshot, mem MemoryData) (int, error) {
	if reranker == nil || res == nil || len(res.Items) == 0 {
		return 0, nil
	}

	prodByID := make(map[int64]models.Product, len(catalog.Products))
	for _, p := range catalog.Products {
		prodByID[p.ID] = p
	}
	unitByID := make(map[int64]string, len(catalog.UnitsOfMeasure))
	for _, u := range catalog.UnitsOfMeasure {
		label := strings.TrimSpace(u.Name)
		if u.Abbreviation != "" {
			label = fmt.Sprintf("%s (%s)", label, u.Abbreviation)
		}
		unitByID[u.ID] = label
	}

	supKey := ""
	supName := res.Receipt.SupplierName
	if res.Supplier.MatchedID > 0 {
		supKey = strconv.FormatInt(res.Supplier.MatchedID, 10)
		for _, s := range catalog.Suppliers {
			if s.ID == res.Supplier.MatchedID {
				supName = s.CompanyName
				break
			}
		}
	}
	var supHist map[string]SupplierProductStat
	if supKey != "" && mem.SupplierHistory != nil {
		supHist = mem.SupplierHistory[supKey]
	}

	batch := make([]RerankItemInput, 0, len(res.Items))
	itemByLineNo := make(map[int]RerankItemInput, len(res.Items))
	for i, it := range res.Items {
		if it.ProductStatus == MatchStatusMatched || len(it.Alternatives) == 0 {
			continue
		}
		if strings.TrimSpace(it.CleanDescription) == "" && strings.TrimSpace(it.RawDescription) == "" {
			continue
		}
		lineNo := i + 1
		limit := len(it.Alternatives)
		if limit > 5 {
			limit = 5
		}
		cands := make([]RerankCandidate, 0, limit)
		for k := 0; k < limit; k++ {
			alt := it.Alternatives[k]
			p := prodByID[alt.ProductID]
			boughtBefore := false
			if supHist != nil {
				if st, ok := supHist[strconv.FormatInt(alt.ProductID, 10)]; ok && st.Count > 0 {
					boughtBefore = true
				}
			}
			cands = append(cands, RerankCandidate{
				Index:              k + 1,
				ProductID:          alt.ProductID,
				Name:               alt.Name,
				Description:        strings.TrimSpace(deref(p.Description)),
				UnitName:           unitByID[p.UnitOfMeasureID],
				BoughtFromSupplier: boughtBefore,
				Score:              alt.Confidence,
			})
		}
		rawDesc := strings.TrimSpace(it.RawDescription)
		if rawDesc == "" {
			rawDesc = it.CleanDescription
		}
		inp := RerankItemInput{
			ItemIndex:      i,
			LineNo:         lineNo,
			RawDescription: rawDesc,
			Quantity:       it.Quantity,
			RawUnit:        it.RawUnit,
			UnitCost:       it.UnitCost,
			Candidates:     cands,
		}
		batch = append(batch, inp)
		itemByLineNo[lineNo] = inp
	}

	if len(batch) == 0 {
		return 0, nil
	}

	decisions, err := reranker.Rerank(ctx, RerankRequest{
		SupplierName: supName,
		Items:        batch,
	})
	if err != nil {
		return len(batch), err
	}

	for _, dec := range decisions {
		inp, ok := itemByLineNo[dec.LineNo]
		if !ok {
			continue
		}
		it := &res.Items[inp.ItemIndex]
		choiceStr := strings.ToUpper(strings.TrimSpace(dec.Choice))
		conf := math.Max(0, math.Min(1, dec.Confidence))

		if choiceStr == "" || choiceStr == "NONE" || conf < 0.50 {
			// If hybrid scoring already had solid evidence (>= 0.58), keep its suggestion for user review
			// rather than wiping it out on a cautious LLM "NONE".
			if it.MatchedProductID > 0 && it.ProductConfidence >= 0.58 {
				it.ProductStatus = MatchStatusSuggested
				continue
			}
			it.MatchedProductID = 0
			it.ProductStatus = MatchStatusCandidate
			it.ProductConfidence = roundCurrency(conf)
			it.ProductMatchSource = MatchSourceReranker
			it.ProductMatchReason = "IA re-ranker: sin coincidencia (candidato nuevo)"
			continue
		}

		choiceIdx, convErr := strconv.Atoi(choiceStr)
		if convErr != nil || choiceIdx < 1 || choiceIdx > len(inp.Candidates) {
			continue
		}
		chosen := inp.Candidates[choiceIdx-1]
		numCompat := numericTokensCompatible(NormalizeText(it.CleanDescription), NormalizeText(chosen.Name))

		it.MatchedProductID = chosen.ProductID
		it.ProductConfidence = roundCurrency(conf)
		it.ProductMatchSource = MatchSourceReranker
		it.ProductMatchReason = fmt.Sprintf("IA re-ranker (opción #%d)", choiceIdx)
		// Require both high LLM confidence AND corroborating prior signal (>= 0.30) to mark green "matched";
		// zero-prior semantic leaps stay "suggested" so false-confident matches remain near 0%.
		if conf >= 0.82 && chosen.Score >= 0.30 && numCompat {
			it.ProductStatus = MatchStatusMatched
		} else {
			it.ProductStatus = MatchStatusSuggested
		}

		// Re-resolve purchase unit & conversion factor for the newly selected product.
		unitID, unitName := matchUnitOfMeasure(it.RawUnit, it.CleanDescription, chosen.ProductID, catalog.Products, catalog.UnitsOfMeasure)
		it.MatchedUnitID = unitID
		it.MatchedUnitName = unitName
		if unitID > 0 && mem.ConversionFactors != nil {
			if factor, exists := mem.ConversionFactors[ConversionKey(chosen.ProductID, unitID)]; exists && factor > 0 {
				it.ConversionFactor = factor
				it.ConversionFromMem = true
			}
		}
	}

	return len(batch), nil
}

func buildRerankJSONSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"decisions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"line_no":    map[string]any{"type": "integer"},
						"choice":     map[string]any{"type": "string", "enum": []string{"1", "2", "3", "4", "5", "NONE"}},
						"confidence": map[string]any{"type": "number"},
					},
					"required": []string{"line_no", "choice", "confidence"},
				},
			},
		},
		"required": []string{"decisions"},
	}
}

func buildRerankSystemPrompt() string {
	return `You are a product catalog matcher for a Colombian fruit, grocery, and restaurant supply business (Ayurami).
For each uncertain receipt line, pick the single catalog candidate (1-5) that refers to the SAME commercial product, or return "NONE" if none of the candidates is the same product.

RULES:
1. Understand Colombian Spanish synonyms, regional names, and thermal-POS abbreviations (e.g. "palta" = "aguacate", "patata amarilla" = "papa criolla", "dulce de caña" = "panela", "dulce de guayaba" = "bocadillo veleño", "leche azucarada" = "leche condensada", "toalla de papel" = "servilleta", "limpiador pisos" = "limpión", "bolsa bio" = "bolsa biodegradable", "cer" = "cerveza", "ltn" = "lata").
2. Receipt lines often OMIT brand names or pack weights (e.g. "LECHE AZUCARADA LATA" matches "Leche condensada 4000g"). Only reject for a size/variant conflict when BOTH the receipt line and candidate explicitly state DIFFERENT numbers/sizes (e.g. "Vaso 5" vs "Vaso 7", "500g" vs "1000g").
3. Never match different product categories (e.g. paper towels/napkins are NOT plastic/biodegradable bags; produce is NOT cutlery). If no candidate in 1-5 is truly the same product, return choice "NONE" with confidence <= 0.40 so the user is asked before creating a new product.
4. Use supplier context, unit, and "bought_before=true" as supporting clues, never to force an unrelated match.
5. Output one decision per input line_no with confidence in [0.0, 1.0].`
}

func formatRerankUserPrompt(req RerankRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Supplier: %s\n\nUncertain receipt lines:\n", strings.TrimSpace(req.SupplierName))
	for _, it := range req.Items {
		fmt.Fprintf(&b, "\nLine #%d: %q | qty=%.2f | unit=%q | unit_cost=%.0f COP\nCandidates:\n",
			it.LineNo, it.RawDescription, it.Quantity, it.RawUnit, it.UnitCost)
		for _, c := range it.Candidates {
			descPart := ""
			if c.Description != "" && !strings.EqualFold(c.Description, c.Name) {
				descPart = fmt.Sprintf(" | desc=%q", c.Description)
			}
			unitPart := ""
			if c.UnitName != "" {
				unitPart = fmt.Sprintf(" | unit=%s", c.UnitName)
			}
			fmt.Fprintf(&b, "  [%d] %s%s%s | bought_before=%t\n",
				c.Index, c.Name, descPart, unitPart, c.BoughtFromSupplier)
		}
	}
	b.WriteString("\nReturn JSON matching the required schema.")
	return b.String()
}
