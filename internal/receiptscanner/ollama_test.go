package receiptscanner

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 5) % 255), G: uint8((y * 7) % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("failed to encode test png: %v", err)
	}
	return buf.Bytes()
}

func TestPreprocessImage(t *testing.T) {
	imgBytes := makeTestPNG(t, 40, 20)

	tests := []struct {
		name         string
		input        []byte
		rotateDeg    int
		maxDim       int
		highContrast bool
		wantW        int
		wantH        int
		wantErr      bool
	}{
		{name: "No rotation, no downscale", input: imgBytes, rotateDeg: 0, maxDim: 100, wantW: 40, wantH: 20},
		{name: "Rotate 90 CW swaps dimensions", input: imgBytes, rotateDeg: 90, maxDim: 100, wantW: 20, wantH: 40},
		{name: "Rotate 180 preserves dimensions", input: imgBytes, rotateDeg: 180, maxDim: 100, wantW: 40, wantH: 20},
		{name: "Rotate 270 CW swaps dimensions and downscales", input: imgBytes, rotateDeg: 270, maxDim: 20, wantW: 10, wantH: 20},
		{name: "Downscale wide image with high contrast", input: imgBytes, rotateDeg: 0, maxDim: 20, highContrast: true, wantW: 20, wantH: 10},
		{name: "Corrupt image bytes returns error", input: []byte("not-an-image"), rotateDeg: 0, maxDim: 100, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, meta, err := PreprocessImage(tt.input, tt.rotateDeg, tt.maxDim, tt.highContrast)
			if (err != nil) != tt.wantErr {
				t.Fatalf("PreprocessImage() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			decoded, _, err := image.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("failed to decode output JPEG: %v", err)
			}
			if decoded.Bounds().Dx() != tt.wantW || decoded.Bounds().Dy() != tt.wantH {
				t.Errorf("got dimensions %dx%d, want %dx%d (meta=%s)", decoded.Bounds().Dx(), decoded.Bounds().Dy(), tt.wantW, tt.wantH, meta)
			}
			if tt.highContrast && !strings.Contains(meta, "+contrast") {
				t.Errorf("expected +contrast in meta, got %q", meta)
			}
		})
	}
}

func TestOllamaExtractorHealthAndExtract(t *testing.T) {
	validPNG := makeTestPNG(t, 24, 16)

	tests := []struct {
		name        string
		handler     http.HandlerFunc
		imgBytes    []byte
		wantVersion string
		wantTotal   float64
		wantErr     bool
	}{
		{
			name: "Healthy Ollama extracts receipt JSON successfully",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/version" {
					_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.40.21"})
					return
				}
				content, _ := json.Marshal(ExtractedReceipt{
					SupplierName:  "FRUTAS L. & C",
					SupplierTaxID: "15336927",
					PurchaseDate:  "2026-09-25",
					DeclaredTotal: 190000,
					Items:         []ExtractedItem{{RawDescription: "MANGO", Quantity: 1, UnitCost: 190000, LineTotal: 190000}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"message":           map[string]string{"content": string(content)},
					"prompt_eval_count": 500,
					"eval_count":        120,
				})
			},
			imgBytes:    validPNG,
			wantVersion: "0.40.21",
			wantTotal:   190000,
			wantErr:     false,
		},
		{
			name: "Ollama returns HTTP 500 error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "model not found", http.StatusInternalServerError)
			},
			imgBytes: validPNG,
			wantErr:  true,
		},
		{
			name: "Ollama returns error field inside JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/version" {
					_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.40.21"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "out of VRAM"})
			},
			imgBytes:    validPNG,
			wantVersion: "0.40.21",
			wantErr:     true,
		},
		{
			name: "Ollama returns malformed model content JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/version" {
					_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.40.21"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"message": map[string]string{"content": "{truncated"},
				})
			},
			imgBytes:    validPNG,
			wantVersion: "0.40.21",
			wantErr:     true,
		},
		{
			name:     "Invalid image bytes fails before calling Ollama",
			handler:  func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) },
			imgBytes: []byte("bad"),
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			ext := NewOllamaExtractor(srv.URL, "", srv.Client(), nil)
			if ext.Model() != DefaultModelName {
				t.Errorf("Model() = %q, want %q", ext.Model(), DefaultModelName)
			}

			if tt.wantVersion != "" {
				ver, err := ext.Health(context.Background())
				if err != nil || ver != tt.wantVersion {
					t.Errorf("Health() = (%q, %v), want (%q, nil)", ver, err, tt.wantVersion)
				}
			}

			got, meta, err := ext.Extract(context.Background(), tt.imgBytes, ExtractOptions{RotateDeg: 270})
			if (err != nil) != tt.wantErr {
				t.Fatalf("Extract() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if got.DeclaredTotal != tt.wantTotal {
					t.Errorf("DeclaredTotal = %.2f, want %.2f", got.DeclaredTotal, tt.wantTotal)
				}
				if meta.OutputTokens != 120 {
					t.Errorf("OutputTokens = %d, want 120", meta.OutputTokens)
				}
			}
		})
	}
}

func TestReceiptSchemaAndPromptIncludeLineNoAndItemCount(t *testing.T) {
	schema := buildReceiptJSONSchema()
	props, _ := schema["properties"].(map[string]any)
	itemsProp, _ := props["items"].(map[string]any)
	itemSchema, _ := itemsProp["items"].(map[string]any)
	itemProps, _ := itemSchema["properties"].(map[string]any)
	prompt := buildSystemPrompt(2026)

	tests := []struct {
		name  string
		check bool
	}{
		{name: "Top-level schema defines printed_item_count", check: props["printed_item_count"] != nil},
		{name: "Item schema defines line_no", check: itemProps["line_no"] != nil},
		{name: "System prompt instructs line_no", check: strings.Contains(prompt, "line_no")},
		{name: "System prompt instructs printed_item_count", check: strings.Contains(prompt, "printed_item_count")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.check {
				t.Errorf("assertion failed for %s", tt.name)
			}
		})
	}
}
