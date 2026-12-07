package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
	"org.banana.project/api/internal/sheets"
)

const (
	// DefaultSyncCooldown is the minimum interval between automatic background sync triggers.
	DefaultSyncCooldown = 5 * time.Minute
	// DefaultAsyncSyncTimeout bounds detached background sync runs.
	DefaultAsyncSyncTimeout = 5 * time.Minute
)

// EmailReceiptSyncRequest is the payload for a manual receipt sync (optional dates as YYYY-MM-DD).
type EmailReceiptSyncRequest struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// SyncResult summarises the outcome of a receipt sync run.
type SyncResult struct {
	Fetched  int `json:"fetched"`
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Errors   int `json:"errors"`
}

type EmailReceiptService struct {
	repo           repository.EmailReceiptRepository
	sheetsReader   sheets.Reader
	spreadsheetID  string
	sheetName      string
	chunkSize      int
	logger         *zap.Logger
	syncRunMu      sync.Mutex
	stateMu        sync.RWMutex
	lastSyncedAt   *time.Time
	syncInProgress bool
}

func NewEmailReceiptService(
	repo repository.EmailReceiptRepository,
	sheetsReader sheets.Reader,
	spreadsheetID string,
	sheetName string,
	chunkSize int,
	logger *zap.Logger,
) *EmailReceiptService {
	if sheetName == "" {
		sheetName = "Datos_Ventas"
	}
	if chunkSize <= 0 {
		chunkSize = sheets.DefaultChunkSize
	}
	return &EmailReceiptService{
		repo:          repo,
		sheetsReader:  sheetsReader,
		spreadsheetID: spreadsheetID,
		sheetName:     sheetName,
		chunkSize:     chunkSize,
		logger:        logger,
	}
}

// SyncStatus returns a snapshot of the latest completed sync timestamp and whether a sync is currently running.
func (s *EmailReceiptService) SyncStatus() (*time.Time, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()

	if s.lastSyncedAt == nil {
		return nil, s.syncInProgress
	}
	copied := *s.lastSyncedAt
	return &copied, s.syncInProgress
}

// TriggerAsyncSyncIfStale kicks off a detached, single-flight full-sheet sync when Google Sheets
// integration is configured, no sync is currently running, and at least cooldown has elapsed
// since the last successful sync. It returns true if a new background sync was launched.
func (s *EmailReceiptService) TriggerAsyncSyncIfStale(ctx context.Context, cooldown time.Duration) bool {
	if s.sheetsReader == nil {
		return false
	}

	s.stateMu.Lock()
	if s.syncInProgress {
		s.stateMu.Unlock()
		return false
	}
	if s.lastSyncedAt != nil && cooldown > 0 && time.Since(*s.lastSyncedAt) < cooldown {
		s.stateMu.Unlock()
		return false
	}
	s.syncInProgress = true
	s.stateMu.Unlock()

	bgBase := context.Background()
	if traceID := middleware.GetTraceID(ctx); traceID != "" {
		bgBase = context.WithValue(bgBase, middleware.TraceIDContextKey, traceID)
	}

	go func() {
		bgCtx, cancel := context.WithTimeout(bgBase, DefaultAsyncSyncTimeout)
		defer cancel()

		log := middleware.LoggerWithTrace(bgCtx, s.logger)
		result, err := s.runSync(bgCtx, EmailReceiptSyncRequest{}, true)
		if err != nil {
			log.Error("background email receipts sync failed",
				zap.String("event", "background_email_receipts_sync_failed"),
				zap.Error(err),
			)
			return
		}
		log.Info("background email receipts sync completed",
			zap.String("event", "background_email_receipts_sync_completed"),
			zap.Int("fetched", result.Fetched),
			zap.Int("imported", result.Imported),
			zap.Int("skipped", result.Skipped),
			zap.Int("errors", result.Errors),
		)
	}()

	return true
}

// Sync fetches and ingests receipts from Google Sheets in paginated chunks.
func (s *EmailReceiptService) Sync(ctx context.Context, req EmailReceiptSyncRequest) (SyncResult, error) {
	return s.runSync(ctx, req, false)
}

