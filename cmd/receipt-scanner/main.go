// Command receipt-scanner starts the local AI-powered receipt ingestion companion app.
//
// Usage:
//
//	go run ./cmd/receipt-scanner
//	go run ./cmd/receipt-scanner -addr 127.0.0.1:8095 -model qwen3-vl:4b-instruct -target https://api.ayurami.com
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/receiptscanner"
)

//go:embed web/index.html
var embeddedUIHTML []byte

//go:embed web/favicon.png
var embeddedFaviconPNG []byte

type config struct {
	addr           string
	ollamaURL      string
	model          string
	embedModel     string
	embedCachePath string
	rerankEnabled  bool
	targetAPI      string
	oidcIssuer     string
	oidcClientID   string
	oidcRedirect   string
	memoryPath     string
	synonymsPath   string
	datasetDir     string
	openApp        bool
}

func parseConfig(args []string) (config, error) {
	fs := flag.NewFlagSet("receipt-scanner", flag.ContinueOnError)
	var cfg config
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:8095", "Local listen address (loopback recommended)")
	fs.StringVar(&cfg.ollamaURL, "ollama", receiptscanner.DefaultOllamaURL, "Local Ollama server URL")
	fs.StringVar(&cfg.model, "model", receiptscanner.DefaultModelName, "Local Ollama vision model name")
	fs.StringVar(&cfg.embedModel, "embed-model", receiptscanner.DefaultEmbedModelName, "Local Ollama embedding model name ('none' disables semantic matching)")
	fs.StringVar(&cfg.embedCachePath, "embed-cache", "", "Optional custom path for local catalog embedding cache JSON")
	fs.BoolVar(&cfg.rerankEnabled, "rerank", true, "Enable batched text-only LLM re-ranker for uncertain product matches")
	fs.StringVar(&cfg.targetAPI, "target", "https://api.ayurami.com", "Default target Ayurami API base URL")
	fs.StringVar(&cfg.oidcIssuer, "oidc-issuer", receiptscanner.DefaultOIDCIssuerURL, "Authentik OIDC issuer URL (empty disables OIDC)")
	fs.StringVar(&cfg.oidcClientID, "oidc-client-id", receiptscanner.DefaultOIDCClientID, "Authentik OIDC public PKCE client ID")
	fs.StringVar(&cfg.oidcRedirect, "oidc-redirect-uri", "", "Optional OIDC callback URI (defaults to http://<addr>/auth/callback)")
	fs.StringVar(&cfg.memoryPath, "memory", "", "Optional custom path for local alias/conversion memory JSON")
	fs.StringVar(&cfg.synonymsPath, "synonyms", "", "Optional custom path for editable local synonyms JSON")
	fs.StringVar(&cfg.datasetDir, "dataset", "", "Optional custom directory for local golden dataset capture")
	fs.BoolVar(&cfg.openApp, "open", false, "Open the companion UI in your default browser on startup")
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if err != nil {
		os.Exit(2)
	}

	logger, err := zap.NewDevelopment()
	if err != nil {
		log.Fatalf("failed to initialize zap logger: %v", err)
	}
	defer func() { _ = logger.Sync() }()

	memStore, err := receiptscanner.NewMemoryStore(cfg.memoryPath)
	if err != nil {
		logger.Fatal("failed to initialize local scanner memory", zap.Error(err))
	}

	synStore, err := receiptscanner.NewSynonymStore(cfg.synonymsPath)
	if err != nil {
		logger.Fatal("failed to initialize local synonyms dictionary", zap.Error(err))
	}

	datasetStore, err := receiptscanner.NewDatasetStore(cfg.datasetDir)
	if err != nil {
		logger.Fatal("failed to initialize local golden dataset store", zap.Error(err))
	}

	extractor := receiptscanner.NewOllamaExtractor(cfg.ollamaURL, cfg.model, nil, logger)
	apiClient := receiptscanner.NewHTTPAyuramiClient(cfg.targetAPI, nil, logger)
	srv := receiptscanner.NewServer(extractor, apiClient, memStore, embeddedUIHTML, logger)
	srv.SetFavicon(embeddedFaviconPNG)
	srv.SetDataset(datasetStore)
	srv.SetSynonyms(synStore)
	if cfg.oidcIssuer != "" {
		redirectURI := cfg.oidcRedirect
		if redirectURI == "" {
			redirectURI = "http://" + cfg.addr + "/auth/callback"
		}
		if oidcClient, err := receiptscanner.NewOIDCClient(receiptscanner.OIDCConfig{
			IssuerURL:   cfg.oidcIssuer,
			ClientID:    cfg.oidcClientID,
			RedirectURI: redirectURI,
		}); err != nil {
			logger.Warn("failed to initialize OIDC client; legacy login only", zap.Error(err))
		} else {
			srv.SetOIDC(oidcClient)
		}
	}

	embedCachePath := ""
	if cfg.embedModel != "" && cfg.embedModel != "none" {
		embedCache, err := receiptscanner.NewEmbeddingCache(cfg.embedCachePath)
		if err != nil {
			logger.Warn("failed to initialize catalog embedding cache; falling back to fuzzy-only", zap.Error(err))
		} else {
			embedder := receiptscanner.NewOllamaEmbedder(cfg.ollamaURL, cfg.embedModel, nil, logger)
			srv.SetEmbedder(embedder, embedCache)
			embedCachePath = embedCache.Path()
		}
	}

	if cfg.rerankEnabled {
		reranker := receiptscanner.NewOllamaReranker(cfg.ollamaURL, cfg.model, nil, logger)
		srv.SetReranker(reranker)
	}

	httpServer := &http.Server{
		Addr:              cfg.addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	url := "http://" + cfg.addr
	logger.Info("Ayurami Receipt Scanner Companion listening",
		zap.String("url", url),
		zap.String("ollama", cfg.ollamaURL),
		zap.String("model", cfg.model),
		zap.String("embed_model", cfg.embedModel),
		zap.String("embed_cache", embedCachePath),
		zap.Bool("rerank_enabled", cfg.rerankEnabled),
		zap.String("default_target_api", cfg.targetAPI),
		zap.String("memory_file", memStore.Path()),
		zap.String("synonyms_file", synStore.Path()),
		zap.String("dataset_dir", datasetStore.Dir()),
	)
	fmt.Printf("\n  Ayurami Local AI Receipt Scanner -> %s\n\n", url)

	if cfg.openApp {
		openBrowser(url)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatal("companion server failed", zap.Error(err))
		}
	}()

	<-stop
	logger.Info("shutting down receipt scanner companion...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown error", zap.Error(err))
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
