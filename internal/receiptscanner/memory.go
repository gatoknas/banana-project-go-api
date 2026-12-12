package receiptscanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// MemoryData holds locally learned receipt-to-product aliases and last-used conversion factors.
// Stored strictly outside the git repository in the user's local config directory.
type MemoryData struct {
	ProductAliases    map[string]int64   `json:"productAliases"`
	ConversionFactors map[string]float64 `json:"conversionFactors"`
}

// MemoryStore manages thread-safe persistence of MemoryData in a local JSON file.
type MemoryStore struct {
	path string
	mu   sync.RWMutex
	data MemoryData
}

// NewMemoryStore initializes a MemoryStore backed by path (if empty, resolves a default path under os.UserConfigDir).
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
		data: MemoryData{
			ProductAliases:    make(map[string]int64),
			ConversionFactors: make(map[string]float64),
		},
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

// Load reads persisted memory from disk if the file exists.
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
	if loaded.ProductAliases == nil {
		loaded.ProductAliases = make(map[string]int64)
	}
	if loaded.ConversionFactors == nil {
		loaded.ConversionFactors = make(map[string]float64)
	}
	s.data = loaded
	return nil
}

// Snapshot returns a copy of the current in-memory maps safe for concurrent reads.
func (s *MemoryStore) Snapshot() MemoryData {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cp := MemoryData{
		ProductAliases:    make(map[string]int64, len(s.data.ProductAliases)),
		ConversionFactors: make(map[string]float64, len(s.data.ConversionFactors)),
	}
	for k, v := range s.data.ProductAliases {
		cp.ProductAliases[k] = v
	}
	for k, v := range s.data.ConversionFactors {
		cp.ConversionFactors[k] = v
	}
	return cp
}

// RecordSubmission persists confirmed product aliases and conversion factors from a submitted purchase.
func (s *MemoryStore) RecordSubmission(items []PurchaseSubmissionItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	for _, it := range items {
		if it.ProductID <= 0 {
			continue
		}
		if key := NormalizeText(CleanProductDescription(it.RawDescription)); key != "" {
			if prev, ok := s.data.ProductAliases[key]; !ok || prev != it.ProductID {
				s.data.ProductAliases[key] = it.ProductID
				changed = true
			}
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

// ConversionKey builds the stable map key for a (productId, unitId) pair.
func ConversionKey(productID, unitID int64) string {
	return fmt.Sprintf("%d:%d", productID, unitID)
}

func (s *MemoryStore) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create memory directory: %w", err)
	}
	encoded, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal memory data: %w", err)
	}
	if err := os.WriteFile(s.path, encoded, 0644); err != nil {
		return fmt.Errorf("failed to write memory file: %w", err)
	}
	return nil
}
