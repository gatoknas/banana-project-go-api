package receiptscanner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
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

func TestMemoryV1MigrationSupplierLearningAndBackfill(t *testing.T) {
	unitKg := int64(3)
	fixedDate := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name               string
		seedV1JSON         string
		submission         PurchaseMemoryInput
		backfillPurchases  []models.Purchase
		wantMigratedAlias  string
		wantMigratedProdID int64
		wantSupAliasKey    string
		wantSupAliasID     int64
		wantHistCount      int
		wantBackfilledCnt  int
	}{
		{
			name:       "Migrates v1 memory.json preserving aliases and records v2 supplier + history",
			seedV1JSON: `{"productAliases":{"bonanas":15},"conversionFactors":{"15:3":6}}`,
			submission: PurchaseMemoryInput{
				SupplierID:      8,
				RawSupplierName: "VERGREEN S.A.S.",
				RawSupplierNIT:  "901.246.091-5",
				PurchaseDate:    fixedDate,
				Items: []PurchaseSubmissionItem{
					{RawDescription: "BOLSA BANANAS", ProductID: 15, PurchaseUnitID: &unitKg, QuantityPurchased: 4, UnitCost: 3500, ConversionFactor: 1},
				},
			},
			backfillPurchases: []models.Purchase{
				{
					ID:           10,
					SupplierID:   8,
					PurchaseDate: fixedDate.Add(-48 * time.Hour),
					Details: []models.PurchaseDetail{
						{ProductID: 15, QuantityPurchased: 2},
						{ProductID: 14, QuantityPurchased: 5},
					},
				},
			},
			wantMigratedAlias:  "bonanas",
			wantMigratedProdID: 15,
			wantSupAliasKey:    "vergreen s a s",
			wantSupAliasID:     8,
			wantHistCount:      2, // 1 from submission + 1 from backfill
			wantBackfilledCnt:  2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "memory.json")
			if err := os.WriteFile(path, []byte(tt.seedV1JSON), 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}

			store, err := NewMemoryStore(path)
			if err != nil {
				t.Fatalf("NewMemoryStore() error = %v", err)
			}
			snap := store.Snapshot()
			if snap.SchemaVersion != MemorySchemaVersion {
				t.Errorf("SchemaVersion = %d, want %d", snap.SchemaVersion, MemorySchemaVersion)
			}
			if snap.ProductAliases[tt.wantMigratedAlias] != tt.wantMigratedProdID {
				t.Errorf("v1 alias lost after migration: %+v", snap.ProductAliases)
			}
			if !store.NeedsHistoryBackfill() {
				t.Errorf("expected NeedsHistoryBackfill() = true before backfill")
			}

			if err := store.RecordPurchaseSubmission(tt.submission); err != nil {
				t.Fatalf("RecordPurchaseSubmission() error = %v", err)
			}

			recCount, err := store.RecordBackfillPurchases(tt.backfillPurchases)
			if err != nil {
				t.Fatalf("RecordBackfillPurchases() error = %v", err)
			}
			if recCount != tt.wantBackfilledCnt {
				t.Errorf("backfill recorded = %d, want %d", recCount, tt.wantBackfilledCnt)
			}
			if store.NeedsHistoryBackfill() {
				t.Errorf("expected NeedsHistoryBackfill() = false after backfill")
			}
			// Second backfill call must be a no-op returning 0.
			if again, err := store.RecordBackfillPurchases(tt.backfillPurchases); err != nil || again != 0 {
				t.Errorf("second RecordBackfillPurchases() = (%d, %v), want (0, nil)", again, err)
			}

			reloaded, err := NewMemoryStore(path)
			if err != nil {
				t.Fatalf("reload NewMemoryStore() error = %v", err)
			}
			got := reloaded.Snapshot()
			if got.SupplierAliases[tt.wantSupAliasKey] != tt.wantSupAliasID {
				t.Errorf("SupplierAliases[%q] = %d, want %d", tt.wantSupAliasKey, got.SupplierAliases[tt.wantSupAliasKey], tt.wantSupAliasID)
			}
			if got.SupplierAliases[SupplierNITAliasKey("9012460915")] != tt.wantSupAliasID {
				t.Errorf("NIT supplier alias missing: %+v", got.SupplierAliases)
			}
			if got.SupplierProductAliases["8"]["bolsa bananas"] != 15 {
				t.Errorf("SupplierProductAliases missing: %+v", got.SupplierProductAliases)
			}
			if got.SupplierHistory["8"]["15"].Count != tt.wantHistCount {
				t.Errorf("SupplierHistory[8][15].Count = %d, want %d", got.SupplierHistory["8"]["15"].Count, tt.wantHistCount)
			}
		})
	}
}
