package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
	"org.banana.project/api/internal/sheets"
)

type EmailReceiptHandler struct {
	service *service.EmailReceiptService
	logger  *zap.Logger
}

func NewEmailReceiptHandler(s *service.EmailReceiptService, logger *zap.Logger) *EmailReceiptHandler {
	return &EmailReceiptHandler{
		service: s,
		logger:  logger,
	}
}

// Sync handles POST /api/v1/email-receipts/sync
// @Summary      Sync bank receipts from Google Sheets
// @Description  Reads receipt registers from the configured Google Sheets document in chunks and stores new sale details. Requires the ayurami-admin role.
// @Tags         email-receipts
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        range  body      service.EmailReceiptSyncRequest  false  "Optional date range (from/to as YYYY-MM-DD)"
// @Success      200    {object}  handlers.SyncResponse
// @Failure      400    {string}  string "Bad request: invalid JSON payload or date range"
// @Failure      500    {string}  string "Internal server error"
// @Router       /api/v1/email-receipts/sync [post]
func (h *EmailReceiptHandler) Sync(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)

	var req service.EmailReceiptSyncRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			log.Error("failed to decode email receipt sync request", zap.Error(err))
			http.Error(w, "Bad request: invalid JSON payload", http.StatusBadRequest)
			return
		}
	}

	result, err := h.service.Sync(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "must be") {
			log.Warn("email receipt sync validation failed", zap.Error(err))
			http.Error(w, fmt.Sprintf("Bad request: %v", err), http.StatusBadRequest)
			return
		}
		log.Error("email receipt sync failed", zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to sync email receipts: %v", err), http.StatusInternalServerError)
		return
	}

	log.Info("email receipts sync completed",
		zap.String("event", "email_receipts_sync_completed"),
		zap.Int("fetched", result.Fetched),
		zap.Int("imported", result.Imported),
		zap.Int("skipped", result.Skipped),
		zap.Int("errors", result.Errors),
	)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(SyncResponse{
		Status:  "success",
		Message: "Email receipts synced successfully",
		Result:  result,
	})
}

// List handles GET /api/v1/email-receipts
// @Summary      List stored email receipts
// @Description  Retrieves stored bank receipts, optionally filtered by a received_at date range. Requires the ayurami-admin or ayurami-salesperson role.
// @Tags         email-receipts
// @Produce      json
// @Security     BearerAuth
// @Param        from  query     string  false  "Start date (YYYY-MM-DD, inclusive)"
// @Param        to    query     string  false  "End date (YYYY-MM-DD, inclusive)"
// @Success      200   {array}   models.EmailReceipt
// @Failure      400   {string}  string "Bad request: invalid date"
// @Failure      500   {string}  string "Internal server error"
// @Router       /api/v1/email-receipts [get]
func (h *EmailReceiptHandler) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)

	var from, to *time.Time
	if v := strings.TrimSpace(r.URL.Query().Get("from")); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, sheets.Colombia)
		if err != nil {
			http.Error(w, "Bad request: invalid 'from' date, expected YYYY-MM-DD", http.StatusBadRequest)
			return
		}
		from = &t
	}
	if v := strings.TrimSpace(r.URL.Query().Get("to")); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, sheets.Colombia)
		if err != nil {
			http.Error(w, "Bad request: invalid 'to' date, expected YYYY-MM-DD", http.StatusBadRequest)
			return
		}
		t = t.AddDate(0, 0, 1) // make the "to" day inclusive
		to = &t
	}

	receipts, err := h.service.List(ctx, from, to)
	if err != nil {
		log.Error("failed to list email receipts", zap.Error(err))
		http.Error(w, fmt.Sprintf("Internal error: %v", err), http.StatusInternalServerError)
		return
	}

	if receipts == nil {
		receipts = []models.EmailReceipt{}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(receipts)
}

// Summary handles GET /api/v1/email-receipts/summary
// @Summary      Get revenue summary and analytics
// @Description  Calculates total revenue, transaction counts, average ticket, period-over-period growth, and timeline buckets (hourly, daily, or monthly) from email receipts. Optionally triggers a non-blocking background Google Sheets sync when data is stale (>5 minutes). Requires ayurami-admin or ayurami-salesperson role.
// @Tags         email-receipts
// @Produce      json
// @Security     BearerAuth
// @Param        from       query     string   false  "Start date (YYYY-MM-DD, inclusive)"
// @Param        to         query     string   false  "End date (YYYY-MM-DD, inclusive)"
// @Param        interval   query     string   false  "Timeline bucket interval (hour, day, month)" Enums(hour, day, month)
// @Param        auto_sync  query     boolean  false  "Trigger non-blocking background Google Sheets sync if last sync is stale (>5m)"
// @Success      200        {object}  models.RevenueSummary
// @Failure      400        {string}  string "Bad request: invalid date or date range"
// @Failure      500        {string}  string "Internal server error"
// @Router       /api/v1/email-receipts/summary [get]
func (h *EmailReceiptHandler) Summary(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)

	var from, to *time.Time
	if v := strings.TrimSpace(r.URL.Query().Get("from")); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, sheets.Colombia)
		if err != nil {
			log.Warn("invalid 'from' query parameter in revenue summary", zap.String("from", v), zap.Error(err))
			http.Error(w, "Bad request: invalid 'from' date, expected YYYY-MM-DD", http.StatusBadRequest)
			return
		}
		from = &t
	}
	if v := strings.TrimSpace(r.URL.Query().Get("to")); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, sheets.Colombia)
		if err != nil {
			log.Warn("invalid 'to' query parameter in revenue summary", zap.String("to", v), zap.Error(err))
			http.Error(w, "Bad request: invalid 'to' date, expected YYYY-MM-DD", http.StatusBadRequest)
			return
		}
		t = t.AddDate(0, 0, 1) // make the "to" day inclusive
		to = &t
	}

	rawAutoSync := strings.TrimSpace(r.URL.Query().Get("auto_sync"))
	if strings.EqualFold(rawAutoSync, "true") || rawAutoSync == "1" {
		if triggered := h.service.TriggerAsyncSyncIfStale(ctx, service.DefaultSyncCooldown); triggered {
			log.Info("triggered stale-while-revalidate background receipt sync",
				zap.String("event", "auto_sync_triggered"),
			)
		}
	}

	interval := strings.TrimSpace(r.URL.Query().Get("interval"))
	summary, err := h.service.GetRevenueSummary(ctx, from, to, interval)
	if err != nil {
		if strings.Contains(err.Error(), "invalid") {
			log.Warn("invalid revenue summary request", zap.Error(err))
			http.Error(w, fmt.Sprintf("Bad request: %v", err), http.StatusBadRequest)
			return
		}
		log.Error("failed to get revenue summary", zap.Error(err))
		http.Error(w, fmt.Sprintf("Internal error: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(summary)
}
