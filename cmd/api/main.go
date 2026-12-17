package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/joho/godotenv"
	"github.com/robfig/cron/v3"
	"github.com/swaggo/swag"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	_ "org.banana.project/api/docs"
	"org.banana.project/api/internal/auth"
	"org.banana.project/api/internal/database"
	"org.banana.project/api/internal/handlers"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/repository"
	"org.banana.project/api/internal/service"
	"org.banana.project/api/internal/sheets"
)

// @title           Banana Project Go REST API
// @version         1.0
// @description     This is the API server for Banana Project.
// @host            localhost:8082
// @BasePath        /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer " followed by an Authentik OIDC access token (or legacy JWT during dual-auth migration).

func main() {
	// Load environment variables from .env file
	envLoadErr := godotenv.Load()

	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "development"
	}

	// Initialize Logger
	logger, err := initLogger(env)
	if err != nil {
		log.Fatalf("failed to initialize zap logger: %v", err)
	}
	defer func() {
		_ = logger.Sync()
	}()

	if envLoadErr != nil {
		logger.Info("No .env file found, relying on environment variables")
	}

	// Parse authentication mode (legacy | dual | oidc)
	authMode, err := auth.ParseAuthMode(os.Getenv("AUTH_MODE"))
	if err != nil {
		logger.Fatal("Invalid authentication mode configuration", zap.Error(err))
	}

	// Validate required environment variables
	requiredEnvVars := []string{"DATABASE_URL"}
	if authMode != auth.AuthModeOIDC {
		requiredEnvVars = append(requiredEnvVars, "JWT_SECRET")
	}
	missingVars := false
	for _, envVar := range requiredEnvVars {
		if os.Getenv(envVar) == "" {
			logger.Error("Missing required environment variable", zap.String("variable", envVar))
			missingVars = true
		}
	}
	if missingVars {
		logger.Fatal("Application failed to start due to missing environment variables")
	}

	var oidcVerifier auth.OIDCVerifier
	if authMode == auth.AuthModeDual || authMode == auth.AuthModeOIDC {
		oidcCfg, err := auth.LoadOIDCConfigFromEnv()
		if err != nil {
			logger.Fatal("Missing or invalid OIDC configuration", zap.Error(err))
		}
		oidcVerifier, err = auth.NewJWKSValidator(oidcCfg)
		if err != nil {
			logger.Fatal("Failed to initialize OIDC JWKS validator", zap.Error(err))
		}
		logger.Info("OIDC JWKS authentication initialized",
			zap.String("auth_mode", string(authMode)),
			zap.Strings("issuers", oidcCfg.Issuers),
			zap.String("jwks_url", oidcCfg.JWKSURL),
		)
	}

	dbURL := os.Getenv("DATABASE_URL")

	// Initialize Database
	if err := database.Init(dbURL); err != nil {
		logger.Warn("Failed to connect to database", zap.Error(err))
	} else {
		logger.Info("Successfully connected to the database")
		if err := database.RunMigrations(database.DB, "db/migrations", logger); err != nil {
			logger.Error("Failed to apply database migrations", zap.Error(err))
		}
		seedDefaultAdmin(database.DB, logger)
		defer func() {
			if err := database.Close(); err != nil {
				logger.Error("Error closing database", zap.Error(err))
			}
		}()
	}

	// Setup Router
	router := setupRouter(logger, authMode, oidcVerifier)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8082"
	}
	if len(port) > 0 && port[0] != ':' {
		port = ":" + port
	}

	// Print Startup Banner
	printBanner(env, port)

	logger.Info("Server is starting", zap.String("port", port), zap.String("env", env))
	loggingRouter := middleware.RequestLogger(logger)(router)
	corsRouter := middleware.CORS(loggingRouter)
	if err := http.ListenAndServe(port, corsRouter); err != nil {
		logger.Fatal("Could not start server", zap.Error(err))
	}
}

// initLogger configures and returns a new zap.Logger based on the environment
func initLogger(env string) (*zap.Logger, error) {
	if env == "production" {
		prodConfig := zap.NewProductionConfig()
		prodConfig.EncoderConfig.TimeKey = "timestamp"
		prodConfig.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
		baseLogger, err := prodConfig.Build()
		if err != nil {
			return nil, err
		}
		return baseLogger.With(
			zap.String("service", "banana-project-go-api"),
			zap.String("env", env),
		), nil
	}
	// Use a clean console development logger with colorized output for local debugging
	config := zap.NewDevelopmentConfig()
	config.EncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	baseLogger, err := config.Build()
	if err != nil {
		return nil, err
	}
	return baseLogger.With(
		zap.String("service", "banana-project-go-api"),
		zap.String("env", env),
	), nil
}

