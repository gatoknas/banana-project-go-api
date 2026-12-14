package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/receiptscanner"
)

type stubExtractor struct {
	res receiptscanner.ExtractedReceipt
	err error
}

func (s *stubExtractor) Extract(ctx context.Context, imgBytes []byte, opts receiptscanner.ExtractOptions) (receiptscanner.ExtractedReceipt, receiptscanner.ExtractMeta, error) {
	if s.err != nil {
		return receiptscanner.ExtractedReceipt{}, receiptscanner.ExtractMeta{}, s.err
	}
	return s.res, receiptscanner.ExtractMeta{Model: receiptscanner.DefaultModelName, WallSeconds: 2.0}, nil
}

func (s *stubExtractor) Health(ctx context.Context) (string, error) { return "0.40.22", nil }

func TestParseEvalConfig(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantSkip       bool
		wantMemoryMode string
		wantJSONOut    string
		wantErr        bool
	}{
		{
			name:           "Defaults",
			args:           nil,
			wantSkip:       false,
			wantMemoryMode: receiptscanner.EvalMemoryCold,
		},
		{
			name:           "Skip-extract online mode with JSON output, synonyms, embed model, and rerank",
			args:           []string{"-skip-extract", "-memory-mode", "online", "-synonyms", "syn.json", "-embed-model", "bge-m3", "-rerank", "-json", "report.json", "-verbose"},
			wantSkip:       true,
			wantMemoryMode: receiptscanner.EvalMemoryOnline,
			wantJSONOut:    "report.json",
		},
		{
			name:           "File memory mode with path succeeds",
			args:           []string{"-memory-mode", "file", "-memory", "mem.json"},
			wantMemoryMode: receiptscanner.EvalMemoryFile,
		},
		{
			name:    "File memory mode without path returns error",
			args:    []string{"-memory-mode", "file"},
			wantErr: true,
		},
		{
			name:    "Invalid memory mode returns error",
			args:    []string{"-memory-mode", "bogus"},
			wantErr: true,
		},
		{
			name:    "Unknown flag returns error",
			args:    []string{"-not-a-flag"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseEvalConfig(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseEvalConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if cfg.skipExtract != tt.wantSkip || cfg.memoryMode != tt.wantMemoryMode || cfg.jsonOut != tt.wantJSONOut {
				t.Errorf("parseEvalConfig() = %+v, want skip=%v memMode=%s jsonOut=%s", cfg, tt.wantSkip, tt.wantMemoryMode, tt.wantJSONOut)
			}
		})
	}
}

