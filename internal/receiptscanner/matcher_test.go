package receiptscanner

import (
	"strings"
	"testing"
	"time"

	"org.banana.project/api/internal/models"
)

func strPtr(s string) *string { return &s }

func testCatalog() CatalogSnapshot {
	return CatalogSnapshot{
		Suppliers: []models.Supplier{
			{ID: 2, TaxID: strPtr("15336927"), CompanyName: "Frutas L&C", Phone: strPtr("9999999999"), Description: strPtr("Mango por cajas")},
			{ID: 3, TaxID: strPtr("900.294.901-7"), CompanyName: "SERKA ARARY SAS", Phone: strPtr("6045400030 ext 206"), Description: strPtr("Desechables cuchara bolsa")},
			{ID: 8, TaxID: strPtr("901.246.091-5"), CompanyName: "vergreen sas", Phone: strPtr("3148945870"), Description: strPtr("banano")},
			{ID: 10, TaxID: strPtr("900.294.901"), CompanyName: "salsas y confites ARARY SAS", Phone: strPtr("5400030"), Description: strPtr("galleta corazon leche condensada mayonesa")},
			{ID: 11, CompanyName: "fruto sami", Phone: strPtr("3243308759"), Description: strPtr("pulpa")},
			{ID: 12, CompanyName: "la coste - frutos importados y nacionales", ContactName: strPtr("yudys arroyo"), Phone: strPtr("3104021162"), Description: strPtr("mango melon kiwi")},
		},
		Products: []models.Product{
			{ID: 14, Name: "Naranja", Description: strPtr("Naranja Valencia"), CategoryID: 2, UnitOfMeasureID: 1},
			{ID: 15, Name: "Banano", Description: strPtr("Banano"), CategoryID: 2, UnitOfMeasureID: 1},
		},
		UnitsOfMeasure: []models.UnitOfMeasure{
			{ID: 1, Name: "Unidad", Abbreviation: "und"},
			{ID: 2, Name: "Caja", Abbreviation: "cj"},
			{ID: 3, Name: "Kilo", Abbreviation: "kg"},
			{ID: 8, Name: "Paquete", Abbreviation: "paq"},
		},
		Purchases: []models.Purchase{
			{ID: 42, SupplierID: 8, PurchaseDate: time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC), InvoiceNumber: strPtr("0809"), TotalAmount: 14000},
			{ID: 43, SupplierID: 2, PurchaseDate: time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC), TotalAmount: 190000},
		},
	}
}

