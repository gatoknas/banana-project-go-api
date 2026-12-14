package receiptscanner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
)

const (
	DefaultOllamaURL = "http://127.0.0.1:11434"
	DefaultModelName = "qwen3-vl:4b-instruct"
	DefaultMaxEdgePx = 1600
)

// Extractor abstracts local VLM receipt extraction for clean unit testing.
type Extractor interface {
	Extract(ctx context.Context, imgBytes []byte, opts ExtractOptions) (ExtractedReceipt, ExtractMeta, error)
	Health(ctx context.Context) (string, error)
}

// OllamaExtractor sends preprocessed receipt images to a local Ollama vision model.
type OllamaExtractor struct {
	baseURL    string
	model      string
	httpClient *http.Client
	logger     *zap.Logger
	nowFunc    func() time.Time
}

// NewOllamaExtractor constructs a configured OllamaExtractor with sensible defaults.
func NewOllamaExtractor(baseURL, model string, httpClient *http.Client, logger *zap.Logger) *OllamaExtractor {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOllamaURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultModelName
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Minute}
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &OllamaExtractor{
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		httpClient: httpClient,
		logger:     logger,
		nowFunc:    time.Now,
	}
}

// Model returns the configured Ollama vision model name.
func (o *OllamaExtractor) Model() string {
	return o.model
}

// Health verifies local Ollama is reachable and returns its reported version.
func (o *OllamaExtractor) Health(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.baseURL+"/api/version", nil)
	if err != nil {
		return "", fmt.Errorf("failed to create ollama health request: %w", err)
	}
	resp, err := o.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama unreachable at %s: %w", o.baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama health returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("failed to decode ollama version: %w", err)
	}
	return payload.Version, nil
}

