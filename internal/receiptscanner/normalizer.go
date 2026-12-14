package receiptscanner

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"org.banana.project/api/internal/models"
)

// Validation errors returned when enforcing the strict zero-total and required-field guard.
var (
	ErrSupplierRequired       = errors.New("supplier is required")
	ErrItemsRequired          = errors.New("at least one purchase item is required")
	ErrProductRequired        = errors.New("every item must be linked to a valid product")
	ErrInvalidQuantity        = errors.New("every item quantity must be greater than zero")
	ErrInvalidUnitCost        = errors.New("every item unit cost must be greater than zero")
	ErrInvalidConversion      = errors.New("every item conversion factor must be greater than zero")
	ErrInvalidTaxAmount       = errors.New("tax amount cannot be negative")
	ErrInvalidTaxRate         = errors.New("tax rate must be between 0 and 100")
	ErrZeroTotalNotAllowed    = errors.New("purchase total must be greater than zero")
	ErrUnresolvedMathMismatch = errors.New("line totals do not match receipt declared total; fix values or acknowledge discrepancy")
)

// ExtractedItem represents a raw line item returned by the local VLM.
type ExtractedItem struct {
	LineNo         int     `json:"line_no"`
	RawDescription string  `json:"raw_description"`
	Quantity       float64 `json:"quantity"`
	RawUnit        string  `json:"raw_unit"`
	UnitCost       float64 `json:"unit_cost"`
	LineTotal      float64 `json:"line_total"`
	TaxRate        float64 `json:"tax_rate"`
	TaxAmount      float64 `json:"tax_amount"`
}

// ExtractedReceipt represents the raw structured JSON returned by Ollama.
type ExtractedReceipt struct {
	SupplierName     string          `json:"supplier_name"`
	SupplierTaxID    string          `json:"supplier_tax_id"`
	SupplierPhone    string          `json:"supplier_phone"`
	PurchaseDate     string          `json:"purchase_date"`
	InvoiceNumber    string          `json:"invoice_number"`
	DeclaredTotal    float64         `json:"declared_total"`
	TaxAmount        float64         `json:"tax_amount"`
	TaxIncluded      *bool           `json:"tax_included,omitempty"`
	PrintedItemCount int             `json:"printed_item_count"`
	Items            []ExtractedItem `json:"items"`
	Notes            string          `json:"notes"`
}

// ExtractOptions controls image preprocessing and model inference.
type ExtractOptions struct {
	RotateDeg    int  `json:"rotateDeg"`
	MaxEdgePx    int  `json:"maxEdgePx"`
	HighContrast bool `json:"highContrast"`
}

// ExtractMeta carries performance telemetry for an extraction run.
type ExtractMeta struct {
	Model        string  `json:"model"`
	ImageMeta    string  `json:"imageMeta"`
	WallSeconds  float64 `json:"wallSeconds"`
	PromptTokens int     `json:"promptTokens"`
	OutputTokens int     `json:"outputTokens"`
}

// NormalizedItem is a cleaned, math-checked receipt item ready for matching and review.
type NormalizedItem struct {
	LineNo           int     `json:"lineNo"`
	RawDescription   string  `json:"rawDescription"`
	CleanDescription string  `json:"cleanDescription"`
	Quantity         float64 `json:"quantity"`
	RawUnit          string  `json:"rawUnit"`
	UnitCost         float64 `json:"unitCost"`
	LineTotal        float64 `json:"lineTotal"`
	TaxRate          float64 `json:"taxRate"`
	TaxAmount        float64 `json:"taxAmount"`
	InferredUnitCost bool    `json:"inferredUnitCost"`
	AutoRepaired     bool    `json:"autoRepaired"`
	AutoRepairReason string  `json:"autoRepairReason,omitempty"`
	NeedsManualPrice bool    `json:"needsManualPrice"`
	MathWarning      string  `json:"mathWarning,omitempty"`
}