func TestMatchReceipt(t *testing.T) {
	cat := testCatalog()
	mem := MemoryData{
		ProductAliases:    map[string]int64{"nar valencia": 14},
		ConversionFactors: map[string]float64{"14:3": 6},
	}

	tests := []struct {
		name               string
		norm               NormalizedReceipt
		catalog            CatalogSnapshot
		wantSupID          int64
		wantSupStatus      string
		wantFirstProdID    int64
		wantFirstProdStat  string
		wantFirstUnitID    int64
		wantFirstConv      float64
		wantDuplicates     int
	}{
		{
			name: "Disambiguates shared ARARY SAS NIT using company name and item hints (Salsas y Confites)",
			norm: NormalizedReceipt{
				SupplierName:  "SALSAS Y CONFITES ARARY SAS",
				SupplierTaxID: "900.294.901-7",
				InvoiceNumber: "4FEP 149365",
				PurchaseDate:  "2026-09-25",
				Items: []NormalizedItem{
					{RawDescription: "LECHE CONDENSADA", CleanDescription: "LECHE CONDENSADA", Quantity: 1, RawUnit: "UND", UnitCost: 37990},
				},
			},
			catalog:           cat,
			wantSupID:         10,
			wantSupStatus:     MatchStatusMatched,
			wantFirstProdID:   0,
			wantFirstProdStat: MatchStatusCandidate,
			wantFirstUnitID:   1,
			wantFirstConv:     1,
			wantDuplicates:    0,
		},
		{
			name: "Matches supplier by contact_name (YUDYS ARROYO -> la coste)",
			norm: NormalizedReceipt{
				SupplierName:  "YUDYS ARROYO",
				SupplierPhone: "310 402 11 62",
				InvoiceNumber: "7712",
				PurchaseDate:  "2026-09-18",
			},
			catalog:       cat,
			wantSupID:     12,
			wantSupStatus: MatchStatusMatched,
		},
		{
			name: "Matches supplier by phone (FRUTO SAMI) and recalls alias & conversion factor from memory",
			norm: NormalizedReceipt{
				SupplierName:  "FRUTO SAMI",
				SupplierPhone: "3243308759-3106248136",
				Items: []NormalizedItem{
					{RawDescription: "NAR VALENCIA", CleanDescription: "NAR VALENCIA", Quantity: 10, RawUnit: "kg", UnitCost: 2100},
				},
			},
			catalog:           cat,
			wantSupID:         11,
			wantSupStatus:     MatchStatusMatched,
			wantFirstProdID:   14,
			wantFirstProdStat: MatchStatusMatched,
			wantFirstUnitID:   3,
			wantFirstConv:     6,
		},
		{
			name: "Matches Vergreen by NIT, fuzzy matches Bananas->Banano, infers bolsa->Paquete, and flags duplicate invoice",
			norm: NormalizedReceipt{
				SupplierName:  "VERGREEN S.A.S.",
				SupplierTaxID: "901246091-5",
				InvoiceNumber: "0809",
				PurchaseDate:  "2026-09-25",
				EffectiveTotal: 14000,
				Items: []NormalizedItem{
					{RawDescription: "bolsa Bananas", CleanDescription: "bolsa Bananas", Quantity: 4, RawUnit: "", UnitCost: 3500},
				},
			},
			catalog:           cat,
			wantSupID:         8,
			wantSupStatus:     MatchStatusMatched,
			wantFirstProdID:   15,
			wantFirstProdStat: MatchStatusMatched,
			wantFirstUnitID:   8,
			wantFirstConv:     1,
			wantDuplicates:    1,
		},
		{
			name: "Detects duplicate by supplier + date + total when invoice number is empty",
			norm: NormalizedReceipt{
				SupplierName:   "FRUTAS L. & C",
				SupplierTaxID:  "15336927",
				PurchaseDate:   "2026-09-25",
				EffectiveTotal: 190000,
			},
			catalog:        cat,
			wantSupID:      2,
			wantSupStatus:  MatchStatusMatched,
			wantDuplicates: 1,
		},
		{
			name: "Unknown supplier returns candidate status",
			norm: NormalizedReceipt{
				SupplierName:  "PROVEEDOR COMPLETAMENTE NUEVO XYZ",
				SupplierTaxID: "800111222-3",
			},
			catalog:       cat,
			wantSupID:     0,
			wantSupStatus: MatchStatusCandidate,
		},
		{
			name: "Empty catalog safely returns candidate without panic",
			norm: NormalizedReceipt{
				SupplierName: "Anyone",
				Items: []NormalizedItem{
					{RawDescription: "Mango", CleanDescription: "Mango", Quantity: 1, UnitCost: 5000},
				},
			},
			catalog:           CatalogSnapshot{},
			wantSupID:         0,
			wantSupStatus:     MatchStatusCandidate,
			wantFirstProdID:   0,
			wantFirstProdStat: MatchStatusCandidate,
			wantFirstUnitID:   0,
			wantFirstConv:     1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MatchReceipt(tt.norm, tt.catalog, mem)
			if got.Supplier.MatchedID != tt.wantSupID {
				t.Errorf("Supplier.MatchedID = %d, want %d (reason=%s, alts=%+v)", got.Supplier.MatchedID, tt.wantSupID, got.Supplier.Reason, got.Supplier.Alternatives)
			}
			if got.Supplier.Status != tt.wantSupStatus {
				t.Errorf("Supplier.Status = %q, want %q", got.Supplier.Status, tt.wantSupStatus)
			}
			if len(got.Duplicates) != tt.wantDuplicates {
				t.Errorf("len(Duplicates) = %d, want %d", len(got.Duplicates), tt.wantDuplicates)
			}
			if len(got.Items) > 0 {
				it := got.Items[0]
				if it.MatchedProductID != tt.wantFirstProdID {
					t.Errorf("Items[0].MatchedProductID = %d, want %d (conf=%.2f)", it.MatchedProductID, tt.wantFirstProdID, it.ProductConfidence)
				}
				if it.ProductStatus != tt.wantFirstProdStat {
					t.Errorf("Items[0].ProductStatus = %q, want %q (conf=%.2f)", it.ProductStatus, tt.wantFirstProdStat, it.ProductConfidence)
				}
				if it.MatchedUnitID != tt.wantFirstUnitID {
					t.Errorf("Items[0].MatchedUnitID = %d, want %d", it.MatchedUnitID, tt.wantFirstUnitID)
				}
				if it.ConversionFactor != tt.wantFirstConv {
					t.Errorf("Items[0].ConversionFactor = %v, want %v", it.ConversionFactor, tt.wantFirstConv)
				}
			}
		})
	}
}