func (s *EmailReceiptService) runSync(ctx context.Context, req EmailReceiptSyncRequest, preMarkedInProgress bool) (SyncResult, error) {
	log := middleware.LoggerWithTrace(ctx, s.logger)
	if s.sheetsReader == nil {
		if preMarkedInProgress {
			s.stateMu.Lock()
			s.syncInProgress = false
			s.stateMu.Unlock()
		}
		return SyncResult{}, fmt.Errorf("google sheets integration is not configured")
	}

	var from, to *time.Time
	if strings.TrimSpace(req.From) != "" || strings.TrimSpace(req.To) != "" {
		f, t, err := parseDateRange(req.From, req.To)
		if err != nil {
			if preMarkedInProgress {
				s.stateMu.Lock()
				s.syncInProgress = false
				s.stateMu.Unlock()
			}
			return SyncResult{}, err
		}
		from = &f
		to = &t
	}

	s.syncRunMu.Lock()
	defer s.syncRunMu.Unlock()

	if !preMarkedInProgress {
		s.stateMu.Lock()
		s.syncInProgress = true
		s.stateMu.Unlock()
	}

	var syncErr error
	defer func() {
		s.stateMu.Lock()
		s.syncInProgress = false
		if syncErr == nil {
			completedAt := time.Now().In(sheets.Colombia)
			s.lastSyncedAt = &completedAt
		}
		s.stateMu.Unlock()
	}()

	startRow := 2 // Row 1 is header
	result := SyncResult{}

	for {
		select {
		case <-ctx.Done():
			syncErr = ctx.Err()
			return result, syncErr
		default:
		}

		rows, err := s.sheetsReader.FetchChunk(ctx, s.spreadsheetID, s.sheetName, startRow, s.chunkSize)
		if err != nil {
			log.Error("failed to fetch sheet chunk",
				zap.Int("startRow", startRow),
				zap.Error(err),
			)
			result.Errors++
			syncErr = fmt.Errorf("failed to fetch chunk starting at row %d: %w", startRow, err)
			return result, syncErr
		}

		if len(rows) == 0 {
			break
		}

		result.Fetched += len(rows)
		for idx, row := range rows {
			receipt, parseErr := sheets.ParseRow(row)
			if parseErr != nil {
				log.Warn("sheet row parsed with errors",
					zap.Int("row", startRow+idx),
					zap.Error(parseErr),
				)
				result.Errors++
				continue
			}

			// If explicit date range filter was requested, verify timestamp is within range
			if from != nil && to != nil {
				d := receipt.ReceivedAt
				if receipt.TransactionDate != nil {
					d = *receipt.TransactionDate
				}
				if d.Before(*from) || !d.Before(*to) {
					result.Skipped++
					continue
				}
			}

			inserted, err := s.repo.UpsertByMessageID(ctx, receipt)
			if err != nil {
				log.Error("failed to persist sheet receipt",
					zap.String("messageId", receipt.MessageID),
					zap.Error(err),
				)
				result.Errors++
				continue
			}

			if inserted {
				result.Imported++
				log.Info("database record inserted",
					zap.String("event", "db_insert_success"),
					zap.String("entity", "email_receipt"),
					zap.String("message_id", receipt.MessageID),
					zap.Float64p("amount", receipt.Amount),
				)
			} else {
				result.Skipped++
			}
		}

		startRow += len(rows)
		if len(rows) < s.chunkSize {
			break
		}
	}

	return result, nil
}

// SyncLastDay ingests receipts from Google Sheets.
func (s *EmailReceiptService) SyncLastDay(ctx context.Context) (SyncResult, error) {
	return s.Sync(ctx, EmailReceiptSyncRequest{})
}

// List returns stored receipts, optionally filtered by an inclusive date range.
func (s *EmailReceiptService) List(ctx context.Context, from, to *time.Time) ([]models.EmailReceipt, error) {
	return s.repo.List(ctx, from, to)
}

// GetRevenueSummary returns aggregated revenue metrics and hourly/daily/monthly timeline buckets.
// If from or to are nil, it defaults to the current month in Colombia timezone.
func (s *EmailReceiptService) GetRevenueSummary(ctx context.Context, from, to *time.Time, interval string) (*models.RevenueSummary, error) {
	now := time.Now().In(sheets.Colombia)

	var start, end time.Time
	if from != nil {
		start = *from
	} else {
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, sheets.Colombia)
	}

	if to != nil {
		end = *to
	} else {
		end = time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, sheets.Colombia)
	}

	if !start.Before(end) {
		return nil, fmt.Errorf("invalid date range: 'from' must be strictly before 'to'")
	}

	summary, err := s.repo.GetRevenueSummary(ctx, start, end, interval)
	if err != nil {
		return nil, err
	}
	if summary != nil {
		summary.LastSyncedAt, summary.SyncInProgress = s.SyncStatus()
	}
	return summary, nil
}

// parseDateRange converts two inclusive YYYY-MM-DD dates into a half-open
// [from, to) range in Colombia time (so the "to" day is fully included).
func parseDateRange(fromStr, toStr string) (time.Time, time.Time, error) {
	from, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fromStr), sheets.Colombia)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid 'from' date, expected YYYY-MM-DD")
	}

	to, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(toStr), sheets.Colombia)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid 'to' date, expected YYYY-MM-DD")
	}

	if to.Before(from) {
		return time.Time{}, time.Time{}, fmt.Errorf("'to' date must be on or after 'from' date")
	}

	return from, to.AddDate(0, 0, 1), nil
}
