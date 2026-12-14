package receiptscanner

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvaluateDataset(t *testing.T) {
	cat := testCatalog()
	fixedNow := time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC)

	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "receipt.png")
	if err := os.WriteFile(imgPath, makeTestPNG(t, 12, 12), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	makeSample := func(id string, raw ExtractedReceipt, confirmed PurchaseSubmission, imagePath string) LoadedSample {
		return LoadedSample{
			Sample: DatasetSample{
				ID:            id,
				SavedAt:       fixedNow,
				PurchaseID:    100,
				ImageFile:     filepath.Base(imagePath),
				ExtractOpts:   ExtractOptions{RotateDeg: 0, MaxEdgePx: DefaultMaxEdgePx},
				ExtractMeta:   ExtractMeta{Model: DefaultModelName, WallSeconds: 4.5},
				RawExtraction: raw,
				Confirmed:     confirmed,
			},
			Dir:       tmpDir,
			ImagePath: imagePath,
		}
	}

	// Sample 1: clean match (Banano -> 15, Naranja -> 14, VERGREEN -> 8).
	cleanRaw := ExtractedReceipt{
		SupplierName:  "VERGREEN S.A.S.",
		SupplierTaxID: "901246091-5",
		PurchaseDate:  "2026-12-13",
		DeclaredTotal: 26000,
		Items: []ExtractedItem{
			{RawDescription: "Banano", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000},
			{RawDescription: "Naranja", Quantity: 6, RawUnit: "kg", UnitCost: 2000, LineTotal: 12000},
		},
	}
	cleanConfirmed := PurchaseSubmission{
		SupplierID:   8,
		PurchaseDate: "2026-12-13",
		Items: []PurchaseSubmissionItem{
			{RawDescription: "Banano", ProductID: 15, QuantityPurchased: 4, UnitCost: 3500, ConversionFactor: 1},
			{RawDescription: "Naranja", ProductID: 14, QuantityPurchased: 6, UnitCost: 2000, ConversionFactor: 1},
		},
	}

	// Sample 2: cryptic SKU alias "REF XYZ 9988" -> product 15 (cold misses; online learns after sample 2 -> hits sample 3).
	aliasRaw := ExtractedReceipt{
		SupplierName:  "VERGREEN S.A.S.",
		SupplierTaxID: "901246091-5",
		PurchaseDate:  "2026-12-13",
		DeclaredTotal: 10000,
		Items: []ExtractedItem{
			{RawDescription: "REF XYZ 9988", Quantity: 2, RawUnit: "kg", UnitCost: 5000, LineTotal: 10000},
		},
	}
	aliasConfirmed := PurchaseSubmission{
		SupplierID:   8,
		PurchaseDate: "2026-12-13",
		Items: []PurchaseSubmissionItem{
			{RawDescription: "REF XYZ 9988", ProductID: 15, QuantityPurchased: 2, UnitCost: 5000, ConversionFactor: 1},
		},
	}

	// Sample 3: false-confident match (OCR says "Naranja" -> matched confidently to 16, but truth is 15) + missing line.
	falseConfRaw := ExtractedReceipt{
		SupplierName:  "DESCONOCIDO XYZ",
		PurchaseDate:  "2026-12-13",
		DeclaredTotal: 12000,
		Items: []ExtractedItem{
			{RawDescription: "Naranja", Quantity: 2, RawUnit: "kg", UnitCost: 6000, LineTotal: 12000},
		},
	}
	falseConfConfirmed := PurchaseSubmission{
		SupplierID:   8,
		PurchaseDate: "2026-12-13",
		Items: []PurchaseSubmissionItem{
			{RawDescription: "Naranja", ProductID: 15, QuantityPurchased: 2, UnitCost: 6000, ConversionFactor: 1},
			{RawDescription: "Leche entera", ProductID: 17, QuantityPurchased: 1, UnitCost: 4000, ConversionFactor: 1},
		},
	}

	tests := []struct {
		name              string
		samples           []LoadedSample
		cfg               EvalConfig
		extractor         Extractor
		wantFailed        int
		wantTop1Correct   int
		wantItemsTotal    int
		wantFalseConf     int
		wantSupCorrect    int
		wantLineExact     int
		wantAvgLineDelta  float64
		wantErrInSample0  bool
	}{
		{
			name:    "Skip-extract cold mode scores exact hits cleanly",
			samples: []LoadedSample{makeSample("s1", cleanRaw, cleanConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: true,
				MemoryMode:  EvalMemoryCold,
				ModelName:   DefaultModelName,
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantTop1Correct: 2,
			wantItemsTotal:  2,
			wantSupCorrect:  1,
			wantLineExact:   1,
		},
		{
			name:    "Skip-extract cold mode with semantic embedder and reranker",
			samples: []LoadedSample{makeSample("s1_emb", cleanRaw, cleanConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: true,
				MemoryMode:  EvalMemoryCold,
				ModelName:   DefaultModelName,
				Embedder:    &mockEmbedder{model: "bge-m3"},
				Reranker:    &mockReranker{model: DefaultModelName},
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantTop1Correct: 2,
			wantItemsTotal:  2,
			wantSupCorrect:  1,
			wantLineExact:   1,
		},
		{
			name: "Online memory mode learns cryptic alias between receipts",
			samples: []LoadedSample{
				makeSample("s_alias_1", aliasRaw, aliasConfirmed, imgPath),
				makeSample("s_alias_2", aliasRaw, aliasConfirmed, imgPath),
			},
			cfg: EvalConfig{
				SkipExtract: true,
				MemoryMode:  EvalMemoryOnline,
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantTop1Correct: 1, // First receipt misses cold, second hits via online learning.
			wantItemsTotal:  2,
			wantSupCorrect:  2,
			wantLineExact:   2,
		},
		{
			name:    "File memory mode uses provided aliases without cold penalty",
			samples: []LoadedSample{makeSample("s_alias_file", aliasRaw, aliasConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: true,
				MemoryMode:  EvalMemoryFile,
				InitialMem:  MemoryData{ProductAliases: map[string]int64{"ref xyz 9988": 15}},
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantTop1Correct: 1,
			wantItemsTotal:  1,
			wantSupCorrect:  1,
			wantLineExact:   1,
		},
		{
			name:    "False-confident match and missing line are accurately penalized",
			samples: []LoadedSample{makeSample("s_false_conf", falseConfRaw, falseConfConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: true,
				MemoryMode:  EvalMemoryCold,
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantTop1Correct:  0,
			wantItemsTotal:   2,
			wantFalseConf:    1,
			wantSupCorrect:   0,
			wantLineExact:    0,
			wantAvgLineDelta: 1.0,
		},
		{
			name:    "Full extraction mode invokes extractor and aligns slightly varied OCR spelling",
			samples: []LoadedSample{makeSample("s_full_ok", ExtractedReceipt{}, cleanConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: false,
				MemoryMode:  EvalMemoryCold,
				NowFunc:     func() time.Time { return fixedNow },
			},
			extractor: &mockExtractor{
				extractRes: ExtractedReceipt{
					SupplierName:  "VERGREEN S.A.S.",
					SupplierTaxID: "901246091-5",
					PurchaseDate:  "2026-12-13",
					DeclaredTotal: 26000,
					Items: []ExtractedItem{
						{RawDescription: "Bananas", Quantity: 4, RawUnit: "kg", UnitCost: 3500, LineTotal: 14000},
						{RawDescription: "Naranjas", Quantity: 6, RawUnit: "kg", UnitCost: 2000, LineTotal: 12000},
					},
				},
			},
			wantTop1Correct: 2,
			wantItemsTotal:  2,
			wantSupCorrect:  1,
			wantLineExact:   1,
		},
		{
			name:    "Full extraction mode records sample error when extractor fails",
			samples: []LoadedSample{makeSample("s_full_err", cleanRaw, cleanConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: false,
				MemoryMode:  EvalMemoryCold,
				NowFunc:     func() time.Time { return fixedNow },
			},
			extractor:        &mockExtractor{extractErr: errors.New("ollama timeout")},
			wantFailed:       1,
			wantErrInSample0: true,
		},
		{
			name:    "Full extraction mode records sample error when image file is missing",
			samples: []LoadedSample{makeSample("s_no_img", cleanRaw, cleanConfirmed, filepath.Join(tmpDir, "missing.jpg"))},
			cfg: EvalConfig{
				SkipExtract: false,
				MemoryMode:  EvalMemoryCold,
				NowFunc:     func() time.Time { return fixedNow },
			},
			extractor:        &mockExtractor{extractRes: cleanRaw},
			wantFailed:       1,
			wantErrInSample0: true,
		},
		{
			name:    "Full extraction mode records sample error when extractor is nil",
			samples: []LoadedSample{makeSample("s_nil_ext", cleanRaw, cleanConfirmed, imgPath)},
			cfg: EvalConfig{
				SkipExtract: false,
				MemoryMode:  EvalMemoryCold,
				NowFunc:     func() time.Time { return fixedNow },
			},
			wantFailed:       1,
			wantErrInSample0: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := EvaluateDataset(context.Background(), tt.samples, cat, tt.extractor, tt.cfg)
			if rep.SamplesFailed != tt.wantFailed {
				t.Errorf("SamplesFailed = %d, want %d", rep.SamplesFailed, tt.wantFailed)
			}
			if rep.Summary.ProductItemsTotal != tt.wantItemsTotal {
				t.Errorf("ProductItemsTotal = %d, want %d", rep.Summary.ProductItemsTotal, tt.wantItemsTotal)
			}
			if rep.Summary.ProductTop1Correct != tt.wantTop1Correct {
				t.Errorf("ProductTop1Correct = %d, want %d", rep.Summary.ProductTop1Correct, tt.wantTop1Correct)
			}
			if rep.Summary.FalseConfidentCount != tt.wantFalseConf {
				t.Errorf("FalseConfidentCount = %d, want %d", rep.Summary.FalseConfidentCount, tt.wantFalseConf)
			}
			if rep.Summary.SupplierCorrect != tt.wantSupCorrect {
				t.Errorf("SupplierCorrect = %d, want %d", rep.Summary.SupplierCorrect, tt.wantSupCorrect)
			}
			if rep.Summary.LineCountExact != tt.wantLineExact {
				t.Errorf("LineCountExact = %d, want %d", rep.Summary.LineCountExact, tt.wantLineExact)
			}
			if math.Abs(rep.Summary.AvgLineCountDelta-tt.wantAvgLineDelta) > 0.01 {
				t.Errorf("AvgLineCountDelta = %.2f, want %.2f", rep.Summary.AvgLineCountDelta, tt.wantAvgLineDelta)
			}
			if tt.wantErrInSample0 && (len(rep.Samples) == 0 || rep.Samples[0].Error == "") {
				t.Errorf("expected error recorded on sample 0, got %+v", rep.Samples)
			}

			// Smoke-check table formatting (both compact and verbose).
			tbl := FormatEvalTable(rep, true)
			if !strings.Contains(tbl, "Product Top-1 Accuracy") || !strings.Contains(tbl, "Latency p50 / p95") {
				t.Errorf("FormatEvalTable missing expected headers:\n%s", tbl)
			}
		})
	}
}

func TestComputePercentile(t *testing.T) {
	tests := []struct {
		name   string
		values []float64
		p      float64
		want   float64
	}{
		{name: "Empty returns 0", values: nil, p: 50, want: 0},
		{name: "Single element", values: []float64{3.2}, p: 95, want: 3.2},
		{name: "p50 of odd slice", values: []float64{5, 1, 3}, p: 50, want: 3},
		{name: "p50 of even slice interpolates", values: []float64{4, 1, 2, 3}, p: 50, want: 2.5},
		{name: "p95 interpolates near max", values: []float64{1, 2, 3, 4, 5}, p: 95, want: 4.8},
		{name: "p0 returns min", values: []float64{5, 2, 9}, p: 0, want: 2},
		{name: "p100 returns max", values: []float64{5, 2, 9}, p: 100, want: 9},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computePercentile(tt.values, tt.p)
			if math.Abs(got-tt.want) > 1e-6 {
				t.Errorf("computePercentile(%v, %.1f) = %.4f, want %.4f", tt.values, tt.p, got, tt.want)
			}
		})
	}
}
