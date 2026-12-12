package receiptscanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryStoreLifecycle(t *testing.T) {
	unitKg := int64(3)

	tests := []struct {
		name           string
		seedContent    string
		items          []PurchaseSubmissionItem
		wantErrOnNew   bool
		wantAliasKey   string
		wantAliasID    int64
		wantConvKey    string
		wantConvFactor float64
	}{
		{
			name: "Fresh file records aliases and conversion factors and reloads",
			items: []PurchaseSubmissionItem{
				{RawDescription: "3 NARANJA VALENCIA", ProductID: 14, PurchaseUnitID: &unitKg, QuantityPurchased: 10, UnitCost: 2100, ConversionFactor: 6},
				{RawDescription: "ignored zero product", ProductID: 0},
			},
			wantAliasKey:   "naranja valencia",
			wantAliasID:    14,
			wantConvKey:    "14:3",
			wantConvFactor: 6,
		},
		{
			name:        "Corrupt JSON returns error on NewMemoryStore",
			seedContent: "{not-valid-json",
			wantErrOnNew: true,
		},
		{
			name:           "Existing valid JSON with null maps initializes safely",
			seedContent:    `{"productAliases":null,"conversionFactors":null}`,
			items:          []PurchaseSubmissionItem{{RawDescription: "Banano Uraba", ProductID: 15, PurchaseUnitID: &unitKg, ConversionFactor: 1}},
			wantAliasKey:   "banano uraba",
			wantAliasID:    15,
			wantConvKey:    "15:3",
			wantConvFactor: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sub", "memory.json")
			if tt.seedContent != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tt.seedContent), 0644); err != nil {
					t.Fatal(err)
				}
			}

			store, err := NewMemoryStore(path)
			if (err != nil) != tt.wantErrOnNew {
				t.Fatalf("NewMemoryStore() error = %v, wantErr %v", err, tt.wantErrOnNew)
			}
			if tt.wantErrOnNew {
				return
			}

			if store.Path() != path {
				t.Errorf("Path() = %q, want %q", store.Path(), path)
			}

			if err := store.RecordSubmission(tt.items); err != nil {
				t.Fatalf("RecordSubmission() error = %v", err)
			}
			// Second identical call should be a no-op returning nil.
			if err := store.RecordSubmission(tt.items); err != nil {
				t.Fatalf("second RecordSubmission() error = %v", err)
			}

			reloaded, err := NewMemoryStore(path)
			if err != nil {
				t.Fatalf("reload NewMemoryStore() error = %v", err)
			}
			snap := reloaded.Snapshot()
			if got := snap.ProductAliases[tt.wantAliasKey]; got != tt.wantAliasID {
				t.Errorf("ProductAliases[%q] = %d, want %d", tt.wantAliasKey, got, tt.wantAliasID)
			}
			if got := snap.ConversionFactors[tt.wantConvKey]; got != tt.wantConvFactor {
				t.Errorf("ConversionFactors[%q] = %v, want %v", tt.wantConvKey, got, tt.wantConvFactor)
			}
		})
	}
}
