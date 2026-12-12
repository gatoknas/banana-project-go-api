package repository_test

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
)

func TestSQLPurchaseRepository_CreateAndUpdate(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	inv := "FEP-182815"
	notes := "IVA 19%"
	unitID := int64(3)

	tests := []struct {
		name    string
		useTx   bool
		wantErr bool
	}{
		{name: "Create and update inside transaction", useTx: true, wantErr: false},
		{name: "Create and update without transaction", useTx: false, wantErr: false},
		{name: "CreatePurchase DB error propagates", useTx: false, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()

			repo := repository.NewSQLPurchaseRepository(db)
			var tx *sql.Tx
			if tt.useTx {
				mock.ExpectBegin()
				tx, err = db.Begin()
				if err != nil {
					t.Fatalf("db.Begin: %v", err)
				}
			}

			p := &models.Purchase{
				SupplierID:    3,
				PurchaseDate:  now,
				InvoiceNumber: &inv,
				TotalAmount:   37021,
				TaxAmount:     5911,
				TaxIncluded:   true,
				Notes:         &notes,
			}

			insertPurchaseSQL := regexp.QuoteMeta(`INSERT INTO purchases (supplier_id, purchase_date, invoice_number, total_amount, tax_amount, tax_included, notes)`)
			if tt.wantErr {
				mock.ExpectQuery(insertPurchaseSQL).WillReturnError(errors.New("db error"))
				if _, err := repo.CreatePurchase(context.Background(), tx, p); err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}

			mock.ExpectQuery(insertPurchaseSQL).
				WithArgs(p.SupplierID, p.PurchaseDate, p.InvoiceNumber, p.TotalAmount, p.TaxAmount, p.TaxIncluded, p.Notes).
				WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(10), now))

			id, err := repo.CreatePurchase(context.Background(), tx, p)
			if err != nil || id != 10 {
				t.Fatalf("CreatePurchase() = (%d, %v), want (10, nil)", id, err)
			}

			pd := &models.PurchaseDetail{
				PurchaseID:        id,
				ProductID:         14,
				PurchaseUnitID:    &unitID,
				QuantityPurchased: 5,
				UnitCost:          7404.2,
				ConversionFactor:  1,
				TaxRate:           19,
				TaxAmount:         5911,
			}
			mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO purchase_details`)).
				WithArgs(pd.PurchaseID, pd.ProductID, pd.PurchaseUnitID, pd.QuantityPurchased, pd.UnitCost, pd.ConversionFactor, pd.TaxRate, pd.TaxAmount).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(21)))
			detID, err := repo.CreatePurchaseDetail(context.Background(), tx, pd)
			if err != nil || detID != 21 {
				t.Fatalf("CreatePurchaseDetail() = (%d, %v), want (21, nil)", detID, err)
			}

			mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(inv.current_stock, 0), p.average_cost`)).
				WithArgs(int64(14)).
				WillReturnRows(sqlmock.NewRows([]string{"current_stock", "average_cost"}).AddRow(100.0, 350.0))
			stock, avg, err := repo.GetProductStockAndCost(context.Background(), tx, 14)
			if err != nil || stock != 100.0 || avg != 350.0 {
				t.Fatalf("GetProductStockAndCost() = (%v, %v, %v)", stock, avg, err)
			}

			mock.ExpectExec(regexp.QuoteMeta(`UPDATE products SET average_cost`)).WithArgs(400.0, int64(14)).WillReturnResult(sqlmock.NewResult(0, 1))
			if err := repo.UpdateProductAverageCost(context.Background(), tx, 14, 400.0); err != nil {
				t.Fatalf("UpdateProductAverageCost: %v", err)
			}

			mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO inventories`)).WithArgs(int64(14), 5.0).WillReturnResult(sqlmock.NewResult(0, 1))
			if err := repo.AddStock(context.Background(), tx, 14, 5.0); err != nil {
				t.Fatalf("AddStock: %v", err)
			}

			mock.ExpectExec(regexp.QuoteMeta(`UPDATE purchases`)).
				WithArgs(p.SupplierID, p.PurchaseDate, p.InvoiceNumber, p.TotalAmount, p.TaxAmount, p.TaxIncluded, p.Notes, p.ID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			if err := repo.UpdatePurchase(context.Background(), tx, p); err != nil {
				t.Fatalf("UpdatePurchase: %v", err)
			}

			mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM purchase_details`)).WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
			if err := repo.DeletePurchaseDetails(context.Background(), tx, 10); err != nil {
				t.Fatalf("DeletePurchaseDetails: %v", err)
			}

			mock.ExpectExec(regexp.QuoteMeta(`UPDATE inventories`)).WithArgs(5.0, int64(14)).WillReturnResult(sqlmock.NewResult(0, 1))
			if err := repo.DeductStock(context.Background(), tx, 14, 5.0); err != nil {
				t.Fatalf("DeductStock: %v", err)
			}

			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unmet sqlmock expectations: %v", err)
			}
		})
	}
}