// NormalizedReceipt is the cleaned extraction with inferred totals and diagnostic flags.
type NormalizedReceipt struct {
	SupplierName           string           `json:"supplierName"`
	SupplierTaxID          string           `json:"supplierTaxId"`
	SupplierPhone          string           `json:"supplierPhone"`
	PurchaseDate           string           `json:"purchaseDate"`
	InvoiceNumber          string           `json:"invoiceNumber"`
	Notes                  string           `json:"notes"`
	DeclaredTotal          float64          `json:"declaredTotal"`
	TaxAmount              float64          `json:"taxAmount"`
	TaxIncluded            bool             `json:"taxIncluded"`
	PrintedItemCount       int              `json:"printedItemCount"`
	ItemCountMismatch      bool             `json:"itemCountMismatch"`
	ComputedTotal          float64          `json:"computedTotal"`
	EffectiveTotal         float64          `json:"effectiveTotal"`
	TotalInferredFromLines bool             `json:"totalInferredFromLines"`
	MathOK                 bool             `json:"mathOk"`
	RequiresManualInput    bool             `json:"requiresManualInput"`
	Warnings               []string         `json:"warnings"`
	Items                  []NormalizedItem `json:"items"`
}

// PurchaseSubmissionItem represents a user-reviewed purchase item ready to post to Ayurami API.
type PurchaseSubmissionItem struct {
	RawDescription    string  `json:"rawDescription"`
	ProductID         int64   `json:"productId"`
	PurchaseUnitID    *int64  `json:"purchaseUnitId"`
	QuantityPurchased float64 `json:"quantityPurchased"`
	UnitCost          float64 `json:"unitCost"`
	ConversionFactor  float64 `json:"conversionFactor"`
	TaxRate           float64 `json:"taxRate"`
	TaxAmount         float64 `json:"taxAmount"`
}

// PurchaseSubmission represents the final user-confirmed purchase payload.
type PurchaseSubmission struct {
	ScanID                  string                   `json:"scanId,omitempty"`
	RawSupplierName         string                   `json:"rawSupplierName,omitempty"`
	RawSupplierTaxID        string                   `json:"rawSupplierTaxId,omitempty"`
	SupplierID              int64                    `json:"supplierId"`
	PurchaseDate            string                   `json:"purchaseDate"`
	InvoiceNumber           string                   `json:"invoiceNumber"`
	TaxAmount               float64                  `json:"taxAmount"`
	TaxIncluded             *bool                    `json:"taxIncluded"`
	Notes                   string                   `json:"notes"`
	DeclaredTotal           float64                  `json:"declaredTotal"`
	AcknowledgeMathMismatch bool                     `json:"acknowledgeMathMismatch"`
	Items                   []PurchaseSubmissionItem `json:"items"`
}

// CatalogSnapshot holds the live reference data fetched from the target Ayurami API.
type CatalogSnapshot struct {
	Suppliers      []models.Supplier      `json:"suppliers"`
	Products       []models.Product       `json:"products"`
	UnitsOfMeasure []models.UnitOfMeasure `json:"unitsOfMeasure"`
	Categories     []models.Category      `json:"categories"`
	Purchases      []models.Purchase      `json:"purchases"`
}

var (
	reLeadingItemIndex = regexp.MustCompile(`^\s*\d+\s+([A-Za-zÁÉÍÓÚÑáéíóúñ])`)
	reDIANResolution   = regexp.MustCompile(`^\d{12,}$`)
	reNonDigits        = regexp.MustCompile(`\D+`)
)

