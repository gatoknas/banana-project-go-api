package receiptscanner

import (
	"context"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Memory evaluation modes supported by EvaluateDataset.
const (
	EvalMemoryCold   = "cold"
	EvalMemoryOnline = "online"
	EvalMemoryFile   = "file"
)

// EvalConfig controls how EvaluateDataset replays golden receipt samples.
type EvalConfig struct {
	SkipExtract bool
	MemoryMode  string
	InitialMem  MemoryData
	ModelName   string
	Embedder    Embedder
	EmbedCache  *EmbeddingCache
	Reranker    Reranker
	NowFunc     func() time.Time
}

// ItemEvalResult captures the line-level product mapping outcome for one ground-truth item.
type ItemEvalResult struct {
	TruthIndex          int     `json:"truthIndex"`
	PredIndex           int     `json:"predIndex"`
	TruthRawDescription string  `json:"truthRawDescription"`
	TruthProductID      int64   `json:"truthProductId"`
	TruthProductName    string  `json:"truthProductName,omitempty"`
	PredRawDescription  string  `json:"predRawDescription,omitempty"`
	PredProductID       int64   `json:"predProductId"`
	PredProductName     string  `json:"predProductName,omitempty"`
	PredStatus          string  `json:"predStatus"`
	PredConfidence      float64 `json:"predConfidence"`
	PredReason          string  `json:"predReason,omitempty"`
	Top1Hit             bool    `json:"top1Hit"`
	Top5Hit             bool    `json:"top5Hit"`
	FalseConfident      bool    `json:"falseConfident"`
	Aligned             bool    `json:"aligned"`
}

// SampleEvalResult captures evaluation outcomes for a single golden receipt sample.
type SampleEvalResult struct {
	SampleID            string           `json:"sampleId"`
	PurchaseID          int64            `json:"purchaseId"`
	Error               string           `json:"error,omitempty"`
	LatencySeconds      float64          `json:"latencySeconds"`
	StoredExtractSec    float64          `json:"storedExtractSeconds,omitempty"`
	TruthSupplierID     int64            `json:"truthSupplierId"`
	PredSupplierID      int64            `json:"predSupplierId"`
	PredSupplierStatus  string           `json:"predSupplierStatus"`
	SupplierCorrect     bool             `json:"supplierCorrect"`
	TruthLineCount      int              `json:"truthLineCount"`
	PredLineCount       int              `json:"predLineCount"`
	LineCountExact      bool             `json:"lineCountExact"`
	LineCountDelta      int              `json:"lineCountDelta"`
	ProductTop1Correct  int              `json:"productTop1Correct"`
	ProductTop5Correct  int              `json:"productTop5Correct"`
	FalseConfidentCount int              `json:"falseConfidentCount"`
	Items               []ItemEvalResult `json:"items"`
}

// EvalSummary aggregates accuracy and latency metrics across all evaluated samples.
type EvalSummary struct {
	ProductItemsTotal   int     `json:"productItemsTotal"`
	ProductTop1Correct  int     `json:"productTop1Correct"`
	ProductTop1Accuracy float64 `json:"productTop1Accuracy"`
	ProductTop5Correct  int     `json:"productTop5Correct"`
	ProductTop5Recall   float64 `json:"productTop5Recall"`
	FalseConfidentCount int     `json:"falseConfidentCount"`
	FalseConfidentRate  float64 `json:"falseConfidentRate"`
	SupplierTotal       int     `json:"supplierTotal"`
	SupplierCorrect     int     `json:"supplierCorrect"`
	SupplierAccuracy    float64 `json:"supplierAccuracy"`
	LineCountExact      int     `json:"lineCountExact"`
	LineCountAccuracy   float64 `json:"lineCountAccuracy"`
	AvgLineCountDelta   float64 `json:"avgLineCountDelta"`
	LatencyP50Seconds   float64 `json:"latencyP50Seconds"`
	LatencyP95Seconds   float64 `json:"latencyP95Seconds"`
	StoredExtractP50Sec float64 `json:"storedExtractP50Seconds,omitempty"`
	StoredExtractP95Sec float64 `json:"storedExtractP95Seconds,omitempty"`
}

// EvalReport is the full structured evaluation output produced by scanner-eval.
type EvalReport struct {
	GeneratedAt   time.Time          `json:"generatedAt"`
	Mode          string             `json:"mode"`
	MemoryMode    string             `json:"memoryMode"`
	Model         string             `json:"model,omitempty"`
	EmbedModel    string             `json:"embedModel,omitempty"`
	RerankModel   string             `json:"rerankModel,omitempty"`
	SamplesTotal  int                `json:"samplesTotal"`
	SamplesFailed int                `json:"samplesFailed"`
	Summary       EvalSummary        `json:"summary"`
	Samples       []SampleEvalResult `json:"samples"`
}

// EvaluateDataset replays loaded golden samples through the receipt extraction (optional)
// and matching pipeline and calculates product, supplier, line-count, and latency metrics.
func EvaluateDataset(ctx context.Context, samples []LoadedSample, catalog CatalogSnapshot, extractor Extractor, cfg EvalConfig) EvalReport {
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	memMode := cfg.MemoryMode
	if memMode == "" {
		memMode = EvalMemoryCold
	}
	mode := "full"
	if cfg.SkipExtract {
		mode = "skip-extract"
	}

	embedModel := ""
	if cfg.Embedder != nil {
		embedModel = cfg.Embedder.Model()
	}
	rerankModel := ""
	if cfg.Reranker != nil {
		rerankModel = cfg.Reranker.Model()
	}

	report := EvalReport{
		GeneratedAt:  nowFn().UTC(),
		Mode:         mode,
		MemoryMode:   memMode,
		Model:        cfg.ModelName,
		EmbedModel:   embedModel,
		RerankModel:  rerankModel,
		SamplesTotal: len(samples),
		Samples:      make([]SampleEvalResult, 0, len(samples)),
	}

	productNames := make(map[int64]string, len(catalog.Products))
	for _, p := range catalog.Products {
		productNames[p.ID] = p.Name
	}

	curMem := cloneMemoryData(cfg.InitialMem)
	if memMode == EvalMemoryCold {
		curMem = newEmptyMemoryData()
		curMem.Synonyms = cfg.InitialMem.Synonyms
	}

	latencies := make([]float64, 0, len(samples))
	storedLatencies := make([]float64, 0, len(samples))
	totalLineDelta := 0
	evaluatedCount := 0

	for _, ls := range samples {
		s := ls.Sample
		sr := SampleEvalResult{
			SampleID:         s.ID,
			PurchaseID:       s.PurchaseID,
			StoredExtractSec: s.ExtractMeta.WallSeconds,
			TruthSupplierID:  s.Confirmed.SupplierID,
			TruthLineCount:   len(s.Confirmed.Items),
			Items:            make([]ItemEvalResult, 0, len(s.Confirmed.Items)),
		}
		if s.ExtractMeta.WallSeconds > 0 {
			storedLatencies = append(storedLatencies, s.ExtractMeta.WallSeconds)
		}

		start := time.Now()
		raw := s.RawExtraction

		if !cfg.SkipExtract {
			if extractor == nil {
				sr.Error = "extractor is nil in full evaluation mode"
				report.SamplesFailed++
				report.Samples = append(report.Samples, sr)
				continue
			}
			if ls.ImagePath == "" {
				sr.Error = "sample has no image file"
				report.SamplesFailed++
				report.Samples = append(report.Samples, sr)
				continue
			}
			imgBytes, err := os.ReadFile(ls.ImagePath)
			if err != nil {
				sr.Error = fmt.Sprintf("failed to read sample image: %v", err)
				report.SamplesFailed++
				report.Samples = append(report.Samples, sr)
				continue
			}
			opts := s.ExtractOpts
			if opts.MaxEdgePx <= 0 {
				opts.MaxEdgePx = DefaultMaxEdgePx
			}
			extracted, _, extErr := extractor.Extract(ctx, imgBytes, opts)
			if extErr != nil {
				sr.Error = fmt.Sprintf("extraction failed: %v", extErr)
				report.SamplesFailed++
				report.Samples = append(report.Samples, sr)
				continue
			}
			raw = extracted
		}

		refTime := s.SavedAt
		if refTime.IsZero() {
			refTime = nowFn().UTC()
		}
		norm := NormalizeAndValidate(raw, refTime)
		var semCtx *SemanticContext
		if cfg.Embedder != nil && len(catalog.Products) > 0 && len(norm.Items) > 0 {
			if built, embErr := BuildSemanticContext(ctx, cfg.Embedder, cfg.EmbedCache, norm, catalog.Products, curMem.Synonyms); embErr == nil {
				semCtx = built
			}
		}
		matched := MatchReceiptWithContext(norm, catalog, curMem, semCtx)
		if cfg.Reranker != nil && len(catalog.Products) > 0 && len(matched.Items) > 0 {
			_, _ = ApplyReranker(ctx, cfg.Reranker, &matched, catalog, curMem)
		}

		elapsed := time.Since(start).Seconds()
		sr.LatencySeconds = roundMetric(elapsed, 4)
		latencies = append(latencies, elapsed)
		evaluatedCount++

		sr.PredSupplierID = matched.Supplier.MatchedID
		sr.PredSupplierStatus = matched.Supplier.Status
		sr.SupplierCorrect = s.Confirmed.SupplierID > 0 && matched.Supplier.MatchedID == s.Confirmed.SupplierID
		if s.Confirmed.SupplierID > 0 {
			report.Summary.SupplierTotal++
			if sr.SupplierCorrect {
				report.Summary.SupplierCorrect++
			}
		}

		sr.PredLineCount = len(matched.Items)
		sr.LineCountDelta = intAbs(sr.PredLineCount - sr.TruthLineCount)
		sr.LineCountExact = sr.LineCountDelta == 0
		totalLineDelta += sr.LineCountDelta
		if sr.LineCountExact {
			report.Summary.LineCountExact++
		}

		alignment := alignEvalItems(s.Confirmed.Items, matched.Items)
		for tIdx, truth := range s.Confirmed.Items {
			ir := ItemEvalResult{
				TruthIndex:          tIdx,
				PredIndex:           -1,
				TruthRawDescription: truth.RawDescription,
				TruthProductID:      truth.ProductID,
				TruthProductName:    productNames[truth.ProductID],
			}
			if pIdx := alignment[tIdx]; pIdx >= 0 && pIdx < len(matched.Items) {
				pred := matched.Items[pIdx]
				ir.Aligned = true
				ir.PredIndex = pIdx
				ir.PredRawDescription = pred.RawDescription
				ir.PredProductID = pred.MatchedProductID
				ir.PredProductName = productNames[pred.MatchedProductID]
				ir.PredStatus = pred.ProductStatus
				ir.PredConfidence = pred.ProductConfidence
				ir.PredReason = pred.ProductMatchReason
				ir.Top1Hit = truth.ProductID > 0 && pred.MatchedProductID == truth.ProductID
				ir.Top5Hit = isTop5Hit(pred, truth.ProductID)
				ir.FalseConfident = pred.ProductStatus == MatchStatusMatched && pred.MatchedProductID != truth.ProductID
			}

			report.Summary.ProductItemsTotal++
			if ir.Top1Hit {
				sr.ProductTop1Correct++
				report.Summary.ProductTop1Correct++
			}
			if ir.Top5Hit {
				sr.ProductTop5Correct++
				report.Summary.ProductTop5Correct++
			}
			if ir.FalseConfident {
				sr.FalseConfidentCount++
				report.Summary.FalseConfidentCount++
			}
			sr.Items = append(sr.Items, ir)
		}

		report.Samples = append(report.Samples, sr)

		if memMode == EvalMemoryOnline {
			applySubmissionToMemory(&curMem, PurchaseMemoryInput{
				SupplierID:      s.Confirmed.SupplierID,
				RawSupplierName: raw.SupplierName,
				RawSupplierNIT:  raw.SupplierTaxID,
				PurchaseDate:    refTime,
				Items:           s.Confirmed.Items,
			})
		}
	}

	if report.Summary.ProductItemsTotal > 0 {
		total := float64(report.Summary.ProductItemsTotal)
		report.Summary.ProductTop1Accuracy = roundMetric(float64(report.Summary.ProductTop1Correct)/total, 4)
		report.Summary.ProductTop5Recall = roundMetric(float64(report.Summary.ProductTop5Correct)/total, 4)
		report.Summary.FalseConfidentRate = roundMetric(float64(report.Summary.FalseConfidentCount)/total, 4)
	}
	if report.Summary.SupplierTotal > 0 {
		report.Summary.SupplierAccuracy = roundMetric(float64(report.Summary.SupplierCorrect)/float64(report.Summary.SupplierTotal), 4)
	}
	if evaluatedCount > 0 {
		report.Summary.LineCountAccuracy = roundMetric(float64(report.Summary.LineCountExact)/float64(evaluatedCount), 4)
		report.Summary.AvgLineCountDelta = roundMetric(float64(totalLineDelta)/float64(evaluatedCount), 2)
	}
	report.Summary.LatencyP50Seconds = roundMetric(computePercentile(latencies, 50), 4)
	report.Summary.LatencyP95Seconds = roundMetric(computePercentile(latencies, 95), 4)
	if len(storedLatencies) > 0 {
		report.Summary.StoredExtractP50Sec = roundMetric(computePercentile(storedLatencies, 50), 2)
		report.Summary.StoredExtractP95Sec = roundMetric(computePercentile(storedLatencies, 95), 2)
	}

	return report
}

// FormatEvalTable formats an EvalReport as a readable console summary table.
func FormatEvalTable(report EvalReport, verbose bool) string {
	var b strings.Builder
	s := report.Summary
	evaluated := report.SamplesTotal - report.SamplesFailed

	fmt.Fprintf(&b, "=== Ayurami Scanner Evaluation Report ===\n")
	fmt.Fprintf(&b, "Mode: %s | Memory: %s", report.Mode, report.MemoryMode)
	if report.Model != "" {
		fmt.Fprintf(&b, " | Model: %s", report.Model)
	}
	if report.EmbedModel != "" {
		fmt.Fprintf(&b, " | Embed: %s", report.EmbedModel)
	}
	if report.RerankModel != "" {
		fmt.Fprintf(&b, " | Rerank: %s", report.RerankModel)
	}
	fmt.Fprintf(&b, "\nSamples: %d evaluated, %d failed (%d total)\n\n", evaluated, report.SamplesFailed, report.SamplesTotal)

	fmt.Fprintf(&b, "%-28s %12s %s\n", "METRIC", "VALUE", "DETAIL")
	fmt.Fprintf(&b, "%s\n", strings.Repeat("-", 68))
	fmt.Fprintf(&b, "%-28s %11.1f%% (%d/%d)\n", "Product Top-1 Accuracy", s.ProductTop1Accuracy*100, s.ProductTop1Correct, s.ProductItemsTotal)
	fmt.Fprintf(&b, "%-28s %11.1f%% (%d/%d)\n", "Product Top-5 Recall", s.ProductTop5Recall*100, s.ProductTop5Correct, s.ProductItemsTotal)
	fmt.Fprintf(&b, "%-28s %11.1f%% (%d/%d)\n", "False-Confident Match Rate", s.FalseConfidentRate*100, s.FalseConfidentCount, s.ProductItemsTotal)
	fmt.Fprintf(&b, "%-28s %11.1f%% (%d/%d)\n", "Supplier Accuracy", s.SupplierAccuracy*100, s.SupplierCorrect, s.SupplierTotal)
	fmt.Fprintf(&b, "%-28s %11.1f%% (%d/%d, avg delta %.2f)\n", "Line-Count Exact Match", s.LineCountAccuracy*100, s.LineCountExact, evaluated, s.AvgLineCountDelta)
	fmt.Fprintf(&b, "%-28s %10.3fs / %.3fs\n", "Latency p50 / p95", s.LatencyP50Seconds, s.LatencyP95Seconds)
	if s.StoredExtractP50Sec > 0 {
		fmt.Fprintf(&b, "%-28s %10.2fs / %.2fs\n", "Stored Extract p50 / p95", s.StoredExtractP50Sec, s.StoredExtractP95Sec)
	}

	if len(report.Samples) > 0 {
		fmt.Fprintf(&b, "\n%-30s %-5s %-8s %-9s %-9s %-8s %s\n", "SAMPLE", "SUP", "LINES", "TOP-1", "TOP-5", "FALSE!", "LATENCY")
		fmt.Fprintf(&b, "%s\n", strings.Repeat("-", 84))
		for _, sr := range report.Samples {
			if sr.Error != "" {
				fmt.Fprintf(&b, "%-30s ERROR: %s\n", truncateLabel(sr.SampleID, 30), sr.Error)
				continue
			}
			supMark := "MISS"
			if sr.SupplierCorrect {
				supMark = "OK"
			}
			fmt.Fprintf(&b, "%-30s %-5s %2d/%-5d %2d/%-6d %2d/%-6d %-8d %.3fs\n",
				truncateLabel(sr.SampleID, 30),
				supMark,
				sr.PredLineCount, sr.TruthLineCount,
				sr.ProductTop1Correct, sr.TruthLineCount,
				sr.ProductTop5Correct, sr.TruthLineCount,
				sr.FalseConfidentCount,
				sr.LatencySeconds,
			)
		}
	}

	if verbose {
		hasMismatches := false
		for _, sr := range report.Samples {
			for _, it := range sr.Items {
				if it.Top1Hit {
					continue
				}
				if !hasMismatches {
					fmt.Fprintf(&b, "\n--- Product Mismatches ---\n")
					hasMismatches = true
				}
				flag := ""
				if it.FalseConfident {
					flag = " [FALSE-CONFIDENT]"
				}
				fmt.Fprintf(&b, "[%s #%d]%s raw=%q | truth=%d(%s) | pred=%d(%s) status=%s conf=%.2f (%s)\n",
					sr.SampleID, it.TruthIndex+1, flag, it.TruthRawDescription,
					it.TruthProductID, it.TruthProductName,
					it.PredProductID, it.PredProductName,
					it.PredStatus, it.PredConfidence, it.PredReason,
				)
			}
		}
	}

	return b.String()
}

func alignEvalItems(truth []PurchaseSubmissionItem, pred []MatchedItem) []int {
	alignment := make([]int, len(truth))
	for i := range alignment {
		alignment[i] = -1
	}
	if len(truth) == 0 || len(pred) == 0 {
		return alignment
	}

	usedPred := make([]bool, len(pred))
	truthNorm := make([]string, len(truth))
	for i, t := range truth {
		truthNorm[i] = NormalizeText(CleanProductDescription(t.RawDescription))
	}
	predNorm := make([]string, len(pred))
	for j, p := range pred {
		predNorm[j] = NormalizeText(p.CleanDescription)
	}

	// Pass 1: exact normalized description match (preserving order for duplicates).
	for i, tn := range truthNorm {
		if tn == "" {
			continue
		}
		for j, pn := range predNorm {
			if usedPred[j] || pn == "" {
				continue
			}
			if tn == pn {
				alignment[i] = j
				usedPred[j] = true
				break
			}
		}
	}

	// Pass 2: greedy highest fuzzy similarity (>= 0.45) among remaining unmatched items.
	type pairScore struct {
		tIdx  int
		pIdx  int
		score float64
	}
	pairs := make([]pairScore, 0, len(truth)*len(pred))
	for i, tn := range truthNorm {
		if alignment[i] != -1 || tn == "" {
			continue
		}
		for j, pn := range predNorm {
			if usedPred[j] || pn == "" {
				continue
			}
			if sc := fuzzyScore(tn, pn); sc >= 0.45 {
				pairs = append(pairs, pairScore{tIdx: i, pIdx: j, score: sc})
			}
		}
	}
	sort.Slice(pairs, func(a, b int) bool {
		if pairs[a].score != pairs[b].score {
			return pairs[a].score > pairs[b].score
		}
		if pairs[a].tIdx != pairs[b].tIdx {
			return pairs[a].tIdx < pairs[b].tIdx
		}
		return pairs[a].pIdx < pairs[b].pIdx
	})
	for _, pair := range pairs {
		if alignment[pair.tIdx] != -1 || usedPred[pair.pIdx] {
			continue
		}
		alignment[pair.tIdx] = pair.pIdx
		usedPred[pair.pIdx] = true
	}

	return alignment
}

func isTop5Hit(pred MatchedItem, truthProductID int64) bool {
	if truthProductID <= 0 {
		return false
	}
	if pred.MatchedProductID == truthProductID {
		return true
	}
	limit := len(pred.Alternatives)
	if limit > 5 {
		limit = 5
	}
	for i := 0; i < limit; i++ {
		if pred.Alternatives[i].ProductID == truthProductID {
			return true
		}
	}
	return false
}

func computePercentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)

	if len(sorted) == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[len(sorted)-1]
	}
	rank := (p / 100.0) * float64(len(sorted)-1)
	low := int(math.Floor(rank))
	high := int(math.Ceil(rank))
	if low == high {
		return sorted[low]
	}
	weight := rank - float64(low)
	return sorted[low]*(1-weight) + sorted[high]*weight
}