func TestSQLPurchaseRepository_ReadQueries(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	supID := int64(3)
	from := now.Add(-24 * time.Hour)
	to := now.Add(24 * time.Hour)

	tests := []struct {
		name      string
		wantErr   bool
	}{
		{name: "List, GetByID, and GetDetails return IVA columns", wantErr: false},
		{name: "Query errors propagate cleanly", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()

			repo := repository.NewSQLPurchaseRepository(db)

			if tt.wantErr {
				mock.ExpectQuery(`SELECT p\.id`).WillReturnError(errors.New("query failed"))
				if _, err := repo.ListPurchases(context.Background(), &supID, &from, &to); err == nil {
					t.Errorf("expected ListPurchases error")
				}
				mock.ExpectQuery(`SELECT p\.id`).WillReturnError(sql.ErrNoRows)
				if _, err := repo.GetPurchaseByID(context.Background(), 999); err == nil {
					t.Errorf("expected GetPurchaseByID error")
				}
				mock.ExpectQuery(`SELECT pd\.id`).WillReturnError(errors.New("details failed"))
				if _, err := repo.GetPurchaseDetails(context.Background(), 10); err == nil {
					t.Errorf("expected GetPurchaseDetails error")
				}
				return
			}

			cols := []string{"id", "supplier_id", "company_name", "purchase_date", "invoice_number", "total_amount", "tax_amount", "tax_included", "notes", "created_at"}
			mock.ExpectQuery(`SELECT p\.id`).WithArgs(supID, from, to).
				WillReturnRows(sqlmock.NewRows(cols).AddRow(int64(10), int64(3), "SERKA ARARY SAS", now, "FEP-182815", 37021.0, 5911.0, true, "ok", now))

			list, err := repo.ListPurchases(context.Background(), &supID, &from, &to)
			if err != nil || len(list) != 1 || list[0].TaxAmount != 5911.0 || !list[0].TaxIncluded {
				t.Fatalf("ListPurchases() = (%+v, %v)", list, err)
			}

			mock.ExpectQuery(`SELECT p\.id`).WithArgs(int64(10)).
				WillReturnRows(sqlmock.NewRows(cols).AddRow(int64(10), int64(3), "SERKA ARARY SAS", now, "FEP-182815", 37021.0, 5911.0, true, "ok", now))
			got, err := repo.GetPurchaseByID(context.Background(), 10)
			if err != nil || got.TaxAmount != 5911.0 || !got.TaxIncluded {
				t.Fatalf("GetPurchaseByID() = (%+v, %v)", got, err)
			}

			detCols := []string{"id", "purchase_id", "product_id", "name", "purchase_unit_id", "unit_name", "quantity_purchased", "unit_cost", "conversion_factor", "tax_rate", "tax_amount"}
			mock.ExpectQuery(`SELECT pd\.id`).WithArgs(int64(10)).
				WillReturnRows(sqlmock.NewRows(detCols).AddRow(int64(21), int64(10), int64(14), "Vaso", int64(8), "Paquete", 2.0, 10000.0, 1.0, 19.0, 3193.28))
			details, err := repo.GetPurchaseDetails(context.Background(), 10)
			if err != nil || len(details) != 1 || details[0].TaxRate != 19.0 || details[0].TaxAmount != 3193.28 {
				t.Fatalf("GetPurchaseDetails() = (%+v, %v)", details, err)
			}

			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unmet sqlmock expectations: %v", err)
			}
		})
	}
}