// NormalizeAndValidate cleans raw VLM receipt output, infers computable totals/unit costs,
// filters Colombian POS artifacts (DIAN resolution IDs, dummy POS client NITs), and emits
// explicit manual-input flags when values are missing or zero.
func NormalizeAndValidate(raw ExtractedReceipt, now time.Time) NormalizedReceipt {
	out := NormalizedReceipt{
		SupplierName:     strings.TrimSpace(raw.SupplierName),
		SupplierTaxID:    cleanTaxID(raw.SupplierTaxID),
		SupplierPhone:    strings.TrimSpace(raw.SupplierPhone),
		PurchaseDate:     NormalizeDate(raw.PurchaseDate, now),
		InvoiceNumber:    cleanInvoiceNumber(raw.InvoiceNumber),
		Notes:            strings.TrimSpace(raw.Notes),
		DeclaredTotal:    roundCurrency(math.Max(0, raw.DeclaredTotal)),
		TaxAmount:        roundCurrency(math.Max(0, raw.TaxAmount)),
		TaxIncluded:      true,
		PrintedItemCount: maxIntVal(0, raw.PrintedItemCount),
		Warnings:         make([]string, 0, 5),
		Items:            make([]NormalizedItem, 0, len(raw.Items)),
	}
	if raw.TaxIncluded != nil {
		out.TaxIncluded = *raw.TaxIncluded
	}

	for _, it := range raw.Items {
		desc := strings.TrimSpace(it.RawDescription)
		qty := it.Quantity
		if qty < 0 {
			qty = 0
		}
		unitCost := math.Max(0, it.UnitCost)
		lineTotal := math.Max(0, it.LineTotal)

		if desc == "" && qty == 0 && unitCost == 0 && lineTotal == 0 {
			continue
		}

		taxRate := math.Max(0, math.Min(100, it.TaxRate))
		taxAmt := math.Max(0, it.TaxAmount)

		lineNo := it.LineNo
		if lineNo <= 0 {
			lineNo = len(out.Items) + 1
		}

		item := NormalizedItem{
			LineNo:           lineNo,
			RawDescription:   desc,
			CleanDescription: CleanProductDescription(desc),
			Quantity:         qty,
			RawUnit:          cleanRawUnit(it.RawUnit),
			UnitCost:         roundCurrency(unitCost),
			LineTotal:        roundCurrency(lineTotal),
			TaxRate:          roundCurrency(taxRate),
			TaxAmount:        roundCurrency(taxAmt),
		}

		// Tier 1 auto-repair: derive missing unit cost from line total / quantity.
		if item.Quantity > 0 && item.UnitCost <= 0 && item.LineTotal > 0 {
			item.UnitCost = roundCurrency(item.LineTotal / item.Quantity)
			item.InferredUnitCost = true
			item.AutoRepaired = true
			item.AutoRepairReason = fmt.Sprintf("Costo unitario calculado (%.0f ÷ %.2f)", item.LineTotal, item.Quantity)
		} else if item.Quantity > 0 && item.UnitCost > 0 && item.LineTotal <= 0 {
			item.LineTotal = roundCurrency(item.Quantity * item.UnitCost)
		}

		out.Items = append(out.Items, item)
	}

	// Single-item inference: if declared total is visible and the single item missed prices.
	if len(out.Items) == 1 && out.DeclaredTotal > 0 {
		it := &out.Items[0]
		if it.Quantity <= 0 {
			it.Quantity = 1
		}
		if it.UnitCost <= 0 && it.LineTotal <= 0 {
			it.LineTotal = out.DeclaredTotal
			it.UnitCost = roundCurrency(out.DeclaredTotal / it.Quantity)
			it.InferredUnitCost = true
			it.AutoRepaired = true
			it.AutoRepairReason = "Costo unitario calculado desde total del recibo"
		}
	}

	// Tier 2 auto-repair: if line totals corroborate the declared receipt total while qty * unitCost
	// does not, derive unit_cost = line_total / qty for inconsistent lines (e.g. dropped zero in OCR).
	reconcileInconsistentUnitCosts(&out)

	// Compute line totals and check item-level math + missing prices.
	var sumLines, sumLineTax float64
	hasLineMismatch := false
	for i := range out.Items {
		it := &out.Items[i]
		expected := roundCurrency(it.Quantity * it.UnitCost)
		if it.Quantity <= 0 || it.UnitCost <= 0 {
			it.NeedsManualPrice = true
			out.RequiresManualInput = true
		}
		if it.LineTotal > 0 && expected > 0 && math.Abs(expected-it.LineTotal) > 2.0 {
			it.MathWarning = fmt.Sprintf("%.2f x %.0f = %.0f != %.0f", it.Quantity, it.UnitCost, expected, it.LineTotal)
			hasLineMismatch = true
		}
		if expected > 0 {
			sumLines += expected
		} else {
			sumLines += it.LineTotal
		}
		sumLineTax += it.TaxAmount
	}
	if sumLineTax > 0 && out.TaxAmount <= 0 {
		out.TaxAmount = roundCurrency(sumLineTax)
	}
	// Auto-detect taxIncluded when the receipt clearly adds IVA on top of net line subtotals.
	if out.DeclaredTotal > 0 && out.TaxAmount > 0 && sumLines > 0 {
		if math.Abs(sumLines-out.DeclaredTotal) <= 2.0 {
			out.TaxIncluded = true
		} else if math.Abs((sumLines+out.TaxAmount)-out.DeclaredTotal) <= 2.0 {
			out.TaxIncluded = false
		}
	}
	if out.TaxIncluded {
		out.ComputedTotal = roundCurrency(sumLines)
	} else {
		out.ComputedTotal = roundCurrency(sumLines + out.TaxAmount)
	}

	// Determine effective total and infer from lines when declared total is absent/zero.
	if out.DeclaredTotal > 0 {
		out.EffectiveTotal = out.DeclaredTotal
	} else if out.ComputedTotal > 0 {
		out.EffectiveTotal = out.ComputedTotal
		out.TotalInferredFromLines = true
		out.Warnings = append(out.Warnings, fmt.Sprintf("Total no legible en la factura; calculado automáticamente desde las líneas (%.0f COP) — confirmar.", out.ComputedTotal))
	} else {
		out.EffectiveTotal = 0
	}

	// Zero-total and missing-items checks.
	if len(out.Items) == 0 {
		out.RequiresManualInput = true
		out.Warnings = append(out.Warnings, "No se pudieron leer líneas de productos — agrégalas manualmente mirando la foto.")
	}
	if out.EffectiveTotal <= 0 {
		out.RequiresManualInput = true
		out.Warnings = append(out.Warnings, "El valor total es $0 — debes ingresar las cantidades y costos unitarios manualmente.")
	}

	// Printed item count reconciliation check.
	if out.PrintedItemCount > 0 && len(out.Items) != out.PrintedItemCount {
		out.ItemCountMismatch = true
		out.Warnings = append(out.Warnings, fmt.Sprintf("El recibo indica %d productos impresos, pero se leyeron %d líneas — revisa si falta o sobra alguna línea.", out.PrintedItemCount, len(out.Items)))
	}

	// Grand total reconciliation check.
	totalMismatch := out.DeclaredTotal > 0 && out.ComputedTotal > 0 && math.Abs(out.ComputedTotal-out.DeclaredTotal) > 2.0
	if totalMismatch {
		out.Warnings = append(out.Warnings, fmt.Sprintf("La suma de las líneas (%.0f COP) no coincide con el total leído (%.0f COP).", out.ComputedTotal, out.DeclaredTotal))
	}
	if hasLineMismatch {
		out.Warnings = append(out.Warnings, "Al menos una línea tiene diferencia entre cantidad x costo unitario y subtotal.")
	}

	out.MathOK = !out.RequiresManualInput && !totalMismatch && !hasLineMismatch
	return out
}