func newEmptyMemoryData() MemoryData {
	return MemoryData{
		SchemaVersion:          MemorySchemaVersion,
		ProductAliases:         make(map[string]int64),
		SupplierAliases:        make(map[string]int64),
		SupplierProductAliases: make(map[string]map[string]int64),
		SupplierHistory:        make(map[string]map[string]SupplierProductStat),
		ConversionFactors:      make(map[string]float64),
	}
}

func cloneMemoryData(src MemoryData) MemoryData {
	cp := MemoryData{
		SchemaVersion:          src.SchemaVersion,
		ProductAliases:         make(map[string]int64, len(src.ProductAliases)),
		SupplierAliases:        make(map[string]int64, len(src.SupplierAliases)),
		SupplierProductAliases: make(map[string]map[string]int64, len(src.SupplierProductAliases)),
		SupplierHistory:        make(map[string]map[string]SupplierProductStat, len(src.SupplierHistory)),
		ConversionFactors:      make(map[string]float64, len(src.ConversionFactors)),
		HistoryBackfilled:      src.HistoryBackfilled,
	}
	for k, v := range src.ProductAliases {
		cp.ProductAliases[k] = v
	}
	for k, v := range src.SupplierAliases {
		cp.SupplierAliases[k] = v
	}
	for sup, aliases := range src.SupplierProductAliases {
		inner := make(map[string]int64, len(aliases))
		for k, v := range aliases {
			inner[k] = v
		}
		cp.SupplierProductAliases[sup] = inner
	}
	for sup, hist := range src.SupplierHistory {
		inner := make(map[string]SupplierProductStat, len(hist))
		for k, v := range hist {
			inner[k] = v
		}
		cp.SupplierHistory[sup] = inner
	}
	for k, v := range src.ConversionFactors {
		cp.ConversionFactors[k] = v
	}
	if src.Synonyms != nil {
		cp.Synonyms = make(map[string]string, len(src.Synonyms))
		for k, v := range src.Synonyms {
			cp.Synonyms[k] = v
		}
	}
	return cp
}

