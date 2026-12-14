package receiptscanner

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"org.banana.project/api/internal/models"
)

// MatchStatus communicates confidence level to the review UI.
const (
	MatchStatusMatched   = "matched"
	MatchStatusSuggested = "suggested"
	MatchStatusCandidate = "candidate"
)

// MatchSource communicates which matcher stage produced the product selection.
const (
	MatchSourceMemory   = "memory"
	MatchSourceSemantic = "semantic"
	MatchSourceReranker = "reranker"
	MatchSourceFuzzy    = "fuzzy"
)

// SupplierMatch describes a candidate match against the live suppliers catalog.
type SupplierMatch struct {
	SupplierID  int64   `json:"supplierId"`
	CompanyName string  `json:"companyName"`
	TaxID       string  `json:"taxId,omitempty"`
	Confidence  float64 `json:"confidence"`
	Reason      string  `json:"reason"`
}

// SupplierMatchResult holds the top match, status, and ranked alternatives.
type SupplierMatchResult struct {
	Status       string          `json:"status"`
	MatchedID    int64           `json:"matchedId"`
	Confidence   float64         `json:"confidence"`
	Reason       string          `json:"reason"`
	Alternatives []SupplierMatch `json:"alternatives"`
}

// ProductMatch describes a candidate match against the live products catalog.
type ProductMatch struct {
	ProductID  int64   `json:"productId"`
	Name       string  `json:"name"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// MatchedItem combines a NormalizedItem with its resolved product/unit matches and conversion factor.
type MatchedItem struct {
	NormalizedItem
	ProductStatus      string         `json:"productStatus"`
	MatchedProductID   int64          `json:"matchedProductId"`
	ProductConfidence  float64        `json:"productConfidence"`
	ProductMatchSource string         `json:"productMatchSource,omitempty"`
	ProductMatchReason string         `json:"productMatchReason"`
	Alternatives       []ProductMatch `json:"alternatives"`
	MatchedUnitID      int64          `json:"matchedUnitId"`
	MatchedUnitName    string         `json:"matchedUnitName,omitempty"`
	ConversionFactor   float64        `json:"conversionFactor"`
	ConversionFromMem  bool           `json:"conversionFromMemory"`
}

// DuplicateAlert flags an existing purchase in the target DB that appears to match this receipt.
type DuplicateAlert struct {
	PurchaseID    int64   `json:"purchaseId"`
	InvoiceNumber string  `json:"invoiceNumber"`
	PurchaseDate  string  `json:"purchaseDate"`
	TotalAmount   float64 `json:"totalAmount"`
	Reason        string  `json:"reason"`
}

// MatchResult is the complete review payload returned to the companion UI.
type MatchResult struct {
	Receipt    NormalizedReceipt   `json:"receipt"`
	Supplier   SupplierMatchResult `json:"supplier"`
	Items      []MatchedItem       `json:"items"`
	Duplicates []DuplicateAlert    `json:"duplicates"`
}

var unitSynonymToAbbrev = map[string]string{
	"und": "und", "un": "und", "u": "und", "unidad": "und", "unidades": "und", "ud": "und",
	"cj": "cj", "caja": "cj", "cajas": "cj",
	"kg": "kg", "kilo": "kg", "kilos": "kg", "kilogramo": "kg", "kilogramos": "kg",
	"jr": "jr", "jarra": "jr", "jarras": "jr",
	"vs": "vs", "vaso": "vs", "vasos": "vs",
	"lb": "lb", "libra": "lb", "libras": "lb",
	"bl": "bl", "bulto": "bl", "bultos": "bl",
	"paq": "paq", "pq": "paq", "paquete": "paq", "paquetes": "paq", "bolsa": "paq", "bolsas": "paq", "bolsay": "paq",
	"g": "g", "gr": "g", "gramo": "g", "gramos": "g",
	"ml": "ml", "mililitro": "ml", "mililitros": "ml",
	"lt": "lt", "l": "lt", "litro": "lt", "litros": "lt",
}

// MatchReceipt matches a normalized receipt against the live catalog snapshot and local memory (fuzzy-only).
func MatchReceipt(norm NormalizedReceipt, catalog CatalogSnapshot, mem MemoryData) MatchResult {
	return MatchReceiptWithContext(norm, catalog, mem, nil)
}

// MatchReceiptWithContext matches a normalized receipt using hybrid weighted scoring combining
// learned aliases, fuzzy similarity, optional semantic embeddings, supplier history, and unit compatibility.
func MatchReceiptWithContext(norm NormalizedReceipt, catalog CatalogSnapshot, mem MemoryData, sem *SemanticContext) MatchResult {
	// Build combined item text hint to help disambiguate suppliers sharing a NIT (e.g. ARARY SAS).
	itemHintParts := make([]string, 0, len(norm.Items))
	for _, it := range norm.Items {
		if it.CleanDescription != "" {
			itemHintParts = append(itemHintParts, it.CleanDescription)
		}
	}
	itemHint := NormalizeText(strings.Join(itemHintParts, " "))

	supMatch := matchSupplier(norm, itemHint, catalog.Suppliers, mem)
	now := time.Now().UTC()
	matchedItems := make([]MatchedItem, 0, len(norm.Items))
	for i, it := range norm.Items {
		var itemVec []float32
		if sem != nil && i < len(sem.ItemVectors) {
			itemVec = sem.ItemVectors[i]
		}
		mi := matchItem(it, supMatch.MatchedID, catalog.Products, catalog.UnitsOfMeasure, mem, sem, itemVec, now)
		matchedItems = append(matchedItems, mi)
	}

	dups := detectDuplicates(supMatch.MatchedID, norm, catalog.Purchases)

	return MatchResult{
		Receipt:    norm,
		Supplier:   supMatch,
		Items:      matchedItems,
		Duplicates: dups,
	}
}

func matchSupplier(norm NormalizedReceipt, itemHint string, suppliers []models.Supplier, mem MemoryData) SupplierMatchResult {
	res := SupplierMatchResult{
		Status:       MatchStatusCandidate,
		Alternatives: make([]SupplierMatch, 0, 5),
	}
	if len(suppliers) == 0 {
		res.Reason = "No suppliers available in catalog"
		return res
	}

	recTaxDigits := NormalizeDigits(norm.SupplierTaxID)
	recPhoneDigits := NormalizeDigits(norm.SupplierPhone)
	recName := NormalizeText(norm.SupplierName)

	learnedSupID, learnedScore, learnedReason := lookupSupplierAlias(recName, recTaxDigits, mem.SupplierAliases)

	scored := make([]SupplierMatch, 0, len(suppliers))
	for _, s := range suppliers {
		var bestScore float64
		var reason string

		// 0. Learned supplier alias (exact OCR name, exact NIT, or high-confidence fuzzy alias).
		if learnedSupID > 0 && s.ID == learnedSupID && learnedScore > bestScore {
			bestScore = learnedScore
			reason = learnedReason
		}

		// 1. NIT / TaxID matching (including 9-digit Colombian NIT base without check digit).
		if recTaxDigits != "" && s.TaxID != nil {
			supTaxDigits := NormalizeDigits(*s.TaxID)
			if supTaxDigits != "" && (recTaxDigits == supTaxDigits || nitBaseMatch(recTaxDigits, supTaxDigits)) {
				score := 0.86
				nitReason := "NIT match"
				// Boost by company name & supplier description overlap to disambiguate shared NITs.
				nameSim := fuzzyScore(recName, NormalizeText(s.CompanyName))
				descSim := tokenOverlap(itemHint+" "+recName, NormalizeText(deref(s.Description)))
				score = math.Min(0.99, score+0.08*nameSim+0.05*descSim)
				if nameSim > 0.5 || descSim > 0.2 {
					nitReason = "NIT + name/catalog match"
				}
				if score > bestScore {
					bestScore = score
					reason = nitReason
				}
			}
		}

		// 2. Phone matching (Colombian 7-10 digit phone numbers).
		if recPhoneDigits != "" && s.Phone != nil {
			if phoneOverlap(recPhoneDigits, *s.Phone) {
				score := 0.85
				if recName != "" {
					score = math.Min(0.96, score+0.10*fuzzyScore(recName, NormalizeText(s.CompanyName)))
				}
				if score > bestScore {
					bestScore = score
					reason = "Phone match"
				}
			}
		}

		// 3. Company name fuzzy match.
		if recName != "" {
			if sim := fuzzyScore(recName, NormalizeText(s.CompanyName)); sim > bestScore {
				bestScore = sim
				reason = "Company name similarity"
			}
			// 4. Contact name match (e.g. "YUDYS ARROYO" -> "la coste").
			if s.ContactName != nil {
				if sim := fuzzyScore(recName, NormalizeText(*s.ContactName)); sim > bestScore {
					bestScore = sim
					reason = "Contact name match"
				}
			}
		}

		if bestScore >= 0.35 {
			scored = append(scored, SupplierMatch{
				SupplierID:  s.ID,
				CompanyName: s.CompanyName,
				TaxID:       deref(s.TaxID),
				Confidence:  roundCurrency(bestScore),
				Reason:      reason,
			})
		}
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].Confidence == scored[j].Confidence {
			return scored[i].SupplierID < scored[j].SupplierID
		}
		return scored[i].Confidence > scored[j].Confidence
	})

	if len(scored) > 5 {
		scored = scored[:5]
	}
	res.Alternatives = scored

	if len(scored) == 0 {
		res.Reason = "No matching supplier found — candidate to create"
		return res
	}

	top := scored[0]
	res.MatchedID = top.SupplierID
	res.Confidence = top.Confidence
	res.Reason = top.Reason
	switch {
	case top.Confidence >= 0.80:
		res.Status = MatchStatusMatched
	case top.Confidence >= 0.55:
		res.Status = MatchStatusSuggested
	default:
		res.Status = MatchStatusCandidate
		res.MatchedID = 0
	}
	return res
}

func matchItem(it NormalizedItem, supplierID int64, products []models.Product, units []models.UnitOfMeasure, mem MemoryData, sem *SemanticContext, itemVec []float32, now time.Time) MatchedItem {
	out := MatchedItem{
		NormalizedItem:   it,
		ProductStatus:    MatchStatusCandidate,
		Alternatives:     make([]ProductMatch, 0, 5),
		ConversionFactor: 1.0,
	}

	synonyms := mem.Synonyms
	if synonyms == nil {
		synonyms = DefaultSynonyms()
	}

	normDesc := NormalizeText(it.CleanDescription)
	expandedDesc := ExpandSynonyms(it.CleanDescription, synonyms)
	supKey := ""
	if supplierID > 0 {
		supKey = strconv.FormatInt(supplierID, 10)
	}

	productByID := make(map[int64]models.Product, len(products))
	for _, p := range products {
		productByID[p.ID] = p
	}

	// 1. Exact supplier-scoped alias (highest priority: same text can mean different products per supplier).
	if normDesc != "" && supKey != "" && mem.SupplierProductAliases != nil {
		if supAliases := mem.SupplierProductAliases[supKey]; supAliases != nil {
			if pid, ok := supAliases[normDesc]; ok {
				if p, exists := productByID[pid]; exists {
					out.ProductStatus = MatchStatusMatched
					out.MatchedProductID = p.ID
					out.ProductConfidence = 1.0
					out.ProductMatchSource = MatchSourceMemory
					out.ProductMatchReason = "Remembered supplier alias"
					out.Alternatives = append(out.Alternatives, ProductMatch{
						ProductID:  p.ID,
						Name:       p.Name,
						Confidence: 1.0,
						Reason:     "Remembered supplier alias",
					})
				}
			}
		}
	}

	// 2. Exact global alias fallback.
	if out.MatchedProductID == 0 && normDesc != "" && mem.ProductAliases != nil {
		if pid, ok := mem.ProductAliases[normDesc]; ok {
			if p, exists := productByID[pid]; exists {
				out.ProductStatus = MatchStatusMatched
				out.MatchedProductID = p.ID
				out.ProductConfidence = 0.98
				out.ProductMatchSource = MatchSourceMemory
				out.ProductMatchReason = "Remembered local alias"
				out.Alternatives = append(out.Alternatives, ProductMatch{
					ProductID:  p.ID,
					Name:       p.Name,
					Confidence: 0.98,
					Reason:     "Remembered local alias",
				})
			}
		}
	}

	// 3. Fuzzy memory lookup (supplier-scoped first, then global) for near-identical OCR typos.
	if out.MatchedProductID == 0 && len(normDesc) >= 5 {
		if pid, score, reason := lookupFuzzyProductAlias(normDesc, expandedDesc, supKey, mem, synonyms, productByID); pid > 0 {
			p := productByID[pid]
			out.MatchedProductID = p.ID
			out.ProductConfidence = roundCurrency(score)
			out.ProductMatchSource = MatchSourceMemory
			out.ProductMatchReason = reason
			if score >= 0.86 {
				out.ProductStatus = MatchStatusMatched
			} else {
				out.ProductStatus = MatchStatusSuggested
			}
			out.Alternatives = append(out.Alternatives, ProductMatch{
				ProductID:  p.ID,
				Name:       p.Name,
				Confidence: out.ProductConfidence,
				Reason:     reason,
			})
		}
	}

	// 4. Hybrid weighted scoring: fuzzy + calibrated semantic + supplier history + unit compatibility.
	if out.MatchedProductID == 0 && normDesc != "" {
		var supHist map[string]SupplierProductStat
		if supKey != "" && mem.SupplierHistory != nil {
			supHist = mem.SupplierHistory[supKey]
		}
		extractedUnitID := resolveExplicitUnitID(it.RawUnit, it.CleanDescription, units)
		hasSemantic := sem != nil && len(itemVec) > 0 && len(sem.ProductVectors) > 0

		type rankedCandidate struct {
			match     ProductMatch
			source    string
			rankScore float64
		}
		ranked := make([]rankedCandidate, 0, len(products))
		for _, p := range products {
			normProdName := NormalizeText(p.Name)
			expProdName := ExpandSynonyms(p.Name, synonyms)
			nameSim := math.Max(fuzzyScore(normDesc, normProdName), fuzzyScore(expandedDesc, expProdName))

			descSim := 0.0
			if p.Description != nil && strings.TrimSpace(*p.Description) != "" {
				normProdDesc := NormalizeText(*p.Description)
				expProdDesc := ExpandSynonyms(*p.Description, synonyms)
				descSim = math.Max(fuzzyScore(normDesc, normProdDesc), fuzzyScore(expandedDesc, expProdDesc)) * 0.92
			}

			fuzzySim := math.Max(nameSim, descSim)
			numCompat := numericTokensCompatible(normDesc, normProdName)
			if !numCompat {
				// Prevent SKU size collisions (e.g. "Vaso 5 blanco" vs "Vaso 7 blanco") from false-matching.
				fuzzySim *= 0.65
			}
			reason := "Product name similarity"
			source := MatchSourceFuzzy
			if descSim > nameSim {
				reason = "Product description similarity"
			}

			base := fuzzySim
			rawCos := 0.0
			if hasSemantic {
				if pVec, ok := sem.ProductVectors[p.ID]; ok && len(pVec) > 0 {
					rawCos = CosineSimilarity(itemVec, pVec)
					calSem := calibrateSemanticScore(rawCos, sem.Model)
					if !numCompat {
						calSem *= 0.25
					}
					if calSem > 0 {
						weighted := 0.52*fuzzySim + 0.48*calSem
						switch {
						case fuzzySim >= 0.78:
							// Preserve strong exact/synonym lexical matches while letting semantic reinforce them.
							base = math.Max(weighted, fuzzySim)
						case calSem >= 0.42 && numCompat:
							// Allow true semantic synonyms with low character overlap (e.g. "palta" <-> "aguacate") to surface.
							base = math.Max(weighted, 0.85*calSem)
						default:
							base = math.Max(weighted, fuzzySim)
						}
						if calSem >= 0.42 && calSem > fuzzySim {
							source = MatchSourceSemantic
							if fuzzySim >= 0.35 {
								reason = "Hybrid semantic + fuzzy match"
							} else {
								reason = "Semantic similarity match"
							}
						}
					}
				}
			}

			best := base
			if supHist != nil && base >= 0.28 {
				if stat, ok := supHist[strconv.FormatInt(p.ID, 10)]; ok && stat.Count > 0 {
					if boost := supplierHistoryBoost(stat, now); boost > 0 {
						best = math.Min(0.97, best+boost)
						reason = "Product similarity + supplier history"
					}
				}
			}
			if extractedUnitID > 0 && p.UnitOfMeasureID == extractedUnitID && base >= 0.30 {
				best = math.Min(0.97, best+0.05)
			}

			// Retain top-5 candidates for downstream LLM re-ranking even when calibrated confidence
			// is below the direct match threshold (e.g. conceptual paraphrases below cosine floor).
			rankScore := best
			if hasSemantic && numCompat && rawCos > 0.25 {
				// Use raw semantic cosine strictly as a secondary ranking key when best is low.
				semRank := rawCos * 0.34
				if semRank > rankScore {
					rankScore = semRank
				}
			}
			if best >= 0.35 || rankScore >= 0.12 {
				ranked = append(ranked, rankedCandidate{
					match: ProductMatch{
						ProductID:  p.ID,
						Name:       p.Name,
						Confidence: roundCurrency(best),
						Reason:     reason,
					},
					source:    source,
					rankScore: rankScore,
				})
			}
		}
		sort.Slice(ranked, func(i, j int) bool {
			if ranked[i].rankScore == ranked[j].rankScore {
				return ranked[i].match.ProductID < ranked[j].match.ProductID
			}
			return ranked[i].rankScore > ranked[j].rankScore
		})
		if len(ranked) > 5 {
			ranked = ranked[:5]
		}
		scored := make([]ProductMatch, len(ranked))
		for i, rc := range ranked {
			scored[i] = rc.match
		}
		out.Alternatives = scored
		if len(ranked) > 0 && ranked[0].match.Confidence >= 0.35 {
			top := ranked[0]
			out.ProductConfidence = top.match.Confidence
			out.ProductMatchReason = top.match.Reason
			out.ProductMatchSource = top.source
			switch {
			case top.match.Confidence >= 0.78:
				out.ProductStatus = MatchStatusMatched
				out.MatchedProductID = top.match.ProductID
			case top.match.Confidence >= 0.48:
				out.ProductStatus = MatchStatusSuggested
				out.MatchedProductID = top.match.ProductID
			default:
				out.ProductStatus = MatchStatusCandidate
			}
		} else {
			out.ProductMatchReason = "No matching product found — candidate to create"
		}
	}

	// 3. Match purchase unit of measure.
	unitID, unitName := matchUnitOfMeasure(it.RawUnit, it.CleanDescription, out.MatchedProductID, products, units)
	out.MatchedUnitID = unitID
	out.MatchedUnitName = unitName

	// 4. Recall conversion factor from local memory for (productId, unitId).
	if out.MatchedProductID > 0 && out.MatchedUnitID > 0 && mem.ConversionFactors != nil {
		if factor, ok := mem.ConversionFactors[ConversionKey(out.MatchedProductID, out.MatchedUnitID)]; ok && factor > 0 {
			out.ConversionFactor = factor
			out.ConversionFromMem = true
		}
	}

	return out
}

func matchUnitOfMeasure(rawUnit, cleanDesc string, matchedProductID int64, products []models.Product, units []models.UnitOfMeasure) (int64, string) {
	// Try rawUnit first, then inspect tokens inside description (e.g. "bolsa Bananas" -> paq).
	targetAbbrev := ""
	if normU := NormalizeText(rawUnit); normU != "" {
		if mapped, ok := unitSynonymToAbbrev[normU]; ok {
			targetAbbrev = mapped
		}
	}
	if targetAbbrev == "" && cleanDesc != "" {
		for _, tok := range strings.Fields(NormalizeText(cleanDesc)) {
			if mapped, ok := unitSynonymToAbbrev[tok]; ok && mapped != "und" {
				targetAbbrev = mapped
				break
			}
		}
	}

	if targetAbbrev != "" {
		for _, u := range units {
			if strings.EqualFold(u.Abbreviation, targetAbbrev) || strings.EqualFold(NormalizeText(u.Name), targetAbbrev) {
				return u.ID, u.Name
			}
		}
	}

	// Fall back to the matched product's default unit of measure.
	if matchedProductID > 0 {
		for _, p := range products {
			if p.ID == matchedProductID {
				for _, u := range units {
					if u.ID == p.UnitOfMeasureID {
						return u.ID, u.Name
					}
				}
				return p.UnitOfMeasureID, ""
			}
		}
	}

	// Default to first available unit (typically "Unidad").
	if len(units) > 0 {
		return units[0].ID, units[0].Name
	}
	return 0, ""
}

func detectDuplicates(supplierID int64, norm NormalizedReceipt, purchases []models.Purchase) []DuplicateAlert {
	alerts := make([]DuplicateAlert, 0, 2)
	if supplierID <= 0 || len(purchases) == 0 {
		return alerts
	}
	invNorm := NormalizeText(norm.InvoiceNumber)

	for _, p := range purchases {
		if p.SupplierID != supplierID {
			continue
		}
		pInv := ""
		if p.InvoiceNumber != nil {
			pInv = strings.TrimSpace(*p.InvoiceNumber)
		}
		pDate := p.PurchaseDate.Format("2006-01-02")

		if invNorm != "" && pInv != "" && NormalizeText(pInv) == invNorm {
			alerts = append(alerts, DuplicateAlert{
				PurchaseID:    p.ID,
				InvoiceNumber: pInv,
				PurchaseDate:  pDate,
				TotalAmount:   p.TotalAmount,
				Reason:        "Same supplier and invoice number already exists",
			})
			continue
		}
		if norm.PurchaseDate != "" && pDate == norm.PurchaseDate && norm.EffectiveTotal > 0 && math.Abs(p.TotalAmount-norm.EffectiveTotal) <= 1.0 {
			alerts = append(alerts, DuplicateAlert{
				PurchaseID:    p.ID,
				InvoiceNumber: pInv,
				PurchaseDate:  pDate,
				TotalAmount:   p.TotalAmount,
				Reason:        "Same supplier, date, and total amount already exists",
			})
		}
	}
	return alerts
}

func nitBaseMatch(a, b string) bool {
	if len(a) < 8 || len(b) < 8 {
		return false
	}
	// Colombian NITs are 9 digits + optional 1 check digit.
	if len(a) == len(b)+1 && strings.HasPrefix(a, b) {
		return true
	}
	if len(b) == len(a)+1 && strings.HasPrefix(b, a) {
		return true
	}
	return false
}

func phoneOverlap(recDigits, supPhone string) bool {
	if len(recDigits) < 7 {
		return false
	}
	// Suppliers may store comma/dash-separated phone lists (e.g. "5609050 - 3618675").
	parts := strings.FieldsFunc(supPhone, func(r rune) bool {
		return r == ',' || r == '-' || r == '/' || r == ';'
	})
	for _, p := range parts {
		d := NormalizeDigits(p)
		if len(d) < 7 {
			continue
		}
		if strings.Contains(recDigits, d) || strings.Contains(d, recDigits) {
			return true
		}
	}
	// Fallback: compare full digits if no delimiter matched.
	full := NormalizeDigits(supPhone)
	return len(full) >= 7 && (strings.Contains(recDigits, full) || strings.Contains(full, recDigits))
}

// fuzzyScore blends normalized substring containment, token overlap, and Levenshtein similarity into [0, 1].
func fuzzyScore(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1.0
	}

	var score float64
	if strings.Contains(a, b) || strings.Contains(b, a) {
		shorter := float64(minInt(len(a), len(b)))
		longer := float64(maxInt(len(a), len(b)))
		if shorter >= 4 {
			score = math.Max(score, 0.72+0.25*(shorter/longer))
		}
	}

	tokScore := tokenOverlap(a, b)
	score = math.Max(score, tokScore)

	lev := levenshteinSimilarity(a, b)
	score = math.Max(score, lev)
	return math.Min(1.0, score)
}

func tokenOverlap(a, b string) float64 {
	ta := strings.Fields(a)
	tb := strings.Fields(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	setA := make(map[string]struct{}, len(ta))
	for _, t := range ta {
		if len(t) >= 2 || isAllDigits(t) {
			setA[t] = struct{}{}
		}
	}
	setB := make(map[string]struct{}, len(tb))
	for _, t := range tb {
		if len(t) >= 2 || isAllDigits(t) {
			setB[t] = struct{}{}
		}
	}
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}

	var matched float64
	for wb := range setB {
		if _, ok := setA[wb]; ok {
			matched += 1.0
			continue
		}
		// Partial fuzzy or prefix token match (e.g. "bananas" vs "banano", "plat" vs "platano").
		bestTok := 0.0
		for wa := range setA {
			if sim := levenshteinSimilarity(wa, wb); sim >= 0.68 && sim > bestTok {
				bestTok = sim
			}
			if pSim := tokenPrefixScore(wa, wb); pSim > bestTok {
				bestTok = pSim
			}
		}
		matched += bestTok
	}

	minLen := float64(minInt(len(setA), len(setB)))
	union := float64(len(setA)+len(setB)) - matched
	if union <= 0 {
		return 1.0
	}
	jaccard := matched / union
	coverage := matched / minLen
	return 0.55*coverage + 0.45*jaccard
}

func levenshteinSimilarity(a, b string) float64 {
	ra := []rune(a)
	rb := []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 || lb == 0 {
		return 0
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			curr[j] = minInt(del, minInt(ins, sub))
		}
		prev, curr = curr, prev
	}
	dist := prev[lb]
	maxLen := maxInt(la, lb)
	return 1.0 - float64(dist)/float64(maxLen)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func tokenPrefixScore(a, b string) float64 {
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(short) < 3 || len(short) >= len(long) {
		return 0
	}
	if !strings.HasPrefix(long, short) {
		return 0
	}
	if len(short) >= 4 {
		return 0.85
	}
	return 0.78
}

func lookupSupplierAlias(recName, recTaxDigits string, aliases map[string]int64) (int64, float64, string) {
	if len(aliases) == 0 {
		return 0, 0, ""
	}
	if len(recTaxDigits) >= 7 {
		if id, ok := aliases[SupplierNITAliasKey(recTaxDigits)]; ok && id > 0 {
			return id, 0.97, "Learned supplier NIT alias"
		}
	}
	if recName != "" {
		if id, ok := aliases[recName]; ok && id > 0 {
			return id, 0.95, "Learned supplier alias"
		}
		if len(recName) >= 4 {
			var bestID int64
			var bestSim float64
			for k, id := range aliases {
				if strings.HasPrefix(k, "nit:") || len(k) < 4 || id <= 0 {
					continue
				}
				if sim := fuzzyScore(recName, k); sim >= 0.85 && sim > bestSim {
					bestSim = sim
					bestID = id
				}
			}
			if bestID > 0 {
				return bestID, math.Min(0.92, bestSim), "Fuzzy learned supplier alias"
			}
		}
	}
	return 0, 0, ""
}

func lookupFuzzyProductAlias(normDesc, expandedDesc, supKey string, mem MemoryData, synonyms map[string]string, productByID map[int64]models.Product) (int64, float64, string) {
	searchMap := func(aliases map[string]int64, threshold float64, reason string) (int64, float64, string) {
		if len(aliases) == 0 {
			return 0, 0, ""
		}
		var bestID int64
		var bestSim float64
		for key, pid := range aliases {
			if len(key) < 5 {
				continue
			}
			if _, exists := productByID[pid]; !exists {
				continue
			}
			if !numericTokensCompatible(normDesc, key) {
				continue
			}
			expKey := ExpandSynonyms(key, synonyms)
			sim := math.Max(fuzzyScore(normDesc, key), fuzzyScore(expandedDesc, expKey))
			if sim >= threshold && (sim > bestSim || (sim == bestSim && pid < bestID)) {
				bestSim = sim
				bestID = pid
			}
		}
		if bestID > 0 {
			return bestID, math.Min(0.95, bestSim), reason
		}
		return 0, 0, ""
	}

	if supKey != "" && mem.SupplierProductAliases != nil {
		if id, sc, rsn := searchMap(mem.SupplierProductAliases[supKey], 0.82, "Fuzzy supplier alias"); id > 0 {
			return id, sc, rsn
		}
	}
	return searchMap(mem.ProductAliases, 0.85, "Fuzzy local alias")
}

// numericTokensCompatible blocks fuzzy-alias collisions between size/variant SKUs whose
// standalone numeric tokens conflict (e.g. "vaso 5 blanco pau 50" vs "vaso 7 blanco pau 50").
func numericTokensCompatible(a, b string) bool {
	numsA := extractStandaloneNumbers(a)
	numsB := extractStandaloneNumbers(b)
	if len(numsA) == 0 || len(numsB) == 0 {
		return true
	}
	// Every standalone number in the smaller set must appear in the larger set, and equal-sized
	// sets must match identically so shared pack counts (e.g. "50") cannot mask size conflicts ("5" vs "7").
	small, large := numsA, numsB
	if len(small) > len(large) {
		small, large = large, small
	}
	for n := range small {
		if _, ok := large[n]; !ok {
			return false
		}
	}
	return true
}

func extractStandaloneNumbers(s string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, tok := range strings.Fields(s) {
		if isAllDigits(tok) {
			out[tok] = struct{}{}
		}
	}
	return out
}

func isAllDigits(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func supplierHistoryBoost(stat SupplierProductStat, now time.Time) float64 {
	if stat.Count <= 0 {
		return 0
	}
	freq := math.Min(1.0, math.Log1p(float64(stat.Count))/math.Log1p(10.0))
	recency := 0.75
	if !stat.LastSeen.IsZero() {
		days := math.Max(0, now.Sub(stat.LastSeen).Hours()/24.0)
		recency = 0.5 + 0.5*math.Exp(-days/90.0)
	}
	return 0.14 * freq * recency
}

// calibrateSemanticScore rescales raw embedding cosine similarity into [0, 1] using
// empirically measured per-model noise floors so unrelated products score 0.0.
func calibrateSemanticScore(rawCos float64, model string) float64 {
	floor, ceil := 0.45, 0.85
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "qwen3-embedding"):
		// Measured on RTX 3070: unrelated Spanish products ~0.57-0.64, true synonyms ~0.68-0.84.
		floor, ceil = 0.65, 0.86
	case strings.Contains(m, "bge-m3"):
		// Measured on RTX 3070: unrelated Spanish products ~0.37-0.44, true synonyms ~0.51-0.74.
		floor, ceil = 0.44, 0.72
	}
	if rawCos <= floor {
		return 0
	}
	if rawCos >= ceil {
		return 1.0
	}
	return (rawCos - floor) / (ceil - floor)
}

func resolveExplicitUnitID(rawUnit, cleanDesc string, units []models.UnitOfMeasure) int64 {
	if len(units) == 0 {
		return 0
	}
	targetAbbrev := ""
	if normU := NormalizeText(rawUnit); normU != "" {
		if mapped, ok := unitSynonymToAbbrev[normU]; ok {
			targetAbbrev = mapped
		}
	}
	if targetAbbrev == "" && cleanDesc != "" {
		for _, tok := range strings.Fields(NormalizeText(cleanDesc)) {
			if mapped, ok := unitSynonymToAbbrev[tok]; ok && mapped != "und" {
				targetAbbrev = mapped
				break
			}
		}
	}
	if targetAbbrev == "" {
		return 0
	}
	for _, u := range units {
		if strings.EqualFold(u.Abbreviation, targetAbbrev) || strings.EqualFold(NormalizeText(u.Name), targetAbbrev) {
			return u.ID
		}
	}
	return 0
}