func TestMatcherMemoryV2AndSynonyms(t *testing.T) {
	now := time.Now().UTC()
	extendedCatalog := CatalogSnapshot{
		Suppliers: []models.Supplier{
			{ID: 3, TaxID: strPtr("900.294.901-7"), CompanyName: "SERKA ARARY SAS", Phone: strPtr("6045400030")},
			{ID: 8, TaxID: strPtr("901.246.091-5"), CompanyName: "vergreen sas", Phone: strPtr("3148945870")},
			{ID: 10, TaxID: strPtr("900.294.901"), CompanyName: "salsas y confites ARARY SAS", Phone: strPtr("5400030")},
		},
		Products: []models.Product{
			{ID: 15, Name: "Banano", UnitOfMeasureID: 3},
			{ID: 21, Name: "Bolsa biodegradable T50", UnitOfMeasureID: 1},
			{ID: 44, Name: "Vaso 7 blanco", UnitOfMeasureID: 1},
			{ID: 45, Name: "Vaso 5 blanco", UnitOfMeasureID: 1},
			{ID: 70, Name: "Cerveza Poker lata", UnitOfMeasureID: 8},
			{ID: 71, Name: "Platano verde", UnitOfMeasureID: 3},
			{ID: 80, Name: "Salsa de tomate", UnitOfMeasureID: 1},
			{ID: 81, Name: "Salsa de soya", UnitOfMeasureID: 1},
		},
		UnitsOfMeasure: []models.UnitOfMeasure{
			{ID: 1, Name: "Unidad", Abbreviation: "und"},
			{ID: 3, Name: "Kilo", Abbreviation: "kg"},
			{ID: 8, Name: "Paquete", Abbreviation: "paq"},
		},
	}

	tests := []struct {
		name              string
		norm              NormalizedReceipt
		mem               MemoryData
		wantSupID         int64
		wantFirstProdID   int64
		wantFirstStatus   string
		wantReasonSubstr  string
	}{
		{
			name: "Learned supplier alias matches unrecognized OCR vendor name",
			norm: NormalizedReceipt{
				SupplierName: "BODEGA DON PEPITO",
				Items:        []NormalizedItem{{RawDescription: "Banano", CleanDescription: "Banano", Quantity: 1, UnitCost: 3000}},
			},
			mem: MemoryData{
				SupplierAliases: map[string]int64{"bodega don pepito": 8},
			},
			wantSupID:        8,
			wantFirstProdID:  15,
			wantFirstStatus:  MatchStatusMatched,
			wantReasonSubstr: "Product name",
		},
		{
			name: "Supplier-scoped product alias overrides conflicting global alias",
			norm: NormalizedReceipt{
				SupplierName:  "SERKA ARARY SAS",
				SupplierTaxID: "900.294.901-7",
				Items:         []NormalizedItem{{RawDescription: "PROMO ESPECIAL", CleanDescription: "PROMO ESPECIAL", Quantity: 1, UnitCost: 5000}},
			},
			mem: MemoryData{
				ProductAliases: map[string]int64{"promo especial": 15},
				SupplierProductAliases: map[string]map[string]int64{
					"3": {"promo especial": 21},
				},
			},
			wantSupID:        3,
			wantFirstProdID:  21,
			wantFirstStatus:  MatchStatusMatched,
			wantReasonSubstr: "supplier alias",
		},
		{
			name: "Fuzzy memory lookup resolves OCR typo variant against remembered alias",
			norm: NormalizedReceipt{
				SupplierName:  "SERKA ARARY SAS",
				SupplierTaxID: "900.294.901-7",
				Items:         []NormalizedItem{{RawDescription: "BOLSA BIO TSO SUSTENIBLE EMPAQUE", CleanDescription: "BOLSA BIO TSO SUSTENIBLE EMPAQUE", Quantity: 1, UnitCost: 15000}},
			},
			mem: MemoryData{
				ProductAliases: map[string]int64{"bolsa bio t50 sostenible empaque": 21},
			},
			wantSupID:        3,
			wantFirstProdID:  21,
			wantFirstStatus:  MatchStatusMatched,
			wantReasonSubstr: "Fuzzy local alias",
		},
		{
			name: "Numeric token guard prevents Vaso 5 fuzzy-aliasing to Vaso 7",
			norm: NormalizedReceipt{
				SupplierName:  "SERKA ARARY SAS",
				SupplierTaxID: "900.294.901-7",
				Items:         []NormalizedItem{{RawDescription: "VASO 5 BLANCO PAU 50", CleanDescription: "VASO 5 BLANCO PAU 50", Quantity: 1, UnitCost: 8000}},
			},
			mem: MemoryData{
				// Only Vaso 7 (ID 44) is memorized; Vaso 5 (ID 45) must NOT be hijacked by fuzzy alias!
				ProductAliases: map[string]int64{"vaso 7 blanco pau 50": 44},
			},
			wantSupID:        3,
			wantFirstProdID:  45,
			wantFirstStatus:  MatchStatusMatched,
			wantReasonSubstr: "Product name",
		},
		{
			name: "Colombian POS synonyms resolve BOLSA BIO TSO cold without memory",
			norm: NormalizedReceipt{
				SupplierName:  "SERKA ARARY SAS",
				SupplierTaxID: "900.294.901-7",
				Items:         []NormalizedItem{{RawDescription: "BOLSA BIO TSO SOSTENIBLE EMPAQUE", CleanDescription: "BOLSA BIO TSO SOSTENIBLE EMPAQUE", Quantity: 1, UnitCost: 15000}},
			},
			mem:             MemoryData{},
			wantSupID:       3,
			wantFirstProdID: 21,
			wantFirstStatus: MatchStatusMatched,
		},
		{
			name: "Colombian POS synonyms resolve LIC CER POKER LTN cold without memory",
			norm: NormalizedReceipt{
				SupplierName:  "SALSAS Y CONFITES ARARY SAS",
				SupplierTaxID: "900294901",
				Items:         []NormalizedItem{{RawDescription: "LIC CER POKER LTN IVA 18", CleanDescription: "LIC CER POKER LTN IVA 18", Quantity: 1, UnitCost: 12000}},
			},
			mem:             MemoryData{},
			wantSupID:       10,
			wantFirstProdID: 70,
			wantFirstStatus: MatchStatusMatched,
		},
		{
			name: "Abbreviations and token-prefix match PLAT VDE to Platano verde",
			norm: NormalizedReceipt{
				SupplierName:  "VERGREEN S.A.S.",
				SupplierTaxID: "901246091-5",
				Items:         []NormalizedItem{{RawDescription: "PLAT VDE", CleanDescription: "PLAT VDE", Quantity: 3, UnitCost: 2500}},
			},
			mem:             MemoryData{},
			wantSupID:       8,
			wantFirstProdID: 71,
			wantFirstStatus: MatchStatusMatched,
		},
		{
			name: "Supplier purchase history boost breaks tie in favor of frequently purchased product",
			norm: NormalizedReceipt{
				SupplierName:  "SALSAS Y CONFITES ARARY SAS",
				SupplierTaxID: "900294901",
				Items:         []NormalizedItem{{RawDescription: "SALSA ROJA", CleanDescription: "SALSA ROJA", Quantity: 2, UnitCost: 4000}},
			},
			mem: MemoryData{
				SupplierHistory: map[string]map[string]SupplierProductStat{
					"10": {
						"81": {Count: 8, LastSeen: now.Add(-24 * time.Hour)},
					},
				},
			},
			wantSupID:        10,
			wantFirstProdID:  81,
			wantFirstStatus:  MatchStatusSuggested,
			wantReasonSubstr: "supplier history",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MatchReceipt(tt.norm, extendedCatalog, tt.mem)
			if got.Supplier.MatchedID != tt.wantSupID {
				t.Errorf("Supplier.MatchedID = %d, want %d (reason=%s)", got.Supplier.MatchedID, tt.wantSupID, got.Supplier.Reason)
			}
			it := got.Items[0]
			if it.MatchedProductID != tt.wantFirstProdID {
				t.Errorf("MatchedProductID = %d, want %d (status=%s conf=%.2f reason=%s alts=%+v)",
					it.MatchedProductID, tt.wantFirstProdID, it.ProductStatus, it.ProductConfidence, it.ProductMatchReason, it.Alternatives)
			}
			if it.ProductStatus != tt.wantFirstStatus {
				t.Errorf("ProductStatus = %q, want %q (conf=%.2f reason=%s)", it.ProductStatus, tt.wantFirstStatus, it.ProductConfidence, it.ProductMatchReason)
			}
			if tt.wantReasonSubstr != "" && !strings.Contains(it.ProductMatchReason, tt.wantReasonSubstr) {
				t.Errorf("ProductMatchReason = %q, want substring %q", it.ProductMatchReason, tt.wantReasonSubstr)
			}
		})
	}
}
