package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/sheets"
)

type DashboardRepository interface {
	GetKPIs(ctx context.Context, now time.Time) (models.DashboardKPIs, error)
	GetSalesTimeline(ctx context.Context, from, to time.Time) ([]models.SalesTimelineEntry, error)
	GetPaymentMethodBreakdown(ctx context.Context, from, to time.Time) ([]models.PaymentMethodEntry, error)
	GetTopProducts(ctx context.Context, from, to time.Time, limit int) ([]models.TopProductEntry, error)
	GetCategoryBreakdown(ctx context.Context, from, to time.Time) ([]models.CategoryEntry, error)
	GetPurchasesVsSales(ctx context.Context, from, to time.Time) ([]models.PurchasesVsSalesEntry, error)
	GetIncomeVsPurchasesChart(ctx context.Context, from, to time.Time) ([]models.IncomeVsPurchasesChartEntry, error)
	GetInventoryAlerts(ctx context.Context, limit int) ([]models.InventoryAlertEntry, error)
}

type SQLDashboardRepository struct {
	db *sql.DB
}

func NewSQLDashboardRepository(db *sql.DB) *SQLDashboardRepository {
	return &SQLDashboardRepository{db: db}
}

func (r *SQLDashboardRepository) GetKPIs(ctx context.Context, now time.Time) (models.DashboardKPIs, error) {
	var kpis models.DashboardKPIs
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	endOfDay := startOfDay.Add(24 * time.Hour)
	startOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())

	// 1. Today's Revenue and Transactions
	salesQuery := `
		SELECT COALESCE(SUM(total_amount), 0), COUNT(*)
		FROM sales
		WHERE sale_date >= $1 AND sale_date < $2`
	err := r.db.QueryRowContext(ctx, salesQuery, startOfDay, endOfDay).Scan(&kpis.TodayRevenue, &kpis.TodayTransactions)
	if err != nil && err != sql.ErrNoRows {
		return kpis, err
	}

	if kpis.TodayTransactions > 0 {
		kpis.AverageTicket = kpis.TodayRevenue / float64(kpis.TodayTransactions)
	}

	// 2. Low Stock Products Count
	lowStockQuery := `
		SELECT COUNT(*)
		FROM inventories i
		JOIN products p ON i.product_id = p.id
		WHERE p.is_for_sale = true AND i.current_stock <= i.minimum_stock`
	err = r.db.QueryRowContext(ctx, lowStockQuery).Scan(&kpis.LowStockProducts)
	if err != nil && err != sql.ErrNoRows {
		return kpis, err
	}

	// 3. Month Purchases Total
	purchasesQuery := `
		SELECT COALESCE(SUM(total_amount), 0)
		FROM purchases
		WHERE purchase_date >= $1`
	err = r.db.QueryRowContext(ctx, purchasesQuery, startOfMonth).Scan(&kpis.MonthPurchasesTotal)
	if err != nil && err != sql.ErrNoRows {
		return kpis, err
	}

	// 4. Active Users Count
	usersQuery := `SELECT COUNT(*) FROM users WHERE is_active = true`
	err = r.db.QueryRowContext(ctx, usersQuery).Scan(&kpis.ActiveUsers)
	if err != nil && err != sql.ErrNoRows {
		return kpis, err
	}

	return kpis, nil
}