func TestRunEval(t *testing.T) {
	taxID := "901246091-5"
	phone := "3148545870"
	seedCatalog := receiptscanner.CatalogSnapshot{
		Suppliers: []models.Supplier{{ID: 8, CompanyName: "VERGREEN S.A.S.", TaxID: &taxID, Phone: &phone}},
		Products: []models.Product{
			{ID: 15, Name: "Banano", UnitOfMeasureID: 3},
			{ID: 16, Name: "Naranja", UnitOfMeasureID: 3},
		},
		UnitsOfMeasure: []models.UnitOfMeasure{{ID: 3, Name: "Kilogramo", Abbreviation: "kg"}},
	}

	sample := receiptscanner.DatasetSample{
		SavedAt:     time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC),
		PurchaseID:  55,
		ExtractOpts: receiptscanner.ExtractOptions{RotateDeg: 0, MaxEdgePx: receiptscanner.DefaultMaxEdgePx},
		ExtractMeta: receiptscanner.ExtractMeta{Model: receiptscanner.DefaultModelName, WallSeconds: 3.4},
		RawExtraction: receiptscanner.ExtractedReceipt{
			SupplierName:  "VERGREEN S.A.S.",
			SupplierTaxID: "901246091-5",
			PurchaseDate:  "2026-12-13",
			DeclaredTotal: 14000,
			Items:         []receiptscanner.ExtractedItem{{RawDescription: "Bananas", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000}},
		},
		Confirmed: receiptscanner.PurchaseSubmission{
			SupplierID:   8,
			PurchaseDate: "2026-12-13",
			Items:        []receiptscanner.PurchaseSubmissionItem{{RawDescription: "Bananas", ProductID: 15, QuantityPurchased: 4, UnitCost: 3500, ConversionFactor: 1}},
		},
	}

	tests := []struct {
		name           string
		seedSample     bool
		seedCatalog    bool
		skipExtract    bool
		memoryMode     string
		jsonToStdout   bool
		jsonToFile     bool
		wantErr        bool
		wantTop1       int
		wantStdoutPart string
	}{
		{
			name:    "Empty dataset returns error",
			wantErr: true,
		},
		{
			name:       "Missing catalog returns error",
			seedSample: true,
			wantErr:    true,
		},
		{
			name:           "Skip-extract writes console table and JSON file",
			seedSample:     true,
			seedCatalog:    true,
			skipExtract:    true,
			memoryMode:     receiptscanner.EvalMemoryCold,
			jsonToFile:     true,
			wantTop1:       1,
			wantStdoutPart: "Product Top-1 Accuracy",
		},
		{
			name:           "JSON stdout mode outputs valid JSON report",
			seedSample:     true,
			seedCatalog:    true,
			skipExtract:    true,
			memoryMode:     receiptscanner.EvalMemoryOnline,
			jsonToStdout:   true,
			wantTop1:       1,
			wantStdoutPart: `"productTop1Accuracy"`,
		},
		{
			name:           "Full mode uses injected extractor",
			seedSample:     true,
			seedCatalog:    true,
			skipExtract:    false,
			memoryMode:     receiptscanner.EvalMemoryCold,
			wantTop1:       1,
			wantStdoutPart: "Mode: full",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsDir := t.TempDir()
			ds, err := receiptscanner.NewDatasetStore(dsDir)
			if err != nil {
				t.Fatalf("NewDatasetStore() error = %v", err)
			}
			if tt.seedCatalog {
				if err := ds.SaveCatalog(seedCatalog); err != nil {
					t.Fatalf("SaveCatalog() error = %v", err)
				}
			}
			if tt.seedSample {
				if _, err := ds.SaveSample(sample, []byte{0xFF, 0xD8, 0xFF, 0xE0}); err != nil {
					t.Fatalf("SaveSample() error = %v", err)
				}
			}

			jsonOut := ""
			if tt.jsonToStdout {
				jsonOut = "-"
			} else if tt.jsonToFile {
				jsonOut = filepath.Join(t.TempDir(), "eval-report.json")
			}

			cfg := evalCLIOptions{
				datasetDir:  dsDir,
				skipExtract: tt.skipExtract,
				memoryMode:  tt.memoryMode,
				model:       receiptscanner.DefaultModelName,
				jsonOut:     jsonOut,
				verbose:     true,
			}

			var stdout bytes.Buffer
			ext := &stubExtractor{res: sample.RawExtraction}
			rep, err := runEval(context.Background(), cfg, ext, &stdout)
			if (err != nil) != tt.wantErr {
				t.Fatalf("runEval() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if rep.Summary.ProductTop1Correct != tt.wantTop1 {
				t.Errorf("ProductTop1Correct = %d, want %d", rep.Summary.ProductTop1Correct, tt.wantTop1)
			}
			if tt.wantStdoutPart != "" && !strings.Contains(stdout.String(), tt.wantStdoutPart) {
				t.Errorf("stdout missing %q:\n%s", tt.wantStdoutPart, stdout.String())
			}
			if tt.jsonToStdout {
				var parsed receiptscanner.EvalReport
				if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
					t.Errorf("stdout is not valid JSON: %v", err)
				}
			}
			if tt.jsonToFile {
				raw, err := os.ReadFile(jsonOut)
				if err != nil {
					t.Fatalf("ReadFile(jsonOut) error = %v", err)
				}
				var parsed receiptscanner.EvalReport
				if err := json.Unmarshal(raw, &parsed); err != nil {
					t.Errorf("json report file invalid: %v", err)
				}
			}
		})
	}
}