func applySubmissionToMemory(mem *MemoryData, in PurchaseMemoryInput) {
	ensureMemoryMaps(mem)
	if in.SupplierID > 0 {
		if nameKey := NormalizeText(in.RawSupplierName); len(nameKey) >= 3 {
			mem.SupplierAliases[nameKey] = in.SupplierID
		}
		if nitDigits := NormalizeDigits(cleanTaxID(in.RawSupplierNIT)); len(nitDigits) >= 7 {
			mem.SupplierAliases[SupplierNITAliasKey(nitDigits)] = in.SupplierID
		}
	}
	supKey := ""
	if in.SupplierID > 0 {
		supKey = strconv.FormatInt(in.SupplierID, 10)
	}
	for _, it := range in.Items {
		if it.ProductID <= 0 {
			continue
		}
		if key := NormalizeText(CleanProductDescription(it.RawDescription)); key != "" {
			mem.ProductAliases[key] = it.ProductID
			if supKey != "" {
				if mem.SupplierProductAliases[supKey] == nil {
					mem.SupplierProductAliases[supKey] = make(map[string]int64)
				}
				mem.SupplierProductAliases[supKey][key] = it.ProductID
			}
		}
		if supKey != "" {
			if mem.SupplierHistory[supKey] == nil {
				mem.SupplierHistory[supKey] = make(map[string]SupplierProductStat)
			}
			prodKey := strconv.FormatInt(it.ProductID, 10)
			stat := mem.SupplierHistory[supKey][prodKey]
			stat.Count++
			if in.PurchaseDate.After(stat.LastSeen) {
				stat.LastSeen = in.PurchaseDate.UTC()
			}
			mem.SupplierHistory[supKey][prodKey] = stat
		}
		if it.PurchaseUnitID != nil && *it.PurchaseUnitID > 0 && it.ConversionFactor > 0 {
			mem.ConversionFactors[ConversionKey(it.ProductID, *it.PurchaseUnitID)] = it.ConversionFactor
		}
	}
}

func roundMetric(v float64, decimals int) float64 {
	factor := math.Pow(10, float64(decimals))
	return math.Round(v*factor) / factor
}

func intAbs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func truncateLabel(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
