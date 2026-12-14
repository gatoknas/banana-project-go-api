// Command scanner-eval replays golden receipt samples through the local receipt-scanner
// extraction and matching pipeline to measure product-mapping accuracy and latency.
//
// Usage:
//
//	go run ./cmd/scanner-eval -skip-extract
//	go run ./cmd/scanner-eval -dataset ./my-dataset -catalog ./catalog.json -memory-mode online -json report.json
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"go.uber.org/zap"
	"org.banana.project/api/internal/receiptscanner"
)

type evalCLIOptions struct {
	datasetDir     string
	catalogPath    string
	skipExtract    bool
	ollamaURL      string
	model          string
	embedModel     string
	embedCachePath string
	rerank         bool
	memoryMode     string
	memoryPath     string
	synonymsPath   string
	jsonOut        string
	verbose        bool
}

func parseEvalConfig(args []string) (evalCLIOptions, error) {
	fs := flag.NewFlagSet("scanner-eval", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var cfg evalCLIOptions
	fs.StringVar(&cfg.datasetDir, "dataset", "", "Path to golden dataset directory (default: user config dir)")
	fs.StringVar(&cfg.catalogPath, "catalog", "", "Optional override path to catalog JSON (default: <dataset>/catalog.json)")
	fs.BoolVar(&cfg.skipExtract, "skip-extract", false, "Reuse stored rawExtraction instead of re-running Ollama vision extraction")
	fs.StringVar(&cfg.ollamaURL, "ollama", receiptscanner.DefaultOllamaURL, "Local Ollama server URL (used in full mode)")
	fs.StringVar(&cfg.model, "model", receiptscanner.DefaultModelName, "Local Ollama vision model name (used in full mode)")
	fs.StringVar(&cfg.embedModel, "embed-model", "", "Optional local Ollama embedding model (e.g. bge-m3, qwen3-embedding:0.6b; empty or 'none' = fuzzy-only)")
	fs.StringVar(&cfg.embedCachePath, "embed-cache", "", "Optional catalog embedding cache JSON path")
	fs.BoolVar(&cfg.rerank, "rerank", false, "Enable batched text-only LLM re-ranker over top-5 candidates for uncertain lines")
	fs.StringVar(&cfg.memoryMode, "memory-mode", receiptscanner.EvalMemoryCold, "Memory mode: cold (no leakage), online (chronological replay), or file")
	fs.StringVar(&cfg.memoryPath, "memory", "", "Path to memory.json when -memory-mode=file")
	fs.StringVar(&cfg.synonymsPath, "synonyms", "", "Optional path to custom editable synonyms.json")
	fs.StringVar(&cfg.jsonOut, "json", "", "Optional JSON report destination path ('-' writes JSON to stdout)")
	fs.BoolVar(&cfg.verbose, "verbose", false, "Print per-item product mismatches in the console table")

	if err := fs.Parse(args); err != nil {
		return evalCLIOptions{}, err
	}
	cfg.memoryMode = strings.ToLower(strings.TrimSpace(cfg.memoryMode))
	switch cfg.memoryMode {
	case receiptscanner.EvalMemoryCold, receiptscanner.EvalMemoryOnline, receiptscanner.EvalMemoryFile:
	default:
		return evalCLIOptions{}, fmt.Errorf("invalid -memory-mode %q: expected cold, online, or file", cfg.memoryMode)
	}
	if cfg.memoryMode == receiptscanner.EvalMemoryFile && strings.TrimSpace(cfg.memoryPath) == "" {
		return evalCLIOptions{}, fmt.Errorf("-memory path is required when -memory-mode=file")
	}
	return cfg, nil
}

func runEval(ctx context.Context, cfg evalCLIOptions, extractor receiptscanner.Extractor, stdout io.Writer) (receiptscanner.EvalReport, error) {
	store, err := receiptscanner.NewDatasetStore(cfg.datasetDir)
	if err != nil {
		return receiptscanner.EvalReport{}, err
	}

	samples, err := store.LoadSamples()
	if err != nil {
		return receiptscanner.EvalReport{}, err
	}
	if len(samples) == 0 {
		return receiptscanner.EvalReport{}, fmt.Errorf("no golden samples found in %s", store.SamplesDir())
	}

	catalog, err := store.LoadCatalog(cfg.catalogPath)
	if err != nil {
		return receiptscanner.EvalReport{}, err
	}

	var initialMem receiptscanner.MemoryData
	if cfg.memoryMode == receiptscanner.EvalMemoryFile {
		memStore, memErr := receiptscanner.NewMemoryStore(cfg.memoryPath)
		if memErr != nil {
			return receiptscanner.EvalReport{}, fmt.Errorf("failed to load memory file: %w", memErr)
		}
		initialMem = memStore.Snapshot()
	}
	if cfg.synonymsPath != "" {
		synStore, synErr := receiptscanner.NewSynonymStore(cfg.synonymsPath)
		if synErr != nil {
			return receiptscanner.EvalReport{}, fmt.Errorf("failed to load synonyms file: %w", synErr)
		}
		initialMem.Synonyms = synStore.Snapshot()
	}

	if !cfg.skipExtract && extractor == nil {
		extractor = receiptscanner.NewOllamaExtractor(cfg.ollamaURL, cfg.model, nil, zap.NewNop())
	}

	var embedder receiptscanner.Embedder
	var embedCache *receiptscanner.EmbeddingCache
	em := strings.TrimSpace(cfg.embedModel)
	if em != "" && !strings.EqualFold(em, "none") {
		embedder = receiptscanner.NewOllamaEmbedder(cfg.ollamaURL, em, nil, zap.NewNop())
		if cfg.embedCachePath != "" {
			if c, cErr := receiptscanner.NewEmbeddingCache(cfg.embedCachePath); cErr == nil {
				embedCache = c
			}
		} else if c, cErr := receiptscanner.NewEmbeddingCache(""); cErr == nil {
			embedCache = c
		}
	}

	var reranker receiptscanner.Reranker
	if cfg.rerank {
		reranker = receiptscanner.NewOllamaReranker(cfg.ollamaURL, cfg.model, nil, zap.NewNop())
	}

	report := receiptscanner.EvaluateDataset(ctx, samples, catalog, extractor, receiptscanner.EvalConfig{
		SkipExtract: cfg.skipExtract,
		MemoryMode:  cfg.memoryMode,
		InitialMem:  initialMem,
		ModelName:   cfg.model,
		Embedder:    embedder,
		EmbedCache:  embedCache,
		Reranker:    reranker,
	})

	if cfg.jsonOut == "-" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return report, fmt.Errorf("failed to encode JSON report: %w", err)
		}
		return report, nil
	}

	if _, err := io.WriteString(stdout, receiptscanner.FormatEvalTable(report, cfg.verbose)); err != nil {
		return report, err
	}

	if cfg.jsonOut != "" {
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return report, fmt.Errorf("failed to marshal JSON report: %w", err)
		}
		if err := os.WriteFile(cfg.jsonOut, raw, 0o600); err != nil {
			return report, fmt.Errorf("failed to write JSON report to %s: %w", cfg.jsonOut, err)
		}
	}

	return report, nil
}

func main() {
	cfg, err := parseEvalConfig(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	if _, err := runEval(context.Background(), cfg, nil, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