// Extract preprocesses imgBytes, calls local Ollama /api/chat with strict JSON Schema,
// and returns the parsed ExtractedReceipt plus latency/token telemetry.
func (o *OllamaExtractor) Extract(ctx context.Context, imgBytes []byte, opts ExtractOptions) (ExtractedReceipt, ExtractMeta, error) {
	maxEdge := opts.MaxEdgePx
	if maxEdge <= 0 {
		maxEdge = DefaultMaxEdgePx
	}

	prepared, imgMeta, err := PreprocessImage(imgBytes, opts.RotateDeg, maxEdge, opts.HighContrast)
	if err != nil {
		o.logger.Error("failed to preprocess receipt image", zap.Error(err))
		return ExtractedReceipt{}, ExtractMeta{}, err
	}

	b64 := base64.StdEncoding.EncodeToString(prepared)
	currentYear := o.nowFunc().Year()

	reqBody := map[string]any{
		"model":  o.model,
		"stream": false,
		"format": buildReceiptJSONSchema(),
		"options": map[string]any{
			"temperature":    0,
			"repeat_penalty": 1.15,
			"num_ctx":        8192,
			"num_predict":    1024,
		},
		"messages": []map[string]any{
			{"role": "system", "content": buildSystemPrompt(currentYear)},
			{
				"role":    "user",
				"content": "Extract all purchase receipt details into the required JSON schema.",
				"images":  []string{b64},
			},
		},
	}

	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("failed to marshal ollama request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/api/chat", bytes.NewReader(rawReq))
	if err != nil {
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("failed to build ollama request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := o.httpClient.Do(httpReq)
	if err != nil {
		o.logger.Error("ollama extraction request failed", zap.Error(err), zap.String("model", o.model))
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("ollama request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("failed to read ollama response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		o.logger.Error("ollama returned non-200 status", zap.Int("status", resp.StatusCode), zap.String("body", string(body)))
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var oResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		PromptEvalCount int    `json:"prompt_eval_count"`
		EvalCount       int    `json:"eval_count"`
		Error           string `json:"error,omitempty"`
	}
	if err := json.Unmarshal(body, &oResp); err != nil {
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("failed to decode ollama response: %w", err)
	}
	if oResp.Error != "" {
		return ExtractedReceipt{}, ExtractMeta{}, fmt.Errorf("ollama error: %s", oResp.Error)
	}

	meta := ExtractMeta{
		Model:        o.model,
		ImageMeta:    imgMeta,
		WallSeconds:  roundCurrency(time.Since(start).Seconds()),
		PromptTokens: oResp.PromptEvalCount,
		OutputTokens: oResp.EvalCount,
	}

	var extracted ExtractedReceipt
	if err := json.Unmarshal([]byte(oResp.Message.Content), &extracted); err != nil {
		o.logger.Error("failed to parse extracted receipt JSON", zap.Error(err), zap.String("content", oResp.Message.Content))
		return ExtractedReceipt{}, meta, fmt.Errorf("model returned invalid JSON: %w", err)
	}

	o.logger.Info("receipt extracted via local ollama",
		zap.String("model", o.model),
		zap.Float64("wall_seconds", meta.WallSeconds),
		zap.Int("items_count", len(extracted.Items)),
		zap.Float64("declared_total", extracted.DeclaredTotal),
	)
	return extracted, meta, nil
}

// PreprocessImage decodes JPEG/PNG bytes, applies clockwise rotation, downscales to maxDim,
// and optionally boosts grayscale contrast for faint handwritten carbon-copy receipts.
func PreprocessImage(imgBytes []byte, rotateDeg int, maxDim int, highContrast bool) ([]byte, string, error) {
	img, format, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return nil, "", fmt.Errorf("failed to decode receipt image: %w", err)
	}
	orig := img.Bounds()
	img = rotateImage(img, rotateDeg)
	img = resizeBilinear(img, maxDim)
	if highContrast {
		img = enhanceHandwritingContrast(img)
	}
	rb := img.Bounds()

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, "", fmt.Errorf("failed to encode preprocessed JPEG: %w", err)
	}
	contrastTag := ""
	if highContrast {
		contrastTag = " +contrast"
	}
	meta := fmt.Sprintf("%s %dx%d -> JPEG %dx%d (%d KB%s)", format, orig.Dx(), orig.Dy(), rb.Dx(), rb.Dy(), buf.Len()/1024, contrastTag)
	return buf.Bytes(), meta, nil
}

func buildReceiptJSONSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"supplier_name":      map[string]any{"type": "string"},
			"supplier_tax_id":    map[string]any{"type": "string"},
			"supplier_phone":     map[string]any{"type": "string"},
			"purchase_date":      map[string]any{"type": "string"},
			"invoice_number":     map[string]any{"type": "string"},
			"declared_total":     map[string]any{"type": "number"},
			"tax_amount":         map[string]any{"type": "number"},
			"tax_included":       map[string]any{"type": "boolean"},
			"printed_item_count": map[string]any{"type": "integer"},
			"items": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"line_no":         map[string]any{"type": "integer"},
						"raw_description": map[string]any{"type": "string"},
						"quantity":        map[string]any{"type": "number"},
						"raw_unit":        map[string]any{"type": "string"},
						"unit_cost":       map[string]any{"type": "number"},
						"line_total":      map[string]any{"type": "number"},
						"tax_rate":        map[string]any{"type": "number"},
						"tax_amount":      map[string]any{"type": "number"},
					},
					"required": []string{"line_no", "raw_description", "quantity", "raw_unit", "unit_cost", "line_total", "tax_rate", "tax_amount"},
				},
			},
			"notes": map[string]any{"type": "string"},
		},
		"required": []string{"supplier_name", "supplier_tax_id", "supplier_phone", "purchase_date", "invoice_number", "declared_total", "tax_amount", "tax_included", "printed_item_count", "items", "notes"},
	}
}

func buildSystemPrompt(currentYear int) string {
	return fmt.Sprintf(`You are a precision OCR extractor for Colombian commercial purchase receipts, thermal POS invoices, and handwritten wholesale remisiones (current year: %d).

CRITICAL RULES:
1. Colombian Peso (COP) numbers: Dots or commas may be thousands separators (e.g. "$90,130" = 90130, "$ 2.100" = 2100). Strip trailing "*" or "+" tax marks. Output plain JSON numbers.
2. Supplier info: Read the vendor name at the top of the receipt (never use address or "CLIENTE POS"). Capture the vendor NIT/CC only (never copy client NIT 222222222 or an email into supplier_tax_id).
3. Invoice number: Capture the "FACTURA ELECTRONICA DE VENTA" code, "REMISION" number, or "No." printed at the top. If no invoice/remision number is visible, return "". NEVER copy the DIAN "AUTORIZACION NUMERACION" resolution number at the bottom.
4. Date: Normalize to YYYY-MM-DD (Colombian receipts typically use DD/MM/YYYY or DD/MM/YY). If illegible, return "".
5. Line items and item count:
   - Number each item sequentially with "line_no" starting at 1 (1, 2, 3...) in the exact top-to-bottom order printed on the receipt.
   - Capture "printed_item_count": the printed total number of items/lines (e.g. "TOTAL ITEMS", "NRO. ARTICULOS", "CANT. ITEMS"); return 0 if not printed on the receipt.
   - On 2-line POS receipts, line 1 is the item description (a leading item index like "1", "2", "3" is NOT the quantity) and line 2 holds U.M. (unit), Cant. (quantity), V/r Uni. (unit_cost), and Total (line_total).
   - Never invent products or prices if illegible. Return 0 for unreadable numeric fields.
6. Colombian IVA tax:
   - Extract total IVA printed on the receipt (e.g. "IVA", "TOTAL IVA", or sum of "IVA 19%%" + "IVA 5%%") into "tax_amount" (0 if no IVA / exempt remision).
   - Set "tax_included" to true if the item line totals already sum to "declared_total" (typical Colombian retail POS), or false if IVA is added on top of the line subtotals.
   - Populate per-item "tax_rate" (0, 5, or 19) and "tax_amount" only when clearly shown per line; otherwise return 0.
7. Notes: Keep "notes" empty "" unless something is illegible, in which case write AT MOST 10 words. Never repeat text.`, currentYear)
}