func (r *SQLDashboardRepository) GetSalesTimeline(ctx context.Context, from, to time.Time) ([]models.SalesTimelineEntry, error) {
	query := `
		SELECT TO_CHAR(sale_date, 'YYYY-MM-DD') AS day,
		       COALESCE(SUM(total_amount), 0) AS revenue,
		       COUNT(*) AS count
		FROM sales
		WHERE sale_date >= $1 AND sale_date <= $2
		GROUP BY TO_CHAR(sale_date, 'YYYY-MM-DD')
		ORDER BY day ASC`

	rows, err := r.db.QueryContext(ctx, query, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]models.SalesTimelineEntry, 0)
	for rows.Next() {
		var entry models.SalesTimelineEntry
		if err := rows.Scan(&entry.Date, &entry.Revenue, &entry.Count); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (r *SQLDashboardRepository) GetPaymentMethodBreakdown(ctx context.Context, from, to time.Time) ([]models.PaymentMethodEntry, error) {
	query := `
		SELECT COALESCE(payment_method, 'Other') AS method,
		       COUNT(*) AS count,
		       COALESCE(SUM(total_amount), 0) AS amount
		FROM sales
		WHERE sale_date >= $1 AND sale_date <= $2
		GROUP BY payment_method
		ORDER BY amount DESC`

	rows, err := r.db.QueryContext(ctx, query, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]models.PaymentMethodEntry, 0)
	for rows.Next() {
		var entry models.PaymentMethodEntry
		if err := rows.Scan(&entry.Method, &entry.Count, &entry.Amount); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (r *SQLDashboardRepository) GetTopProducts(ctx context.Context, from, to time.Time, limit int) ([]models.TopProductEntry, error) {
	if limit <= 0 {
		limit = 10
	}
	query := `
		SELECT p.id,
		       p.name,
		       COALESCE(SUM(sd.quantity), 0) AS total_quantity,
		       COALESCE(SUM(sd.subtotal), 0) AS total_revenue
		FROM sale_details sd
		JOIN sales s ON sd.sale_id = s.id
		JOIN products p ON sd.product_id = p.id
		WHERE s.sale_date >= $1 AND s.sale_date <= $2
		GROUP BY p.id, p.name
		ORDER BY total_quantity DESC
		LIMIT $3`

	rows, err := r.db.QueryContext(ctx, query, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]models.TopProductEntry, 0)
	for rows.Next() {
		var entry models.TopProductEntry
		if err := rows.Scan(&entry.ProductID, &entry.ProductName, &entry.TotalQuantity, &entry.TotalRevenue); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (r *SQLDashboardRepository) GetCategoryBreakdown(ctx context.Context, from, to time.Time) ([]models.CategoryEntry, error) {
	query := `
		SELECT c.id,
		       c.name,
		       COALESCE(SUM(sd.subtotal), 0) AS total_revenue,
		       COUNT(DISTINCT s.id) AS count
		FROM sale_details sd
		JOIN sales s ON sd.sale_id = s.id
		JOIN products p ON sd.product_id = p.id
		JOIN categories c ON p.category_id = c.id
		WHERE s.sale_date >= $1 AND s.sale_date <= $2
		GROUP BY c.id, c.name
		ORDER BY total_revenue DESC`

	rows, err := r.db.QueryContext(ctx, query, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]models.CategoryEntry, 0)
	for rows.Next() {
		var entry models.CategoryEntry
		if err := rows.Scan(&entry.CategoryID, &entry.CategoryName, &entry.TotalRevenue, &entry.Count); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// GetPurchasesVsSales returns a continuous chronological monthly series comparing
// purchases against combined revenue (POS sales + bank email_receipts) in Colombia time
// over the half-open window [from, to). Empty months within the range are zero-filled.
func (r *SQLDashboardRepository) GetPurchasesVsSales(ctx context.Context, from, to time.Time) ([]models.PurchasesVsSalesEntry, error) {
	if !from.Before(to) {
		return []models.PurchasesVsSalesEntry{}, nil
	}

	fromCOT := from.In(sheets.Colombia)
	toCOT := to.In(sheets.Colombia)
	startMonth := time.Date(fromCOT.Year(), fromCOT.Month(), 1, 0, 0, 0, 0, sheets.Colombia)

	monthCount := (toCOT.Year()-startMonth.Year())*12 + int(toCOT.Month()-startMonth.Month())
	if toCOT.Day() > 1 || toCOT.Hour() > 0 || toCOT.Minute() > 0 || toCOT.Second() > 0 || toCOT.Nanosecond() > 0 {
		monthCount++
	}
	if monthCount < 1 {
		monthCount = 1
	}

	// Query monthly combined sales (POS sales + email_receipts) in America/Bogota
	salesQuery := `
		SELECT month, COALESCE(SUM(amount), 0) AS sales
		FROM (
			SELECT TO_CHAR(sale_date AT TIME ZONE 'America/Bogota', 'YYYY-MM') AS month,
			       total_amount AS amount
			FROM sales
			WHERE sale_date >= $1 AND sale_date < $2
			UNION ALL
			SELECT TO_CHAR(COALESCE(transaction_date, received_at) AT TIME ZONE 'America/Bogota', 'YYYY-MM') AS month,
			       COALESCE(amount, 0) AS amount
			FROM email_receipts
			WHERE COALESCE(transaction_date, received_at) >= $1
			  AND COALESCE(transaction_date, received_at) < $2
		) AS combined_sales
		GROUP BY month
		ORDER BY month ASC`

	salesRows, err := r.db.QueryContext(ctx, salesQuery, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to query monthly sales and receipts: %w", err)
	}
	defer salesRows.Close()

	salesMap := make(map[string]float64, monthCount)
	for salesRows.Next() {
		var m string
		var amt float64
		if err := salesRows.Scan(&m, &amt); err != nil {
			return nil, fmt.Errorf("failed to scan monthly sales row: %w", err)
		}
		salesMap[m] = amt
	}
	if err := salesRows.Err(); err != nil {
		return nil, fmt.Errorf("monthly sales rows iteration error: %w", err)
	}

	// Query monthly purchases in America/Bogota
	purchasesQuery := `
		SELECT TO_CHAR(purchase_date AT TIME ZONE 'America/Bogota', 'YYYY-MM') AS month,
		       COALESCE(SUM(total_amount), 0) AS purchases
		FROM purchases
		WHERE purchase_date >= $1 AND purchase_date < $2
		GROUP BY TO_CHAR(purchase_date AT TIME ZONE 'America/Bogota', 'YYYY-MM')
		ORDER BY month ASC`

	purchasesRows, err := r.db.QueryContext(ctx, purchasesQuery, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to query monthly purchases: %w", err)
	}
	defer purchasesRows.Close()

	purchasesMap := make(map[string]float64, monthCount)
	for purchasesRows.Next() {
		var m string
		var amt float64
		if err := purchasesRows.Scan(&m, &amt); err != nil {
			return nil, fmt.Errorf("failed to scan monthly purchases row: %w", err)
		}
		purchasesMap[m] = amt
	}
	if err := purchasesRows.Err(); err != nil {
		return nil, fmt.Errorf("monthly purchases rows iteration error: %w", err)
	}

	// Build continuous chronological monthly series (zero-filling months with no activity)
	entries := make([]models.PurchasesVsSalesEntry, 0, monthCount)
	for cur := startMonth; cur.Before(toCOT); cur = cur.AddDate(0, 1, 0) {
		m := cur.Format("2006-01")
		entries = append(entries, models.PurchasesVsSalesEntry{
			Month:     m,
			Purchases: purchasesMap[m],
			Sales:     salesMap[m],
		})
	}

	return entries, nil
}

// GetIncomeVsPurchasesChart returns daily income from email receipts vs purchases for the given date range.
func (r *SQLDashboardRepository) GetIncomeVsPurchasesChart(ctx context.Context, from, to time.Time) ([]models.IncomeVsPurchasesChartEntry, error) {
	// Query income from email_receipts
	incomeQuery := `
		SELECT 
			day,
			SUM(COALESCE(amount, 0)) AS income
		FROM (
			SELECT 
				COALESCE(transaction_date, received_at) AS day,
				amount
			FROM email_receipts
		) AS sub
		WHERE day >= $1 AND day < $2
		GROUP BY day
		ORDER BY day ASC`

	incomeRows, err := r.db.QueryContext(ctx, incomeQuery, from, to)
	if err != nil {
		return nil, err
	}
	defer incomeRows.Close()

	incomeMap := make(map[string]float64)
	for incomeRows.Next() {
		var day string
		var inc float64
		if err := incomeRows.Scan(&day, &inc); err != nil {
			return nil, err
		}
		incomeMap[day] = inc
	}
	if err := incomeRows.Err(); err != nil {
		return nil, err
	}

	// Query purchase amounts from purchases
	purchaseQuery := `
		SELECT 
			DATE(purchase_date) AS day,
			COALESCE(SUM(total_amount), 0) AS purchase
		FROM purchases
		WHERE purchase_date >= $1 AND purchase_date < $2
		GROUP BY day
		ORDER BY day ASC`

	purchaseRows, err := r.db.QueryContext(ctx, purchaseQuery, from, to)
	if err != nil {
		return nil, err
	}
	defer purchaseRows.Close()

	purchaseMap := make(map[string]float64)
	for purchaseRows.Next() {
		var day string
		var pur float64
		if err := purchaseRows.Scan(&day, &pur); err != nil {
			return nil, err
		}
		purchaseMap[day] = pur
	}
	if err := purchaseRows.Err(); err != nil {
		return nil, err
	}

	// Combine all unique days
	daysSet := make(map[string]struct{})
	for day := range incomeMap {
		daysSet[day] = struct{}{}
	}
	for day := range purchaseMap {
		daysSet[day] = struct{}{}
	}

	// Create a slice of days and sort it
	var days []string
	for day := range daysSet {
		days = append(days, day)
	}
	// Sort the days (they are in YYYY-MM-DD format, so lexicographic sort works)
	sort.Strings(days)

	// Build the result slice
	entries := make([]models.IncomeVsPurchasesChartEntry, 0, len(days))
	for _, day := range days {
		entries = append(entries, models.IncomeVsPurchasesChartEntry{
			Date:         day,
			IncomeAmount: incomeMap[day],
			PurchaseAmount: purchaseMap[day],
		})
	}

	return entries, nil
}

func (r *SQLDashboardRepository) GetInventoryAlerts(ctx context.Context, limit int) ([]models.InventoryAlertEntry, error) {
	if limit <= 0 {
		limit = 15
	}
	query := `
		SELECT p.id,
		       p.name,
		       i.current_stock,
		       i.minimum_stock,
		       COALESCE(u.abbreviation, 'und') AS unit
		FROM inventories i
		JOIN products p ON i.product_id = p.id
		LEFT JOIN units_of_measure u ON p.unit_of_measure_id = u.id
		WHERE i.current_stock <= i.minimum_stock
		ORDER BY (i.minimum_stock - i.current_stock) DESC
		LIMIT $1`

	rows, err := r.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]models.InventoryAlertEntry, 0)
	for rows.Next() {
		var entry models.InventoryAlertEntry
		if err := rows.Scan(&entry.ProductID, &entry.ProductName, &entry.CurrentStock, &entry.MinimumStock, &entry.Unit); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