func reconcileInconsistentUnitCosts(out *NormalizedReceipt) {
	if out.DeclaredTotal <= 0 || len(out.Items) == 0 {
		return
	}
	var sumExpected, sumLineTotals float64
	hasInconsistent := false
	for _, it := range out.Items {
		exp := roundCurrency(it.Quantity * it.UnitCost)
		if exp > 0 {
			sumExpected += exp
		} else {
			sumExpected += it.LineTotal
		}
		if it.LineTotal > 0 {
			sumLineTotals += it.LineTotal
		} else {
			sumLineTotals += exp
		}
		if it.Quantity > 0 && it.UnitCost > 0 && it.LineTotal > 0 && math.Abs(exp-it.LineTotal) > 2.0 {
			hasInconsistent = true
		}
	}
	if !hasInconsistent {
		return
	}

	// Only auto-repair inconsistent unit costs when the printed line totals reconcile with
	// the receipt's declared total (either directly or plus tax), proving line_total is reliable.
	matchesDeclared := func(sum float64) bool {
		if math.Abs(sum-out.DeclaredTotal) <= 2.0 {
			return true
		}
		if out.TaxAmount > 0 && math.Abs((sum+out.TaxAmount)-out.DeclaredTotal) <= 2.0 {
			return true
		}
		return false
	}
	if matchesDeclared(sumExpected) || !matchesDeclared(sumLineTotals) {
		return
	}

	for i := range out.Items {
		it := &out.Items[i]
		exp := roundCurrency(it.Quantity * it.UnitCost)
		if it.Quantity > 0 && it.UnitCost > 0 && it.LineTotal > 0 && math.Abs(exp-it.LineTotal) > 2.0 {
			oldCost := it.UnitCost
			it.UnitCost = roundCurrency(it.LineTotal / it.Quantity)
			it.InferredUnitCost = true
			it.AutoRepaired = true
			it.AutoRepairReason = fmt.Sprintf("Auto-corregido: %.0f → %.0f (subtotal %.0f ÷ %.2f)", oldCost, it.UnitCost, it.LineTotal, it.Quantity)
		}
	}
}