// setupRouter instantiates and wires services, repositories, handlers, and middlewares
func setupRouter(logger *zap.Logger, authMode auth.AuthMode, oidcVerifier auth.OIDCVerifier) http.Handler {
	mux := http.NewServeMux()

	// Wire user dependencies
	userRepo := repository.NewSQLUserRepository(database.DB)
	userService := service.NewUserService(userRepo, database.DB)
	userHandler := handlers.NewUserHandler(userService, logger)

	// Instantiate handlers with dependencies
	authHandler := handlers.NewAuthHandler(userService, logger)
	healthHandler := handlers.NewHealthHandler(logger, database.DB)
	helloHandler := handlers.NewHelloHandler(logger)

	// Public endpoints
	mux.HandleFunc("GET /status", healthHandler.Health)
	mux.HandleFunc("GET /hello", helloHandler.Hello)
	mux.HandleFunc("GET /hello/logo.png", helloHandler.Logo)
	if authMode != auth.AuthModeOIDC {
		mux.HandleFunc("POST /login", authHandler.Login)
		mux.HandleFunc("POST /refresh", authHandler.Refresh)
	}

	// API Documentation (Scalar UI)
	mux.HandleFunc("GET /docs/swagger.json", func(w http.ResponseWriter, r *http.Request) {
		doc, err := swag.ReadDoc("swagger")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(doc))
	})
	mux.HandleFunc("GET /docs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html>
<html>
  <head>
    <title>API Reference - Banana Project</title>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
  </head>
  <body>
    <script id="api-reference" data-url="/docs/swagger.json"></script>
    <script src="https://cdn.jsdelivr.net/npm/@scalar/api-reference"></script>
  </body>
</html>`))
	})

	// Protected endpoints (under /api/v1/)
	// For Go 1.22+, we create a handler for the sub-route and wrap it in middleware
	protectedMux := http.NewServeMux()

	// Define RBAC role groups
	adminOnly := middleware.RequireRoles("ayurami-admin")
	salesAndAdmin := middleware.RequireRoles("ayurami-admin", "ayurami-salesperson")

	// Current authenticated user profile (Admin or Salesperson)
	protectedMux.Handle("GET /me", salesAndAdmin(http.HandlerFunc(userHandler.Me)))

	// User CRUD endpoints (Admin only)
	protectedMux.Handle("POST /users", adminOnly(http.HandlerFunc(userHandler.Create)))
	protectedMux.Handle("GET /users", adminOnly(http.HandlerFunc(userHandler.List)))
	protectedMux.Handle("GET /users/{id}", adminOnly(http.HandlerFunc(userHandler.Get)))
	protectedMux.Handle("PUT /users/{id}", adminOnly(http.HandlerFunc(userHandler.Update)))
	protectedMux.Handle("DELETE /users/{id}", adminOnly(http.HandlerFunc(userHandler.Delete)))

	// Wire sale dependencies
	saleRepo := repository.NewSQLSaleRepository(database.DB)
	saleService := service.NewSaleService(saleRepo, database.DB)
	saleHandler := handlers.NewSaleHandler(saleService, logger)

	protectedMux.Handle("POST /sales", salesAndAdmin(http.HandlerFunc(saleHandler.Create)))
	protectedMux.Handle("GET /sales", salesAndAdmin(http.HandlerFunc(saleHandler.List)))
	protectedMux.Handle("GET /sales/{id}", salesAndAdmin(http.HandlerFunc(saleHandler.Get)))

	// Wire product dependencies
	productRepo := repository.NewSQLProductRepository(database.DB)
	productService := service.NewProductService(productRepo, database.DB)
	productHandler := handlers.NewProductHandler(productService, logger)

	protectedMux.Handle("POST /products", adminOnly(http.HandlerFunc(productHandler.Create)))
	protectedMux.Handle("GET /products", salesAndAdmin(http.HandlerFunc(productHandler.List)))
	protectedMux.Handle("GET /products/{id}", salesAndAdmin(http.HandlerFunc(productHandler.Get)))
	protectedMux.Handle("PUT /products/{id}", adminOnly(http.HandlerFunc(productHandler.Update)))
	protectedMux.Handle("DELETE /products/{id}", adminOnly(http.HandlerFunc(productHandler.Delete)))

	// Wire category dependencies
	categoryRepo := repository.NewSQLCategoryRepository(database.DB)
	categoryService := service.NewCategoryService(categoryRepo)
	categoryHandler := handlers.NewCategoryHandler(categoryService, logger)

	protectedMux.Handle("GET /categories", salesAndAdmin(http.HandlerFunc(categoryHandler.List)))

	// Wire unit of measure dependencies
	unitRepo := repository.NewSQLUnitOfMeasureRepository(database.DB)
	unitService := service.NewUnitOfMeasureService(unitRepo)
	unitHandler := handlers.NewUnitOfMeasureHandler(unitService, logger)

	protectedMux.Handle("GET /units-of-measure", salesAndAdmin(http.HandlerFunc(unitHandler.List)))

	// Wire supplier dependencies
	supplierRepo := repository.NewSQLSupplierRepository(database.DB)
	supplierService := service.NewSupplierService(supplierRepo, database.DB)
	supplierHandler := handlers.NewSupplierHandler(supplierService, logger)

	protectedMux.Handle("POST /suppliers", adminOnly(http.HandlerFunc(supplierHandler.Create)))
	protectedMux.Handle("GET /suppliers", salesAndAdmin(http.HandlerFunc(supplierHandler.List)))
	protectedMux.Handle("GET /suppliers/{id}", salesAndAdmin(http.HandlerFunc(supplierHandler.Get)))
	protectedMux.Handle("PUT /suppliers/{id}", adminOnly(http.HandlerFunc(supplierHandler.Update)))
	protectedMux.Handle("DELETE /suppliers/{id}", adminOnly(http.HandlerFunc(supplierHandler.Delete)))

	// Wire purchase dependencies
	purchaseRepo := repository.NewSQLPurchaseRepository(database.DB)
	purchaseService := service.NewPurchaseService(purchaseRepo, database.DB)
	purchaseHandler := handlers.NewPurchaseHandler(purchaseService, logger)

	protectedMux.Handle("POST /purchases", salesAndAdmin(http.HandlerFunc(purchaseHandler.Create)))
	protectedMux.Handle("GET /purchases", salesAndAdmin(http.HandlerFunc(purchaseHandler.List)))
	protectedMux.Handle("GET /purchases/{id}", salesAndAdmin(http.HandlerFunc(purchaseHandler.Get)))
	protectedMux.Handle("PUT /purchases/{id}", salesAndAdmin(http.HandlerFunc(purchaseHandler.Update)))

	// Wire email receipt dependencies (Google Sheets bank-receipt ingestion)
	emailRepo := repository.NewSQLEmailReceiptRepository(database.DB)
	chunkSize := sheets.DefaultChunkSize
	if rawChunk := os.Getenv("GOOGLE_SHEETS_CHUNK_SIZE"); rawChunk != "" {
		if parsed, err := strconv.Atoi(rawChunk); err == nil && parsed > 0 {
			chunkSize = parsed
		}
	}

	spreadsheetID := os.Getenv("GOOGLE_SHEETS_SPREADSHEET_ID")
	if spreadsheetID == "" {
		spreadsheetID = "1W_qTHc3RxTwwjCItOwCrRbnI34-63nLuLqG5it5LY7E"
	}
	sheetName := os.Getenv("GOOGLE_SHEETS_RANGE")
	if sheetName == "" {
		sheetName = "Datos_Ventas"
	}

	sheetsClient, err := sheets.NewClient(context.Background(), sheets.Config{
		CredentialsJSON: os.Getenv("GOOGLE_SHEETS_CREDENTIALS_JSON"),
		CredentialsFile: os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"),
		SpreadsheetID:   spreadsheetID,
		SheetName:       sheetName,
		ChunkSize:       chunkSize,
	})
	if err != nil {
		logger.Warn("Google Sheets receipt integration is disabled or not configured", zap.Error(err))
	}
	emailService := service.NewEmailReceiptService(emailRepo, sheetsClient, spreadsheetID, sheetName, chunkSize, logger)
	emailHandler := handlers.NewEmailReceiptHandler(emailService, logger)

	protectedMux.Handle("POST /email-receipts/sync", adminOnly(http.HandlerFunc(emailHandler.Sync)))
	protectedMux.Handle("GET /email-receipts", salesAndAdmin(http.HandlerFunc(emailHandler.List)))
	protectedMux.Handle("GET /email-receipts/summary", salesAndAdmin(http.HandlerFunc(emailHandler.Summary)))

	if sheetsClient != nil {
		if emailService.TriggerAsyncSyncIfStale(context.Background(), 0) {
			logger.Info("triggered initial startup Google Sheets receipt sync")
		}
		startEmailSyncScheduler(emailService, logger)
	}

	// Wire dashboard dependencies
	dashboardRepo := repository.NewSQLDashboardRepository(database.DB)
	dashboardService := service.NewDashboardService(dashboardRepo)
	dashboardHandler := handlers.NewDashboardHandler(dashboardService, logger)

	protectedMux.Handle("GET /dashboard/stats", salesAndAdmin(http.HandlerFunc(dashboardHandler.GetStats)))

	authMiddleware := middleware.RequireAuthWithConfig(middleware.AuthConfig{
		Mode:         authMode,
		OIDCVerifier: oidcVerifier,
		UserResolver: userService,
		Logger:       logger,
	})
	mux.Handle("/api/v1/", http.StripPrefix("/api/v1", authMiddleware(protectedMux)))

	return mux
}

// startEmailSyncScheduler starts the background receipt sync using EMAIL_SYNC_CRON (defaults to every 15 minutes).
func startEmailSyncScheduler(svc *service.EmailReceiptService, logger *zap.Logger) {
	expr := strings.TrimSpace(os.Getenv("EMAIL_SYNC_CRON"))
	if strings.EqualFold(expr, "off") || strings.EqualFold(expr, "disabled") || strings.EqualFold(expr, "false") || strings.EqualFold(expr, "none") {
		logger.Info("Scheduled email sync explicitly disabled via EMAIL_SYNC_CRON", zap.String("value", expr))
		return
	}
	if expr == "" {
		expr = "*/15 * * * *"
	}

	scheduler := cron.New()
	if _, err := scheduler.AddFunc(expr, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		result, err := svc.SyncLastDay(ctx)
		if err != nil {
			logger.Error("scheduled email sync failed", zap.Error(err))
			return
		}
		logger.Info("scheduled email sync completed",
			zap.Int("fetched", result.Fetched),
			zap.Int("imported", result.Imported),
			zap.Int("skipped", result.Skipped),
			zap.Int("errors", result.Errors))
	}); err != nil {
		logger.Error("invalid EMAIL_SYNC_CRON expression", zap.String("expr", expr), zap.Error(err))
		return
	}

	scheduler.Start()
	logger.Info("email sync scheduler started", zap.String("cron", expr))
}

// printBanner displays the themed console startup banner
func printBanner(env, port string) {
	titleStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFE135")). // Banana Yellow
		Padding(0, 1)

	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder(), true, false, true, true).
		BorderForeground(lipgloss.Color("#FFE135")).
		Padding(1, 2).
		Margin(1, 0, 1, 2)

	labelStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#89B4FA")) // Ice Blue
	valueStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#A6E3A1"))            // Green

	content := fmt.Sprintf(
		"🍌 %s\n\n%s %s\n%s %s\n%s %s\n%s %s",
		titleStyle.Render("BANANA PROJECT GO REST API"),
		labelStyle.Render("🌍 Env:   "), valueStyle.Render(env),
		labelStyle.Render("🚀 Port:  "), valueStyle.Render(port),
		labelStyle.Render("✨ Status:"), valueStyle.Render("Online"),
		labelStyle.Render("🔗 URL:   "), valueStyle.Render("http://localhost"+port),
	)

	fmt.Println(boxStyle.Render(content))
}

// seedDefaultAdmin checks if the users table is empty and inserts a default admin user
func seedDefaultAdmin(db *sql.DB, logger *zap.Logger) {
	var count int
	// Verify table exists first (if database has not run migrations yet it could error)
	err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	if err != nil {
		logger.Warn("Skipped seeding admin user (users table might not exist yet)", zap.Error(err))
		return
	}

	if count == 0 {
		logger.Info("No users found in database. Seeding default admin user...")
		hash, err := auth.HashPassword("adminpassword")
		if err != nil {
			logger.Error("Failed to hash default admin password", zap.Error(err))
			return
		}

		_, err = db.Exec(
			`INSERT INTO users (full_name, username, password_hash, role, is_active) 
			 VALUES ($1, $2, $3, $4, $5)`,
			"Admin Ayurami", "admin", hash, "ayurami-admin", true,
		)
		if err != nil {
			logger.Error("Failed to seed default admin user", zap.Error(err))
			return
		}
		logger.Info("Successfully seeded default admin user (username: admin, password: adminpassword)")
	}
}

