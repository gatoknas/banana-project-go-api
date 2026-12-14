package receiptscanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDatasetStoreCatalogRoundTrip(t *testing.T) {
	tests := []struct {
		name         string
		saveFirst    bool
		saveEmpty    bool
		overrideFile string
		corruptJSON  bool
		wantErr      bool
		wantProducts int
	}{
		{
			name:         "Saves and loads catalog snapshot from default path",
			saveFirst:    true,
			wantProducts: len(testCatalog().Products),
		},
		{
			name:         "Empty catalog normalizes nil slices on save and load",
			saveEmpty:    true,
			wantProducts: 0,
		},
		{
			name:         "Loads catalog from explicit override path",
			saveFirst:    true,
			overrideFile: "custom-catalog.json",
			wantProducts: len(testCatalog().Products),
		},
		{
			name:      "Missing catalog file returns error",
			saveFirst: false,
			wantErr:   true,
		},
		{
			name:        "Corrupted catalog JSON returns error",
			corruptJSON: true,
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			store, err := NewDatasetStore(root)
			if err != nil {
				t.Fatalf("NewDatasetStore() error = %v", err)
			}

			overridePath := ""
			if tt.overrideFile != "" {
				overridePath = filepath.Join(root, tt.overrideFile)
			}

			if tt.saveEmpty {
				if err := store.SaveCatalog(CatalogSnapshot{}); err != nil {
					t.Fatalf("SaveCatalog(empty) error = %v", err)
				}
				// Write minimal empty JSON object so LoadCatalog also exercises nil-slice defaults.
				if err := os.WriteFile(store.CatalogPath(), []byte(`{}`), 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			if tt.saveFirst {
				if err := store.SaveCatalog(testCatalog()); err != nil {
					t.Fatalf("SaveCatalog() error = %v", err)
				}
				if overridePath != "" {
					raw, err := os.ReadFile(store.CatalogPath())
					if err != nil {
						t.Fatalf("ReadFile() error = %v", err)
					}
					if err := os.WriteFile(overridePath, raw, 0o600); err != nil {
						t.Fatalf("WriteFile() error = %v", err)
					}
				}
			}

			if tt.corruptJSON {
				if err := os.WriteFile(store.CatalogPath(), []byte("{not-json"), 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			got, err := store.LoadCatalog(overridePath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadCatalog() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(got.Products) != tt.wantProducts {
				t.Errorf("len(Products) = %d, want %d", len(got.Products), tt.wantProducts)
			}
			if len(got.Purchases) != 0 {
				t.Errorf("reference catalog should omit purchases, got %d", len(got.Purchases))
			}
		})
	}
}

func TestDatasetStoreSaveAndLoadSamples(t *testing.T) {
	pngBytes := makeTestPNG(t, 8, 8)
	jpgBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	webpBytes := []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
	fixedTime := time.Date(2026, 12, 13, 20, 30, 0, 0, time.UTC)

	tests := []struct {
		name        string
		imgBytes    []byte
		saveTwice   bool
		zeroSavedAt bool
		addStrayDir bool
		corruptFile bool
		wantImgFile string
		wantCount   int
		wantErr     bool
	}{
		{
			name:        "Saves PNG sample with detected .png extension",
			imgBytes:    pngBytes,
			wantImgFile: "image.png",
			wantCount:   1,
		},
		{
			name:        "Saves JPEG sample with default .jpg extension",
			imgBytes:    jpgBytes,
			wantImgFile: "image.jpg",
			wantCount:   1,
		},
		{
			name:        "Saves WEBP sample with detected .webp extension",
			imgBytes:    webpBytes,
			wantImgFile: "image.webp",
			wantCount:   1,
		},
		{
			name:        "Duplicate timestamp+purchaseID gets unique suffix",
			imgBytes:    jpgBytes,
			saveTwice:   true,
			wantImgFile: "image.jpg",
			wantCount:   2,
		},
		{
			name:        "Zero SavedAt defaults timestamp and ignores stray dirs without sample.json",
			imgBytes:    jpgBytes,
			zeroSavedAt: true,
			addStrayDir: true,
			wantImgFile: "image.jpg",
			wantCount:   1,
		},
		{
			name:      "Empty samples directory returns empty slice without error",
			wantCount: 0,
		},
		{
			name:        "Corrupt sample.json returns parse error",
			corruptFile: true,
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, err := NewDatasetStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewDatasetStore() error = %v", err)
			}

			if tt.corruptFile {
				badDir := filepath.Join(store.SamplesDir(), "20261213_bad")
				if err := os.MkdirAll(badDir, 0o700); err != nil {
					t.Fatalf("MkdirAll() error = %v", err)
				}
				if err := os.WriteFile(filepath.Join(badDir, "sample.json"), []byte("{invalid"), 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			if tt.wantCount > 0 {
				savedAt := fixedTime
				if tt.zeroSavedAt {
					savedAt = time.Time{}
				}
				sample := DatasetSample{
					SavedAt:    savedAt,
					PurchaseID: 42,
					ExtractOpts: ExtractOptions{
						RotateDeg:    270,
						MaxEdgePx:    DefaultMaxEdgePx,
						HighContrast: true,
					},
					ExtractMeta: ExtractMeta{Model: DefaultModelName, WallSeconds: 4.2},
					RawExtraction: ExtractedReceipt{
						SupplierName:  "VERGREEN S.A.S.",
						DeclaredTotal: 14000,
						Items:         []ExtractedItem{{RawDescription: "Bananas", Quantity: 4, UnitCost: 3500, LineTotal: 14000}},
					},
					Confirmed: PurchaseSubmission{
						SupplierID:   8,
						PurchaseDate: "2026-12-13",
						Items:        []PurchaseSubmissionItem{{RawDescription: "Bananas", ProductID: 15, QuantityPurchased: 4, UnitCost: 3500, ConversionFactor: 1}},
					},
				}

				dir1, err := store.SaveSample(sample, tt.imgBytes)
				if err != nil {
					t.Fatalf("SaveSample(1) error = %v", err)
				}
				if !strings.Contains(filepath.Base(dir1), "purchase_42") {
					t.Errorf("sample dir = %q, want purchase_42 suffix", dir1)
				}

				if tt.saveTwice {
					dir2, err := store.SaveSample(sample, tt.imgBytes)
					if err != nil {
						t.Fatalf("SaveSample(2) error = %v", err)
					}
					if dir1 == dir2 {
						t.Errorf("expected distinct sample dirs on collision, both = %q", dir1)
					}
				}
				if tt.addStrayDir {
					strayDir := filepath.Join(store.SamplesDir(), "zzz_empty_dir")
					if err := os.MkdirAll(strayDir, 0o700); err != nil {
						t.Fatalf("MkdirAll(stray) error = %v", err)
					}
					if err := os.WriteFile(filepath.Join(store.SamplesDir(), "README.txt"), []byte("ignore"), 0o600); err != nil {
						t.Fatalf("WriteFile(stray) error = %v", err)
					}
					// Also rewrite sample.json without "id" field to verify folder-name fallback.
					if err := os.WriteFile(filepath.Join(dir1, "sample.json"), []byte(`{"purchaseId":42,"imageFile":"image.jpg"}`), 0o600); err != nil {
						t.Fatalf("WriteFile(no-id) error = %v", err)
					}
				}
			}

			loaded, err := store.LoadSamples()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadSamples() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(loaded) != tt.wantCount {
				t.Fatalf("len(loaded) = %d, want %d", len(loaded), tt.wantCount)
			}
			if tt.wantCount > 0 {
				if loaded[0].Sample.ImageFile != tt.wantImgFile {
					t.Errorf("ImageFile = %q, want %q", loaded[0].Sample.ImageFile, tt.wantImgFile)
				}
				if loaded[0].Sample.ID == "" {
					t.Errorf("expected non-empty sample ID")
				}
				if _, err := os.Stat(loaded[0].ImagePath); err != nil {
					t.Errorf("expected image file at %s, stat error = %v", loaded[0].ImagePath, err)
				}
			}
		})
	}
}

func TestNewDatasetStoreDefaultDir(t *testing.T) {
	tests := []struct {
		name       string
		inputDir   string
		wantSuffix string
		wantErr    bool
	}{
		{
			name:       "Empty dir resolves user config dataset directory",
			inputDir:   "",
			wantSuffix: filepath.Join("ayurami-receipt-scanner", "dataset"),
		},
		{
			name:       "Explicit dir is preserved verbatim",
			inputDir:   filepath.Join(t.TempDir(), "custom-ds"),
			wantSuffix: "custom-ds",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, err := NewDatasetStore(tt.inputDir)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewDatasetStore() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !strings.HasSuffix(store.Dir(), tt.wantSuffix) {
				t.Errorf("Dir() = %q, want suffix %q", store.Dir(), tt.wantSuffix)
			}
		})
	}
}
