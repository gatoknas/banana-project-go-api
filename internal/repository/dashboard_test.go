package repository_test

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
	"org.banana.project/api/internal/sheets"
)

func TestSQLDashboardRepository_GetPurchasesVsSales(t *testing.T) {
	windowStart := time.Date(2026, 7, 1, 0, 0, 0, 0, sheets.Colombia)
	windowEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, sheets.Colombia)

	tests := []struct {
		name       string
		from       time.Time
		to         time.Time
		mockExpect func(mock sqlmock.Sqlmock)
		want       []models.PurchasesVsSalesEntry
		wantErr    bool
	}{
		{
			name: "merges combined sales and purchases with zero-filled gap months",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "sales"}).
						AddRow("2026-08", 450000.0).
						AddRow("2026-09", 3100000.0).
						AddRow("2026-12", 1250000.0))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "purchases"}).
						AddRow("2026-08", 80000.0).
						AddRow("2026-09", 2500000.0).
						AddRow("2026-11", 600000.0).
						AddRow("2026-12", 950000.0))
			},
			want: []models.PurchasesVsSalesEntry{
				{Month: "2026-07", Purchases: 0, Sales: 0},
				{Month: "2026-08", Purchases: 80000, Sales: 450000},
				{Month: "2026-09", Purchases: 2500000, Sales: 3100000},
				{Month: "2026-10", Purchases: 0, Sales: 0},
				{Month: "2026-11", Purchases: 600000, Sales: 0},
				{Month: "2026-12", Purchases: 950000, Sales: 1250000},
			},
			wantErr: false,
		},
		{
			name: "empty 6-month window returns 6 zero-filled chronological months",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "sales"}))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "purchases"}))
			},
			want: []models.PurchasesVsSalesEntry{
				{Month: "2026-07", Purchases: 0, Sales: 0},
				{Month: "2026-08", Purchases: 0, Sales: 0},
				{Month: "2026-09", Purchases: 0, Sales: 0},
				{Month: "2026-10", Purchases: 0, Sales: 0},
				{Month: "2026-11", Purchases: 0, Sales: 0},
				{Month: "2026-12", Purchases: 0, Sales: 0},
			},
			wantErr: false,
		},
		{
			name:       "non-increasing range returns empty slice without querying db",
			from:       windowEnd,
			to:         windowStart,
			mockExpect: func(mock sqlmock.Sqlmock) {},
			want:       []models.PurchasesVsSalesEntry{},
			wantErr:    false,
		},
		{
			name: "combined sales query error propagates",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnError(errors.New("combined sales query failed"))
			},
			want:    nil,
			wantErr: true,
		},
		{
			name: "purchases query error propagates",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "sales"}).
						AddRow("2026-09", 500000.0))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(windowStart, windowEnd).
					WillReturnError(errors.New("purchases query failed"))
			},
			want:    nil,
			wantErr: true,
		},
		{
			name: "sales rows iteration error propagates",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				rows := sqlmock.NewRows([]string{"month", "sales"}).
					AddRow("2026-09", 500000.0).
					RowError(0, errors.New("sales row iteration failed"))
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(rows)
			},
			want:    nil,
			wantErr: true,
		},
		{
			name: "purchases rows iteration error propagates",
			from: windowStart,
			to:   windowEnd,
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("UNION ALL")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(sqlmock.NewRows([]string{"month", "sales"}))
				rows := sqlmock.NewRows([]string{"month", "purchases"}).
					AddRow("2026-09", 200000.0).
					RowError(0, errors.New("purchases row iteration failed"))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(windowStart, windowEnd).
					WillReturnRows(rows)
			},
			want:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("failed to create mock: %v", err)
			}
			defer db.Close()

			tt.mockExpect(mock)

			repo := repository.NewSQLDashboardRepository(db)
			got, err := repo.GetPurchasesVsSales(context.Background(), tt.from, tt.to)

			if (err != nil) != tt.wantErr {
				t.Fatalf("GetPurchasesVsSales() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if len(got) != len(tt.want) {
					t.Fatalf("expected %d entries, got %d (%+v)", len(tt.want), len(got), got)
				}
				for i := range tt.want {
					if got[i] != tt.want[i] {
						t.Errorf("entry %d: want %+v, got %+v", i, tt.want[i], got[i])
					}
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unmet sqlmock expectations: %v", err)
			}
		})
	}
}

func TestSQLDashboardRepository_GetIncomeVsPurchasesChart(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		mockExpect func(mock sqlmock.Sqlmock)
		want       []models.IncomeVsPurchasesChartEntry
		wantErr    bool
	}{
		{
			name: "merges income and purchases sorted by date",
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("FROM email_receipts")).
					WithArgs(from, to).
					WillReturnRows(sqlmock.NewRows([]string{"day", "income"}).
						AddRow("2026-01-01", 100.0).
						AddRow("2026-01-02", 50.0))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(from, to).
					WillReturnRows(sqlmock.NewRows([]string{"day", "purchase"}).
						AddRow("2026-01-02", 30.0).
						AddRow("2026-01-03", 10.0))
			},
			want: []models.IncomeVsPurchasesChartEntry{
				{Date: "2026-01-01", IncomeAmount: 100.0, PurchaseAmount: 0.0},
				{Date: "2026-01-02", IncomeAmount: 50.0, PurchaseAmount: 30.0},
				{Date: "2026-01-03", IncomeAmount: 0.0, PurchaseAmount: 10.0},
			},
			wantErr: false,
		},
		{
			name: "empty range returns no entries",
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("FROM email_receipts")).
					WithArgs(from, to).
					WillReturnRows(sqlmock.NewRows([]string{"day", "income"}))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(from, to).
					WillReturnRows(sqlmock.NewRows([]string{"day", "purchase"}))
			},
			want:    []models.IncomeVsPurchasesChartEntry{},
			wantErr: false,
		},
		{
			name: "income query error propagates",
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("FROM email_receipts")).
					WithArgs(from, to).
					WillReturnError(errors.New("income query failed"))
			},
			want:    nil,
			wantErr: true,
		},
		{
			name: "purchase query error propagates",
			mockExpect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(regexp.QuoteMeta("FROM email_receipts")).
					WithArgs(from, to).
					WillReturnRows(sqlmock.NewRows([]string{"day", "income"}).
						AddRow("2026-01-01", 5.0))
				mock.ExpectQuery(regexp.QuoteMeta("FROM purchases")).
					WithArgs(from, to).
					WillReturnError(errors.New("purchase query failed"))
			},
			want:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("failed to create mock: %v", err)
			}
			defer db.Close()

			tt.mockExpect(mock)

			repo := repository.NewSQLDashboardRepository(db)
			got, err := repo.GetIncomeVsPurchasesChart(context.Background(), from, to)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("expected %d entries, got %d", len(tt.want), len(got))
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("entry %d: want %+v, got %+v", i, tt.want[i], got[i])
				}
			}
		})
	}
}