func maxIntVal(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ValidateSubmission enforces the strict business rule that no $0 purchase or incomplete item
// can ever be posted to the Ayurami API.
func ValidateSubmission(sub PurchaseSubmission) error {
	if sub.SupplierID <= 0 {
		return ErrSupplierRequired
	}
	if len(sub.Items) == 0 {
		return ErrItemsRequired
	}

	if sub.TaxAmount < 0 || math.IsNaN(sub.TaxAmount) || math.IsInf(sub.TaxAmount, 0) {
		return ErrInvalidTaxAmount
	}

	taxIncluded := true
	if sub.TaxIncluded != nil {
		taxIncluded = *sub.TaxIncluded
	}

	var sumLines, sumLineTaxes float64
	for i, it := range sub.Items {
		if it.ProductID <= 0 {
			return fmt.Errorf("item #%d: %w", i+1, ErrProductRequired)
		}
		if it.QuantityPurchased <= 0 || math.IsNaN(it.QuantityPurchased) || math.IsInf(it.QuantityPurchased, 0) {
			return fmt.Errorf("item #%d: %w", i+1, ErrInvalidQuantity)
		}
		if it.UnitCost <= 0 || math.IsNaN(it.UnitCost) || math.IsInf(it.UnitCost, 0) {
			return fmt.Errorf("item #%d: %w", i+1, ErrInvalidUnitCost)
		}
		if it.ConversionFactor <= 0 || math.IsNaN(it.ConversionFactor) || math.IsInf(it.ConversionFactor, 0) {
			return fmt.Errorf("item #%d: %w", i+1, ErrInvalidConversion)
		}
		if it.TaxAmount < 0 || math.IsNaN(it.TaxAmount) || math.IsInf(it.TaxAmount, 0) {
			return fmt.Errorf("item #%d: %w", i+1, ErrInvalidTaxAmount)
		}
		if it.TaxRate < 0 || it.TaxRate > 100 || math.IsNaN(it.TaxRate) || math.IsInf(it.TaxRate, 0) {
			return fmt.Errorf("item #%d: %w", i+1, ErrInvalidTaxRate)
		}
		lineSub := it.QuantityPurchased * it.UnitCost
		sumLines += lineSub
		if it.TaxAmount > 0 {
			sumLineTaxes += it.TaxAmount
		} else if it.TaxRate > 0 && !taxIncluded {
			sumLineTaxes += lineSub * (it.TaxRate / 100.0)
		}
	}

	effectiveTax := sub.TaxAmount
	if sumLineTaxes > 0 {
		effectiveTax = sumLineTaxes
	}
	computedTotal := sumLines
	if !taxIncluded {
		computedTotal += effectiveTax
	}

	if computedTotal <= 0 {
		return ErrZeroTotalNotAllowed
	}

	if sub.DeclaredTotal > 0 && !sub.AcknowledgeMathMismatch && math.Abs(computedTotal-sub.DeclaredTotal) > 2.0 {
		return fmt.Errorf("%w (computed %.0f vs declared %.0f)", ErrUnresolvedMathMismatch, computedTotal, sub.DeclaredTotal)
	}

	return nil
}

// NormalizeDate parses common Colombian and ISO receipt date strings into YYYY-MM-DD.
// Falls back to empty string when unparseable so the user can pick the date.
func NormalizeDate(raw string, now time.Time) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	layouts := []string{
		"2006-01-02",
		"2006/01/02",
		"2006/1/2",
		"02/01/2006",
		"2/1/2006",
		"02-01-2006",
		"2-1-2006",
		"02/01/06",
		"2/1/06",
		"02-01-06",
		"2-1-06",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, s); err == nil {
			// Guard against wildly wrong OCR years (e.g. "2011" on a 2026 receipt) only if clearly 2-digit parsed;
			// accept valid 4-digit years within reasonable range [2020, now.Year()+1].
			if parsed.Year() >= 2020 && parsed.Year() <= now.Year()+1 {
				return parsed.Format("2006-01-02")
			}
		}
	}
	return ""
}

