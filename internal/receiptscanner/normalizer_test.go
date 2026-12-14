package receiptscanner

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestNormalizeAndValidate(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name                   string
		raw                    ExtractedReceipt
		wantTaxID              string
		wantInvoice            string
		wantDate               string
		wantEffectiveTotal     float64
		wantInferredFromLines  bool
		wantRequiresManual     bool
		wantMathOK             bool
		wantFirstUnitCost      float64
		wantFirstCleanDesc     string
	}{
		{
			name: "Clean Colombian thermal receipt reconciles",
			raw: ExtractedReceipt{
				SupplierName:  "  SALSAS Y CONFITES ARARY SAS ",
				SupplierTaxID: "900.294.901-7",
				SupplierPhone: "5400030",
				PurchaseDate:  "25/09/2026",
				InvoiceNumber: "4FEP 149365",
				DeclaredTotal: 90130,
				Items: []ExtractedItem{
					{RawDescription: "3 LECHE CONDENSADA BL 4000G", Quantity: 1, RawUnit: "UND", UnitCost: 37990, LineTotal: 37990},
					{RawDescription: "4 MAYOMUSTARD BOLSA", Quantity: 1, RawUnit: "UND", UnitCost: 52140, LineTotal: 52140},
				},
			},
			wantTaxID:          "900.294.901-7",
			wantInvoice:        "4FEP 149365",
			wantDate:           "2026-09-25",
			wantEffectiveTotal: 90130,
			wantRequiresManual: false,
			wantMathOK:         true,
			wantFirstUnitCost:  37990,
			wantFirstCleanDesc: "LECHE CONDENSADA BL 4000G",
		},
		{
			name: "Filters DIAN resolution number and dummy POS client NIT and infers unit cost from line total",
			raw: ExtractedReceipt{
				SupplierName:  "VERGREEN S.A.S.",
				SupplierTaxID: "222222222",
				PurchaseDate:  "18/09/26",
				InvoiceNumber: "18764106092268",
				DeclaredTotal: 0,
				Items: []ExtractedItem{
					{RawDescription: "bolsa Bananas", Quantity: 3, RawUnit: "bolsa", UnitCost: 0, LineTotal: 10000},
				},
			},
			wantTaxID:             "",
			wantInvoice:           "",
			wantDate:              "2026-09-18",
			wantEffectiveTotal:    10000,
			wantInferredFromLines: true,
			wantRequiresManual:    false,
			wantMathOK:            true,
			wantFirstUnitCost:     3333.33,
			wantFirstCleanDesc:    "bolsa Bananas",
		},
		{
			name: "Single item infers missing prices from declared total",
			raw: ExtractedReceipt{
				SupplierName:  "FRUTAS L. & C",
				SupplierTaxID: "15336927",
				PurchaseDate:  "2026-09-25",
				DeclaredTotal: 190000,
				Items: []ExtractedItem{
					{RawDescription: "MANGO", Quantity: 0, RawUnit: "$190,000", UnitCost: 0, LineTotal: 0},
				},
			},
			wantTaxID:          "15336927",
			wantInvoice:        "",
			wantDate:           "2026-09-25",
			wantEffectiveTotal: 190000,
			wantRequiresManual: false,
			wantMathOK:         true,
			wantFirstUnitCost:  190000,
			wantFirstCleanDesc: "MANGO",
		},
		{
			name: "Zero total and empty items require manual input",
			raw: ExtractedReceipt{
				SupplierName:  "YUDYS ARROYO",
				SupplierTaxID: "email@example.com",
				PurchaseDate:  "invalid-date",
				DeclaredTotal: 0,
				Items: []ExtractedItem{
					{RawDescription: "", Quantity: 0, UnitCost: 0, LineTotal: 0},
				},
			},
			wantTaxID:          "",
			wantInvoice:        "",
			wantDate:           "",
			wantEffectiveTotal: 0,
			wantRequiresManual: true,
			wantMathOK:         false,
		},
		{
			name: "Math mismatch flags warning and sets mathOk false",
			raw: ExtractedReceipt{
				SupplierName:  "FRUTO SAMI",
				SupplierTaxID: "652",
				PurchaseDate:  "2026/9/19",
				DeclaredTotal: 24000,
				Items: []ExtractedItem{
					{RawDescription: "pulpa", Quantity: 6, RawUnit: "/100", UnitCost: 400, LineTotal: 3000},
				},
			},
			wantTaxID:          "",
			wantInvoice:        "",
			wantDate:           "2026-09-19",
			wantEffectiveTotal: 24000,
			wantRequiresManual: false,
			wantMathOK:         false,
			wantFirstUnitCost:  400,
			wantFirstCleanDesc: "pulpa",
		},
		{
			name: "Missing line total is computed from quantity and unit cost; negative inputs clamped",
			raw: ExtractedReceipt{
				SupplierName:  "Proveedor Test",
				PurchaseDate:  "2026-09-20",
				DeclaredTotal: 14000,
				Items: []ExtractedItem{
					{RawDescription: "Banano", Quantity: 4, RawUnit: "123", UnitCost: 3500, LineTotal: 0},
					{RawDescription: "Bad", Quantity: -2, UnitCost: -10, LineTotal: -5},
				},
			},
			wantDate:           "2026-09-20",
			wantEffectiveTotal: 14000,
			wantRequiresManual: true,
			wantMathOK:         false,
			wantFirstUnitCost:  3500,
			wantFirstCleanDesc: "Banano",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeAndValidate(tt.raw, now)
			if got.SupplierTaxID != tt.wantTaxID {
				t.Errorf("SupplierTaxID = %q, want %q", got.SupplierTaxID, tt.wantTaxID)
			}
			if got.InvoiceNumber != tt.wantInvoice {
				t.Errorf("InvoiceNumber = %q, want %q", got.InvoiceNumber, tt.wantInvoice)
			}
			if got.PurchaseDate != tt.wantDate {
				t.Errorf("PurchaseDate = %q, want %q", got.PurchaseDate, tt.wantDate)
			}
			if math.Abs(got.EffectiveTotal-tt.wantEffectiveTotal) > 0.05 {
				t.Errorf("EffectiveTotal = %.2f, want %.2f", got.EffectiveTotal, tt.wantEffectiveTotal)
			}
			if got.TotalInferredFromLines != tt.wantInferredFromLines {
				t.Errorf("TotalInferredFromLines = %v, want %v", got.TotalInferredFromLines, tt.wantInferredFromLines)
			}
			if got.RequiresManualInput != tt.wantRequiresManual {
				t.Errorf("RequiresManualInput = %v, want %v", got.RequiresManualInput, tt.wantRequiresManual)
			}
			if got.MathOK != tt.wantMathOK {
				t.Errorf("MathOK = %v, want %v (warnings=%v)", got.MathOK, tt.wantMathOK, got.Warnings)
			}
			if len(got.Items) > 0 && tt.wantFirstUnitCost > 0 {
				if math.Abs(got.Items[0].UnitCost-tt.wantFirstUnitCost) > 0.05 {
					t.Errorf("Items[0].UnitCost = %.2f, want %.2f", got.Items[0].UnitCost, tt.wantFirstUnitCost)
				}
				if got.Items[0].CleanDescription != tt.wantFirstCleanDesc {
					t.Errorf("Items[0].CleanDescription = %q, want %q", got.Items[0].CleanDescription, tt.wantFirstCleanDesc)
				}
			}
		})
	}
}

