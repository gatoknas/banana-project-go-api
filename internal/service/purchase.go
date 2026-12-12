package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
)

var (
	ErrSupplierIDRequired = errors.New("supplier_id is required")
	ErrItemsRequired      = errors.New("purchase must contain at least one item")
	ErrInvalidProductID   = errors.New("invalid product_id in purchase item")
	ErrInvalidQuantity    = errors.New("quantity_purchased must be greater than zero")
	ErrInvalidUnitCost    = errors.New("unit_cost cannot be negative")
	ErrInvalidTaxAmount   = errors.New("tax_amount cannot be negative")
	ErrInvalidTaxRate     = errors.New("tax_rate must be between 0 and 100")
	ErrPurchaseNotFound   = errors.New("purchase not found")
)

// PurchaseItemRequest represents a line-item payload for creating or updating a purchase.
type PurchaseItemRequest struct {
	ProductID         int64   `json:"productId"`
	PurchaseUnitID    *int64  `json:"purchaseUnitId"`
	QuantityPurchased float64 `json:"quantityPurchased"`
	UnitCost          float64 `json:"unitCost"`
	ConversionFactor  float64 `json:"conversionFactor"`
	TaxRate           float64 `json:"taxRate"`
	TaxAmount         float64 `json:"taxAmount"`
}

// PurchaseRequest represents the payload for registering or updating a restock purchase.
type PurchaseRequest struct {
	SupplierID    int64                 `json:"supplierId"`
	PurchaseDate  *time.Time            `json:"purchaseDate"`
	InvoiceNumber *string               `json:"invoiceNumber"`
	TaxAmount     float64               `json:"taxAmount"`
	TaxIncluded   *bool                 `json:"taxIncluded"`
	Notes         *string               `json:"notes"`
	Items         []PurchaseItemRequest `json:"items"`
}

type PurchaseService struct {
	repo repository.PurchaseRepository
	db   *sql.DB
}

func NewPurchaseService(repo repository.PurchaseRepository, db *sql.DB) *PurchaseService {
	return &PurchaseService{repo: repo, db: db}
}

type resolvedPurchaseTaxes struct {
	taxIncluded     bool
	headerTaxAmount float64
	totalAmount     float64
	lineTaxes       []float64
	landedValues    []float64
}

func validatePurchaseRequest(req PurchaseRequest) error {
	if req.SupplierID <= 0 {
		return ErrSupplierIDRequired
	}
	if len(req.Items) == 0 {
		return ErrItemsRequired
	}
	if req.TaxAmount < 0 {
		return ErrInvalidTaxAmount
	}
	for _, item := range req.Items {
		if item.ProductID <= 0 {
			return ErrInvalidProductID
		}
		if item.QuantityPurchased <= 0 {
			return ErrInvalidQuantity
		}
		if item.UnitCost < 0 {
			return ErrInvalidUnitCost
		}
		if item.TaxAmount < 0 {
			return ErrInvalidTaxAmount
		}
		if item.TaxRate < 0 || item.TaxRate > 100 {
			return ErrInvalidTaxRate
		}
	}
	return nil
}

// resolvePurchaseTaxes computes Option B IVA (header + optional per-line) and IVA-included landed values for PMP.
func resolvePurchaseTaxes(req PurchaseRequest) resolvedPurchaseTaxes {
	taxIncluded := true
	if req.TaxIncluded != nil {
		taxIncluded = *req.TaxIncluded
	}

	lineSubtotals := make([]float64, len(req.Items))
	lineTaxes := make([]float64, len(req.Items))
	var sumLines, sumLineTaxes float64

	for i, item := range req.Items {
		sub := item.QuantityPurchased * item.UnitCost
		lineSubtotals[i] = sub
		sumLines += sub

		var lTax float64
		if item.TaxAmount > 0 {
			lTax = round2(item.TaxAmount)
		} else if item.TaxRate > 0 {
			if taxIncluded {
				lTax = round2(sub - (sub / (1 + item.TaxRate/100.0)))
			} else {
				lTax = round2(sub * (item.TaxRate / 100.0))
			}
		}
		lineTaxes[i] = lTax
		sumLineTaxes += lTax
	}

	headerTax := round2(req.TaxAmount)
	if sumLineTaxes > 0 {
		headerTax = round2(sumLineTaxes)
	}

	totalAmount := round2(sumLines)
	if !taxIncluded {
		totalAmount = round2(sumLines + headerTax)
	}

	// Landed cost per line ALWAYS includes IVA (for Régimen Simple / landed PMP calculation).
	landedValues := make([]float64, len(req.Items))
	for i, sub := range lineSubtotals {
		if taxIncluded {
			landedValues[i] = sub
			continue
		}
		var addedTax float64
		if sumLineTaxes > 0 {
			addedTax = lineTaxes[i]
		} else if headerTax > 0 && sumLines > 0 {
			addedTax = headerTax * (sub / sumLines)
		}
		landedValues[i] = sub + addedTax
	}

	return resolvedPurchaseTaxes{
		taxIncluded:     taxIncluded,
		headerTaxAmount: headerTax,
		totalAmount:     totalAmount,
		lineTaxes:       lineTaxes,
		landedValues:    landedValues,
	}
}

