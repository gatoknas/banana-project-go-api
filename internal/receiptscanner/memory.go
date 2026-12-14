package receiptscanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"org.banana.project/api/internal/models"
)

// MemorySchemaVersion identifies the current on-disk memory.json schema (v2).
const MemorySchemaVersion = 2

// SupplierProductStat tracks purchase frequency and recency for a (supplier, product) pair.
type SupplierProductStat struct {
	Count    int       `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
}

// MemoryData holds locally learned supplier aliases, per-supplier and global product aliases,
// supplier purchase history, and conversion factors.
// Stored strictly outside the git repository in the user's local config directory.
type MemoryData struct {
	SchemaVersion          int                                       `json:"schemaVersion"`
	ProductAliases         map[string]int64                          `json:"productAliases"`
	SupplierAliases        map[string]int64                          `json:"supplierAliases"`
	SupplierProductAliases map[string]map[string]int64               `json:"supplierProductAliases"`
	SupplierHistory        map[string]map[string]SupplierProductStat `json:"supplierHistory"`
	ConversionFactors      map[string]float64                        `json:"conversionFactors"`
	HistoryBackfilled      bool                                      `json:"historyBackfilled"`
	// Synonyms is injected from synonyms.json at match time and intentionally omitted from memory.json.
	Synonyms map[string]string `json:"-"`
}

// PurchaseMemoryInput carries confirmed supplier and line-item context to update Memory v2.
type PurchaseMemoryInput struct {
	SupplierID      int64
	RawSupplierName string
	RawSupplierNIT  string
	PurchaseDate    time.Time
	Items           []PurchaseSubmissionItem
}

// MemoryStore manages thread-safe persistence of MemoryData in a local JSON file.
type MemoryStore struct {
	path string
	mu   sync.RWMutex
	data MemoryData
}

// NewMemoryStore initializes a MemoryStore backed by path (if empty, resolves a default path under os.UserConfigDir).
// Existing v1 memory.json files are automatically migrated to v2 without losing any learned aliases or conversion factors.
func NewMemoryStore(path string) (*MemoryStore, error) {
	if path == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("failed to locate user config directory: %w", err)
		}
		path = filepath.Join(cfgDir, "ayurami-receipt-scanner", "memory.json")
	}

	s := &MemoryStore{
		path: path,
		data: newEmptyMemoryData(),
	}
	if err := s.Load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the filesystem path of the memory JSON file.
func (s *MemoryStore) Path() string {
	return s.path
}

// Load reads persisted memory from disk if the file exists and migrates legacy v1 files to v2.
func (s *MemoryStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("failed to read memory file: %w", err)
	}

	var loaded MemoryData
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return fmt.Errorf("failed to parse memory file: %w", err)
	}
	migrated := loaded.SchemaVersion < MemorySchemaVersion
	ensureMemoryMaps(&loaded)
	loaded.SchemaVersion = MemorySchemaVersion
	s.data = loaded

	if migrated {
		return s.saveLocked()
	}
	return nil
}

// Snapshot returns a deep copy of the current in-memory maps safe for concurrent reads.
func (s *MemoryStore) Snapshot() MemoryData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneMemoryData(s.data)
}

// NeedsHistoryBackfill reports whether historical purchase details have not yet been backfilled into SupplierHistory.
func (s *MemoryStore) NeedsHistoryBackfill() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.data.HistoryBackfilled
}

// RecordSubmission persists confirmed product aliases and conversion factors (backward-compatible wrapper).
func (s *MemoryStore) RecordSubmission(items []PurchaseSubmissionItem) error {
	return s.RecordPurchaseSubmission(PurchaseMemoryInput{
		PurchaseDate: time.Now().UTC(),
		Items:        items,
	})
}

// RecordPurchaseSubmission persists confirmed supplier aliases, supplier-scoped and global product aliases,
// supplier purchase history, and conversion factors.
func (s *MemoryStore) RecordPurchaseSubmission(in PurchaseMemoryInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ensureMemoryMaps(&s.data)
	seenAt := in.PurchaseDate
	if seenAt.IsZero() {
		seenAt = time.Now().UTC()
	}

	changed := false

	// 1. Learn supplier aliases (OCR name and NIT).
	if in.SupplierID > 0 {
		if nameKey := NormalizeText(in.RawSupplierName); len(nameKey) >= 3 {
			if prev, ok := s.data.SupplierAliases[nameKey]; !ok || prev != in.SupplierID {
				s.data.SupplierAliases[nameKey] = in.SupplierID
				changed = true
			}
		}
		if nitDigits := NormalizeDigits(cleanTaxID(in.RawSupplierNIT)); len(nitDigits) >= 7 {
			nitKey := SupplierNITAliasKey(nitDigits)
			if prev, ok := s.data.SupplierAliases[nitKey]; !ok || prev != in.SupplierID {
				s.data.SupplierAliases[nitKey] = in.SupplierID
				changed = true
			}
		}
	}

	supKey := ""
	if in.SupplierID > 0 {
		supKey = strconv.FormatInt(in.SupplierID, 10)
	}

	// 2. Learn product aliases (supplier-scoped + global fallback), supplier history, and conversion factors.
	for _, it := range in.Items {
		if it.ProductID <= 0 {
			continue
		}
		if key := NormalizeText(CleanProductDescription(it.RawDescription)); key != "" {
			if prev, ok := s.data.ProductAliases[key]; !ok || prev != it.ProductID {
				s.data.ProductAliases[key] = it.ProductID
				changed = true
			}
			if supKey != "" {
				if s.data.SupplierProductAliases[supKey] == nil {
					s.data.SupplierProductAliases[supKey] = make(map[string]int64)
				}
				if prev, ok := s.data.SupplierProductAliases[supKey][key]; !ok || prev != it.ProductID {
					s.data.SupplierProductAliases[supKey][key] = it.ProductID
					changed = true
				}
			}
		}
		if supKey != "" {
			if s.data.SupplierHistory[supKey] == nil {
				s.data.SupplierHistory[supKey] = make(map[string]SupplierProductStat)
			}
			prodKey := strconv.FormatInt(it.ProductID, 10)
			stat := s.data.SupplierHistory[supKey][prodKey]
			stat.Count++
			if seenAt.After(stat.LastSeen) {
				stat.LastSeen = seenAt.UTC()
			}
			s.data.SupplierHistory[supKey][prodKey] = stat
			changed = true
		}
		if it.PurchaseUnitID != nil && *it.PurchaseUnitID > 0 && it.ConversionFactor > 0 {
			convKey := ConversionKey(it.ProductID, *it.PurchaseUnitID)
			if prev, ok := s.data.ConversionFactors[convKey]; !ok || prev != it.ConversionFactor {
				s.data.ConversionFactors[convKey] = it.ConversionFactor
				changed = true
			}
		}
	}

	if !changed {
		return nil
	}
	return s.saveLocked()
}

// RecordBackfillPurchases populates SupplierHistory from historical purchases fetched via GET /api/v1/purchases/{id}.
// It runs once (marking HistoryBackfilled = true) and returns the number of line items recorded.
func (s *MemoryStore) RecordBackfillPurchases(purchases []models.Purchase) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.data.HistoryBackfilled {
		return 0, nil
	}
	ensureMemoryMaps(&s.data)

	recorded := 0
	for _, p := range purchases {
		if p.SupplierID <= 0 {
			continue
		}
		supKey := strconv.FormatInt(p.SupplierID, 10)
		if s.data.SupplierHistory[supKey] == nil {
			s.data.SupplierHistory[supKey] = make(map[string]SupplierProductStat)
		}
		seenAt := p.PurchaseDate.UTC()
		for _, d := range p.Details {
			if d.ProductID <= 0 {
				continue
			}
			prodKey := strconv.FormatInt(d.ProductID, 10)
			stat := s.data.SupplierHistory[supKey][prodKey]
			stat.Count++
			if seenAt.After(stat.LastSeen) {
				stat.LastSeen = seenAt
			}
			s.data.SupplierHistory[supKey][prodKey] = stat
			recorded++
		}
	}
	s.data.HistoryBackfilled = true
	if err := s.saveLocked(); err != nil {
		return recorded, err
	}
	return recorded, nil
}

// ConversionKey builds the stable map key for a (productId, unitId) pair.
func ConversionKey(productID, unitID int64) string {
	return fmt.Sprintf("%d:%d", productID, unitID)
}

// SupplierNITAliasKey builds the stable SupplierAliases map key for a normalized NIT digit sequence.
func SupplierNITAliasKey(nitDigits string) string {
	return "nit:" + nitDigits
}

func (s *MemoryStore) saveLocked() error {
	s.data.SchemaVersion = MemorySchemaVersion
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal memory data: %w", err)
	}
	return writeFileAtomic(s.path, raw)
}

func ensureMemoryMaps(m *MemoryData) {
	if m.ProductAliases == nil {
		m.ProductAliases = make(map[string]int64)
	}
	if m.SupplierAliases == nil {
		m.SupplierAliases = make(map[string]int64)
	}
	if m.SupplierProductAliases == nil {
		m.SupplierProductAliases = make(map[string]map[string]int64)
	}
	if m.SupplierHistory == nil {
		m.SupplierHistory = make(map[string]map[string]SupplierProductStat)
	}
	if m.ConversionFactors == nil {
		m.ConversionFactors = make(map[string]float64)
	}
}