func rotateImage(src image.Image, deg int) image.Image {
	deg = ((deg % 360) + 360) % 360
	if deg == 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch deg {
	case 90:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 180:
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, h-1-y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 270:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	default:
		return src
	}
}

func resizeBilinear(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if maxDim <= 0 || (w <= maxDim && h <= maxDim) {
		return src
	}
	var newW, newH int
	if w >= h {
		newW = maxDim
		newH = int(math.Round(float64(h) * float64(maxDim) / float64(w)))
	} else {
		newH = maxDim
		newW = int(math.Round(float64(w) * float64(maxDim) / float64(h)))
	}
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	xRatio := float64(w-1) / float64(newW)
	yRatio := float64(h-1) / float64(newH)
	for y := 0; y < newH; y++ {
		sy := float64(y) * yRatio
		y0 := int(sy)
		y1 := minInt(y0+1, h-1)
		wy := sy - float64(y0)
		for x := 0; x < newW; x++ {
			sx := float64(x) * xRatio
			x0 := int(sx)
			x1 := minInt(x0+1, w-1)
			wx := sx - float64(x0)

			r00, g00, b00, _ := src.At(b.Min.X+x0, b.Min.Y+y0).RGBA()
			r10, g10, b10, _ := src.At(b.Min.X+x1, b.Min.Y+y0).RGBA()
			r01, g01, b01, _ := src.At(b.Min.X+x0, b.Min.Y+y1).RGBA()
			r11, g11, b11, _ := src.At(b.Min.X+x1, b.Min.Y+y1).RGBA()

			interp := func(c00, c10, c01, c11 uint32) uint8 {
				top := float64(c00)*(1-wx) + float64(c10)*wx
				bot := float64(c01)*(1-wx) + float64(c11)*wx
				return uint8((top*(1-wy) + bot*wy) / 257.0)
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: interp(r00, r10, r01, r11),
				G: interp(g00, g10, g01, g11),
				B: interp(b00, b10, b01, b11),
				A: 255,
			})
		}
	}
	return dst
}

// enhanceHandwritingContrast converts an image to grayscale and stretches luminance contrast
// (favoring the blue/red ink channel separation) to make faint carbon-copy writing legible.
func enhanceHandwritingContrast(src image.Image) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	gray := make([]uint8, w*h)
	var minL, maxL uint8 = 255, 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// Emphasize red+green drop so blue ballpoint/carbon ink appears darker against white paper.
			lum := (0.45*float64(r) + 0.45*float64(g) + 0.10*float64(bl)) / 257.0
			v := uint8(math.Max(0, math.Min(255, lum)))
			gray[y*w+x] = v
			if v < minL {
				minL = v
			}
			if v > maxL {
				maxL = v
			}
		}
	}

	dst := image.NewGray(image.Rect(0, 0, w, h))
	span := float64(maxL - minL)
	if span < 1 {
		span = 1
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			norm := (float64(gray[y*w+x]) - float64(minL)) / span
			// Mild S-curve contrast boost to darken ink strokes while keeping paper bright.
			boosted := math.Pow(norm, 1.35) * 255.0
			dst.SetGray(x, y, color.Gray{Y: uint8(math.Max(0, math.Min(255, boosted)))})
		}
	}
	return dst
}