func oldDetailsLandedValues(existing *models.Purchase, details []models.PurchaseDetail) []float64 {
	landed := make([]float64, len(details))
	var sumLines, sumLineTaxes float64
	for _, d := range details {
		sumLines += d.QuantityPurchased * d.UnitCost
		sumLineTaxes += d.TaxAmount
	}
	for i, d := range details {
		sub := d.QuantityPurchased * d.UnitCost
		if existing == nil || existing.TaxIncluded {
			landed[i] = sub
			continue
		}
		var addedTax float64
		if sumLineTaxes > 0 {
			addedTax = d.TaxAmount
		} else if existing.TaxAmount > 0 && sumLines > 0 {
			addedTax = existing.TaxAmount * (sub / sumLines)
		}
		landed[i] = sub + addedTax
	}
	return landed
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// CreatePurchase registers a restock invoice, inserts detail lines, increments stock, and updates weighted average cost.
func (s *PurchaseService) CreatePurchase(ctx context.Context, req PurchaseRequest) (int64, error) {
	if err := validatePurchaseRequest(req); err != nil {
		return 0, err
	}

	resolved := resolvePurchaseTaxes(req)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	purchaseDate := time.Now()
	if req.PurchaseDate != nil {
		purchaseDate = *req.PurchaseDate
	}

	p := &models.Purchase{
		SupplierID:    req.SupplierID,
		PurchaseDate:  purchaseDate,
		InvoiceNumber: req.InvoiceNumber,
		TotalAmount:   resolved.totalAmount,
		TaxAmount:     resolved.headerTaxAmount,
		TaxIncluded:   resolved.taxIncluded,
		Notes:         req.Notes,
	}

	purchaseID, err := s.repo.CreatePurchase(ctx, tx, p)
	if err != nil {
		return 0, fmt.Errorf("failed to insert purchase header: %w", err)
	}

	for i, item := range req.Items {
		convFactor := item.ConversionFactor
		if convFactor <= 0 {
			convFactor = 1.0
		}

		pd := &models.PurchaseDetail{
			PurchaseID:        purchaseID,
			ProductID:         item.ProductID,
			PurchaseUnitID:    item.PurchaseUnitID,
			QuantityPurchased: item.QuantityPurchased,
			UnitCost:          item.UnitCost,
			ConversionFactor:  convFactor,
			TaxRate:           item.TaxRate,
			TaxAmount:         resolved.lineTaxes[i],
		}

		if _, err := s.repo.CreatePurchaseDetail(ctx, tx, pd); err != nil {
			return 0, fmt.Errorf("failed to insert purchase detail for product %d: %w", item.ProductID, err)
		}

		currentStock, currentAvgCost, err := s.repo.GetProductStockAndCost(ctx, tx, item.ProductID)
		if err != nil {
			return 0, fmt.Errorf("failed to retrieve product stock and cost for product %d: %w", item.ProductID, err)
		}

		baseQty := item.QuantityPurchased * convFactor
		newPurchaseValue := resolved.landedValues[i]
		baseUnitCost := newPurchaseValue / baseQty

		var newAvgCost float64
		if currentStock <= 0 {
			newAvgCost = baseUnitCost
		} else {
			totalPrevValue := currentStock * currentAvgCost
			newTotalStock := currentStock + baseQty
			if newTotalStock > 0 {
				newAvgCost = (totalPrevValue + newPurchaseValue) / newTotalStock
			} else {
				newAvgCost = baseUnitCost
			}
		}

		if err := s.repo.UpdateProductAverageCost(ctx, tx, item.ProductID, newAvgCost); err != nil {
			return 0, fmt.Errorf("failed to update average cost for product %d: %w", item.ProductID, err)
		}

		if err := s.repo.AddStock(ctx, tx, item.ProductID, baseQty); err != nil {
			return 0, fmt.Errorf("failed to increment stock for product %d: %w", item.ProductID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit purchase transaction: %w", err)
	}

	return purchaseID, nil
}

// ListPurchases retrieves purchases with optional supplier and date filtering.
func (s *PurchaseService) ListPurchases(ctx context.Context, supplierID *int64, fromDate, toDate *time.Time) ([]models.Purchase, error) {
	return s.repo.ListPurchases(ctx, supplierID, fromDate, toDate)
}

// GetPurchase retrieves a single purchase with its line items.
func (s *PurchaseService) GetPurchase(ctx context.Context, id int64) (*models.Purchase, error) {
	purchase, err := s.repo.GetPurchaseByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPurchaseNotFound
		}
		return nil, err
	}

	details, err := s.repo.GetPurchaseDetails(ctx, id)
	if err != nil {
		return nil, err
	}
	purchase.Details = details

	return purchase, nil
}

// UpdatePurchase updates an existing purchase order, atomically reverting previous line items and stock/cost contributions, deleting old details, updating the header, inserting new details, and applying new stock and weighted average costs.
func (s *PurchaseService) UpdatePurchase(ctx context.Context, id int64, req PurchaseRequest) error {
	if id <= 0 {
		return ErrPurchaseNotFound
	}
	if err := validatePurchaseRequest(req); err != nil {
		return err
	}

	existing, err := s.repo.GetPurchaseByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPurchaseNotFound
		}
		return fmt.Errorf("failed to retrieve existing purchase: %w", err)
	}

	oldDetails, err := s.repo.GetPurchaseDetails(ctx, id)
	if err != nil {
		return fmt.Errorf("failed to retrieve old purchase details: %w", err)
	}

	oldLanded := oldDetailsLandedValues(existing, oldDetails)
	resolved := resolvePurchaseTaxes(req)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	// 1. Revert previous purchase detail stock and landed cost contributions
	for i, oldItem := range oldDetails {
		convFactor := oldItem.ConversionFactor
		if convFactor <= 0 {
			convFactor = 1.0
		}
		oldBaseQty := oldItem.QuantityPurchased * convFactor
		oldPurchaseValue := oldLanded[i]

		currentStock, currentAvgCost, err := s.repo.GetProductStockAndCost(ctx, tx, oldItem.ProductID)
		if err != nil {
			return fmt.Errorf("failed to retrieve stock/cost for product %d: %w", oldItem.ProductID, err)
		}

		revertedStock := currentStock - oldBaseQty
		revertedValue := (currentStock * currentAvgCost) - oldPurchaseValue
		var revertedAvgCost float64
		if revertedStock > 0 && revertedValue > 0 {
			revertedAvgCost = revertedValue / revertedStock
		} else if revertedStock > 0 {
			revertedAvgCost = currentAvgCost
		} else {
			revertedAvgCost = 0
		}

		if err := s.repo.UpdateProductAverageCost(ctx, tx, oldItem.ProductID, revertedAvgCost); err != nil {
			return fmt.Errorf("failed to revert average cost for product %d: %w", oldItem.ProductID, err)
		}

		if err := s.repo.DeductStock(ctx, tx, oldItem.ProductID, oldBaseQty); err != nil {
			return fmt.Errorf("failed to deduct stock for product %d: %w", oldItem.ProductID, err)
		}
	}

	// 2. Remove old purchase details
	if err := s.repo.DeletePurchaseDetails(ctx, tx, id); err != nil {
		return fmt.Errorf("failed to delete old purchase details: %w", err)
	}

	// 3. Update purchase header
	purchaseDate := existing.PurchaseDate
	if req.PurchaseDate != nil {
		purchaseDate = *req.PurchaseDate
	}

	p := &models.Purchase{
		ID:            id,
		SupplierID:    req.SupplierID,
		PurchaseDate:  purchaseDate,
		InvoiceNumber: req.InvoiceNumber,
		TotalAmount:   resolved.totalAmount,
		TaxAmount:     resolved.headerTaxAmount,
		TaxIncluded:   resolved.taxIncluded,
		Notes:         req.Notes,
	}

	if err := s.repo.UpdatePurchase(ctx, tx, p); err != nil {
		return fmt.Errorf("failed to update purchase header: %w", err)
	}

	// 4. Insert new purchase details, increment stock, and recompute weighted average cost
	for i, item := range req.Items {
		convFactor := item.ConversionFactor
		if convFactor <= 0 {
			convFactor = 1.0
		}

		pd := &models.PurchaseDetail{
			PurchaseID:        id,
			ProductID:         item.ProductID,
			PurchaseUnitID:    item.PurchaseUnitID,
			QuantityPurchased: item.QuantityPurchased,
			UnitCost:          item.UnitCost,
			ConversionFactor:  convFactor,
			TaxRate:           item.TaxRate,
			TaxAmount:         resolved.lineTaxes[i],
		}

		if _, err := s.repo.CreatePurchaseDetail(ctx, tx, pd); err != nil {
			return fmt.Errorf("failed to insert purchase detail for product %d: %w", item.ProductID, err)
		}

		currentStock, currentAvgCost, err := s.repo.GetProductStockAndCost(ctx, tx, item.ProductID)
		if err != nil {
			return fmt.Errorf("failed to retrieve product stock and cost for product %d: %w", item.ProductID, err)
		}

		baseQty := item.QuantityPurchased * convFactor
		newPurchaseValue := resolved.landedValues[i]
		baseUnitCost := newPurchaseValue / baseQty

		var newAvgCost float64
		if currentStock <= 0 {
			newAvgCost = baseUnitCost
		} else {
			totalPrevValue := currentStock * currentAvgCost
			newTotalStock := currentStock + baseQty
			if newTotalStock > 0 {
				newAvgCost = (totalPrevValue + newPurchaseValue) / newTotalStock
			} else {
				newAvgCost = baseUnitCost
			}
		}

		if err := s.repo.UpdateProductAverageCost(ctx, tx, item.ProductID, newAvgCost); err != nil {
			return fmt.Errorf("failed to update average cost for product %d: %w", item.ProductID, err)
		}

		if err := s.repo.AddStock(ctx, tx, item.ProductID, baseQty); err != nil {
			return fmt.Errorf("failed to increment stock for product %d: %w", item.ProductID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit purchase update transaction: %w", err)
	}

	return nil
}