func TestValidateSubmission(t *testing.T) {
	tests := []struct {
		name    string
		sub     PurchaseSubmission
		wantErr error
	}{
		{
			name: "Valid purchase submission",
			sub: PurchaseSubmission{
				SupplierID:    1,
				DeclaredTotal: 420000,
				Items: []PurchaseSubmissionItem{
					{ProductID: 14, QuantityPurchased: 200, UnitCost: 2100, ConversionFactor: 6},
				},
			},
			wantErr: nil,
		},
		{
			name: "Missing supplier fails",
			sub: PurchaseSubmission{
				SupplierID: 0,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 1, UnitCost: 1000, ConversionFactor: 1}},
			},
			wantErr: ErrSupplierRequired,
		},
		{
			name: "Empty items fails",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      nil,
			},
			wantErr: ErrItemsRequired,
		},
		{
			name: "Unlinked product fails",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      []PurchaseSubmissionItem{{ProductID: 0, QuantityPurchased: 1, UnitCost: 1000, ConversionFactor: 1}},
			},
			wantErr: ErrProductRequired,
		},
		{
			name: "Zero quantity fails",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 0, UnitCost: 1000, ConversionFactor: 1}},
			},
			wantErr: ErrInvalidQuantity,
		},
		{
			name: "Zero unit cost fails (prevents $0 purchase)",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 2, UnitCost: 0, ConversionFactor: 1}},
			},
			wantErr: ErrInvalidUnitCost,
		},
		{
			name: "Zero conversion factor fails",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 2, UnitCost: 1000, ConversionFactor: 0}},
			},
			wantErr: ErrInvalidConversion,
		},
		{
			name: "Unacknowledged math mismatch fails",
			sub: PurchaseSubmission{
				SupplierID:              1,
				DeclaredTotal:           24000,
				AcknowledgeMathMismatch: false,
				Items:                   []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 6, UnitCost: 400, ConversionFactor: 1}},
			},
			wantErr: ErrUnresolvedMathMismatch,
		},
		{
			name: "Acknowledged math mismatch passes",
			sub: PurchaseSubmission{
				SupplierID:              1,
				DeclaredTotal:           24000,
				AcknowledgeMathMismatch: true,
				Items:                   []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 6, UnitCost: 400, ConversionFactor: 1}},
			},
			wantErr: nil,
		},
		{
			name: "Negative taxAmount rejected",
			sub: PurchaseSubmission{
				SupplierID: 1,
				TaxAmount:  -100,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 1, UnitCost: 1000, ConversionFactor: 1}},
			},
			wantErr: ErrInvalidTaxAmount,
		},
		{
			name: "Invalid item taxRate rejected",
			sub: PurchaseSubmission{
				SupplierID: 1,
				Items:      []PurchaseSubmissionItem{{ProductID: 1, QuantityPurchased: 1, UnitCost: 1000, ConversionFactor: 1, TaxRate: 120}},
			},
			wantErr: ErrInvalidTaxRate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSubmission(tt.sub)
			if tt.wantErr == nil {
				if err != nil {
					t.Errorf("ValidateSubmission() unexpected error = %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateSubmission() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizeTextAndDigits(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantText   string
		wantDigits string
	}{
		{name: "Spanish accents and punctuation", input: "Piña Oro — Año / Café (Único) Éxito Ítem", wantText: "pina oro ano cafe unico exito item", wantDigits: ""},
		{name: "Colombian NIT", input: "900.294.901-7", wantText: "900 294 901 7", wantDigits: "9002949017"},
		{name: "Empty", input: "   ", wantText: "", wantDigits: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeText(tt.input); got != tt.wantText {
				t.Errorf("NormalizeText(%q) = %q, want %q", tt.input, got, tt.wantText)
			}
			if got := NormalizeDigits(tt.input); got != tt.wantDigits {
				t.Errorf("NormalizeDigits(%q) = %q, want %q", tt.input, got, tt.wantDigits)
			}
		})
	}
}

func TestNormalizeRowNumbersItemCountAndAutoRepair(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	taxFalse := false

	tests := []struct {
		name               string
		raw                ExtractedReceipt
		wantLineNos        []int
		wantPrintedCount   int
		wantCountMismatch  bool
		wantFirstUnitCost  float64
		wantAutoRepaired   bool
		wantMathWarning    bool
		wantMathOK         bool
		wantWarningSubstr  string
	}{
		{
			name: "Assigns sequential line_no fallback and matches printed item count",
			raw: ExtractedReceipt{
				SupplierName:     "VERGREEN S.A.S.",
				PurchaseDate:     "2026-12-13",
				DeclaredTotal:    26000,
				PrintedItemCount: 2,
				Items: []ExtractedItem{
					{LineNo: 0, RawDescription: "Banano", Quantity: 4, UnitCost: 3500, LineTotal: 14000},
					{LineNo: 2, RawDescription: "Naranja", Quantity: 6, UnitCost: 2000, LineTotal: 12000},
				},
			},
			wantLineNos:       []int{1, 2},
			wantPrintedCount:  2,
			wantCountMismatch: false,
			wantFirstUnitCost: 3500,
			wantMathOK:        true,
		},
		{
			name: "Flags printed item count mismatch when extracted lines differ",
			raw: ExtractedReceipt{
				SupplierName:     "ARARY SAS",
				PurchaseDate:     "2026-12-13",
				DeclaredTotal:    14000,
				PrintedItemCount: 5,
				Items: []ExtractedItem{
					{LineNo: 1, RawDescription: "Banano", Quantity: 4, UnitCost: 3500, LineTotal: 14000},
				},
			},
			wantLineNos:       []int{1},
			wantPrintedCount:  5,
			wantCountMismatch: true,
			wantFirstUnitCost: 3500,
			wantMathOK:        true,
			wantWarningSubstr: "5 productos impresos",
		},
		{
			name: "Auto-repairs inconsistent unit_cost when line totals corroborate declared total",
			raw: ExtractedReceipt{
				SupplierName:     "VERGREEN S.A.S.",
				PurchaseDate:     "2026-12-13",
				DeclaredTotal:    26000,
				PrintedItemCount: 2,
				Items: []ExtractedItem{
					// OCR dropped a zero on unit_cost (350 instead of 3500), but line_total 14000 + 12000 = 26000!
					{LineNo: 1, RawDescription: "Banano", Quantity: 4, UnitCost: 350, LineTotal: 14000},
					{LineNo: 2, RawDescription: "Naranja", Quantity: 6, UnitCost: 2000, LineTotal: 12000},
				},
			},
			wantLineNos:       []int{1, 2},
			wantPrintedCount:  2,
			wantCountMismatch: false,
			wantFirstUnitCost: 3500,
			wantAutoRepaired:  true,
			wantMathWarning:   false,
			wantMathOK:        true,
		},
		{
			name: "Auto-repairs inconsistent unit_cost when line totals plus tax match declared total",
			raw: ExtractedReceipt{
				SupplierName:  "ARARY SAS",
				PurchaseDate:  "2026-12-13",
				DeclaredTotal: 11900,
				TaxAmount:     1900,
				TaxIncluded:   &taxFalse,
				Items: []ExtractedItem{
					{LineNo: 1, RawDescription: "Bolsa bio", Quantity: 2, UnitCost: 500, LineTotal: 10000},
				},
			},
			wantLineNos:       []int{1},
			wantPrintedCount:  0,
			wantFirstUnitCost: 5000,
			wantAutoRepaired:  true,
			wantMathWarning:   false,
			wantMathOK:        true,
		},
		{
			name: "Preserves unit_cost and flags MathWarning when qty*unit_cost already matches declared total",
			raw: ExtractedReceipt{
				SupplierName:  "VERGREEN S.A.S.",
				PurchaseDate:  "2026-12-13",
				DeclaredTotal: 14000,
				Items: []ExtractedItem{
					// Here line_total was misread as 1400 while 4 * 3500 = 14000 matches declared_total.
					{LineNo: 1, RawDescription: "Banano", Quantity: 4, UnitCost: 3500, LineTotal: 1400},
				},
			},
			wantLineNos:       []int{1},
			wantFirstUnitCost: 3500,
			wantAutoRepaired:  false,
			wantMathWarning:   true,
			wantMathOK:        false,
		},
		{
			name: "Auto-repairs missing unit_cost from line_total / qty and clamps negative printed_item_count",
			raw: ExtractedReceipt{
				SupplierName:     "VERGREEN S.A.S.",
				PurchaseDate:     "2026-12-13",
				DeclaredTotal:    14000,
				PrintedItemCount: -3,
				Items: []ExtractedItem{
					{LineNo: 1, RawDescription: "Banano", Quantity: 4, UnitCost: 0, LineTotal: 14000},
				},
			},
			wantLineNos:       []int{1},
			wantPrintedCount:  0,
			wantFirstUnitCost: 3500,
			wantAutoRepaired:  true,
			wantMathWarning:   false,
			wantMathOK:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeAndValidate(tt.raw, now)
			if got.PrintedItemCount != tt.wantPrintedCount {
				t.Errorf("PrintedItemCount = %d, want %d", got.PrintedItemCount, tt.wantPrintedCount)
			}
			if got.ItemCountMismatch != tt.wantCountMismatch {
				t.Errorf("ItemCountMismatch = %v, want %v", got.ItemCountMismatch, tt.wantCountMismatch)
			}
			if got.MathOK != tt.wantMathOK {
				t.Errorf("MathOK = %v, want %v (warnings=%v)", got.MathOK, tt.wantMathOK, got.Warnings)
			}
			if len(got.Items) != len(tt.wantLineNos) {
				t.Fatalf("len(Items) = %d, want %d", len(got.Items), len(tt.wantLineNos))
			}
			for i, wantNo := range tt.wantLineNos {
				if got.Items[i].LineNo != wantNo {
					t.Errorf("Items[%d].LineNo = %d, want %d", i, got.Items[i].LineNo, wantNo)
				}
			}
			first := got.Items[0]
			if math.Abs(first.UnitCost-tt.wantFirstUnitCost) > 0.05 {
				t.Errorf("Items[0].UnitCost = %.2f, want %.2f", first.UnitCost, tt.wantFirstUnitCost)
			}
			if first.AutoRepaired != tt.wantAutoRepaired {
				t.Errorf("Items[0].AutoRepaired = %v, want %v", first.AutoRepaired, tt.wantAutoRepaired)
			}
			if tt.wantAutoRepaired && first.AutoRepairReason == "" {
				t.Errorf("expected non-empty AutoRepairReason when AutoRepaired=true")
			}
			if (first.MathWarning != "") != tt.wantMathWarning {
				t.Errorf("Items[0].MathWarning = %q, wantMathWarning %v", first.MathWarning, tt.wantMathWarning)
			}
			if tt.wantWarningSubstr != "" && !strings.Contains(strings.Join(got.Warnings, " | "), tt.wantWarningSubstr) {
				t.Errorf("Warnings = %v, want substring %q", got.Warnings, tt.wantWarningSubstr)
			}
		})
	}
}