// CleanProductDescription removes leading POS line index numbers (e.g. "3 LECHE CONDENSADA" -> "LECHE CONDENSADA")
// and collapses whitespace to improve fuzzy product matching.
func CleanProductDescription(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reLeadingItemIndex.ReplaceAllString(s, "$1")
	return strings.Join(strings.Fields(s), " ")
}

// NormalizeDigits returns only ASCII numeric characters from a string (useful for NIT/phone comparison).
func NormalizeDigits(s string) string {
	return reNonDigits.ReplaceAllString(s, "")
}

// NormalizeText lowercases, strips Spanish diacritics, and collapses non-alphanumeric separators.
func NormalizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		r = foldSpanishRune(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func foldSpanishRune(r rune) rune {
	switch r {
	case 'á', 'à', 'ä', 'â':
		return 'a'
	case 'é', 'è', 'ë', 'ê':
		return 'e'
	case 'í', 'ì', 'ï', 'î':
		return 'i'
	case 'ó', 'ò', 'ö', 'ô':
		return 'o'
	case 'ú', 'ù', 'ü', 'û':
		return 'u'
	case 'ñ':
		return 'n'
	default:
		return r
	}
}

func cleanTaxID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "@") {
		return ""
	}
	digits := NormalizeDigits(s)
	// Ignore Colombian generic POS customer NIT (222222222 / 222222222222) and tiny garbage tokens.
	if len(digits) < 4 || strings.Trim(digits, "2") == "" {
		return ""
	}
	return s
}

func cleanInvoiceNumber(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Colombian DIAN authorization resolution numbers are 14+ digits (e.g. 18764106092268).
	if reDIANResolution.MatchString(s) {
		return ""
	}
	return s
}

func cleanRawUnit(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "$") || strings.HasPrefix(s, "/") {
		return ""
	}
	if _, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64); err == nil {
		return ""
	}
	return s
}

func roundCurrency(v float64) float64 {
	return math.Round(v*100) / 100
}
