package receiptscanner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"org.banana.project/api/internal/models"
)

// DatasetSample stores one confirmed receipt capture (raw extraction + user-confirmed truth)
// used by scanner-eval to benchmark OCR and product-mapping accuracy locally.
type DatasetSample struct {
	ID            string             `json:"id"`
	SavedAt       time.Time          `json:"savedAt"`
	PurchaseID    int64              `json:"purchaseId"`
	ImageFile     string             `json:"imageFile"`
	ExtractOpts   ExtractOptions     `json:"extractOpts"`
	ExtractMeta   ExtractMeta        `json:"extractMeta"`
	RawExtraction ExtractedReceipt   `json:"rawExtraction"`
	Confirmed     PurchaseSubmission `json:"confirmed"`
}

// LoadedSample pairs a persisted DatasetSample with its resolved filesystem paths.
type LoadedSample struct {
	Sample    DatasetSample
	Dir       string
	ImagePath string
}

// DatasetStore manages local persistence of golden receipt samples and the reference catalog.
// Samples are stored strictly outside the git repository under os.UserConfigDir by default.
type DatasetStore struct {
	dir string
	mu  sync.Mutex
}

// DefaultDatasetDir resolves the default user-local golden dataset directory outside git.
func DefaultDatasetDir() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to locate user config directory: %w", err)
	}
	return filepath.Join(cfgDir, "ayurami-receipt-scanner", "dataset"), nil
}

// NewDatasetStore constructs a DatasetStore rooted at dir (defaults to DefaultDatasetDir when empty).
func NewDatasetStore(dir string) (*DatasetStore, error) {
	if dir == "" {
		resolved, err := DefaultDatasetDir()
		if err != nil {
			return nil, err
		}
		dir = resolved
	}
	return &DatasetStore{dir: dir}, nil
}

// Dir returns the root directory of the dataset store.
func (s *DatasetStore) Dir() string {
	return s.dir
}

// CatalogPath returns the filesystem path of the persisted reference catalog JSON.
func (s *DatasetStore) CatalogPath() string {
	return filepath.Join(s.dir, "catalog.json")
}

// SamplesDir returns the directory containing individual golden sample folders.
func (s *DatasetStore) SamplesDir() string {
	return filepath.Join(s.dir, "samples")
}

// SaveCatalog atomically saves the reference catalog snapshot (suppliers, products, units, categories)
// so offline evaluations can match against the live catalog without API credentials.
func (s *DatasetStore) SaveCatalog(snap CatalogSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ref := CatalogSnapshot{
		Suppliers:      snap.Suppliers,
		Products:       snap.Products,
		UnitsOfMeasure: snap.UnitsOfMeasure,
		Categories:     snap.Categories,
		Purchases:      make([]models.Purchase, 0),
	}
	if ref.Suppliers == nil {
		ref.Suppliers = make([]models.Supplier, 0)
	}
	if ref.Products == nil {
		ref.Products = make([]models.Product, 0)
	}
	if ref.UnitsOfMeasure == nil {
		ref.UnitsOfMeasure = make([]models.UnitOfMeasure, 0)
	}
	if ref.Categories == nil {
		ref.Categories = make([]models.Category, 0)
	}

	raw, err := json.MarshalIndent(ref, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal catalog snapshot: %w", err)
	}
	return writeFileAtomic(s.CatalogPath(), raw)
}

// LoadCatalog loads a CatalogSnapshot from overridePath (if non-empty) or the dataset's catalog.json.
func (s *DatasetStore) LoadCatalog(overridePath string) (CatalogSnapshot, error) {
	path := overridePath
	if path == "" {
		path = s.CatalogPath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to read catalog file %s: %w", path, err)
	}
	var snap CatalogSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return CatalogSnapshot{}, fmt.Errorf("failed to parse catalog file %s: %w", path, err)
	}
	if snap.Suppliers == nil {
		snap.Suppliers = make([]models.Supplier, 0)
	}
	if snap.Products == nil {
		snap.Products = make([]models.Product, 0)
	}
	if snap.UnitsOfMeasure == nil {
		snap.UnitsOfMeasure = make([]models.UnitOfMeasure, 0)
	}
	if snap.Categories == nil {
		snap.Categories = make([]models.Category, 0)
	}
	if snap.Purchases == nil {
		snap.Purchases = make([]models.Purchase, 0)
	}
	return snap, nil
}

// SaveSample persists one confirmed receipt image and its JSON metadata/truth inside a new sample directory.
func (s *DatasetStore) SaveSample(sample DatasetSample, imgBytes []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sample.SavedAt.IsZero() {
		sample.SavedAt = time.Now().UTC()
	}
	baseID := sample.ID
	if baseID == "" {
		baseID = fmt.Sprintf("%s_purchase_%d", sample.SavedAt.UTC().Format("20060102_150405"), sample.PurchaseID)
	}

	samplesRoot := s.SamplesDir()
	if err := os.MkdirAll(samplesRoot, 0o700); err != nil {
		return "", fmt.Errorf("failed to create dataset samples directory: %w", err)
	}

	sampleID := baseID
	sampleDir := filepath.Join(samplesRoot, sampleID)
	for suffix := 2; ; suffix++ {
		if _, err := os.Stat(sampleDir); errors.Is(err, os.ErrNotExist) {
			break
		}
		sampleID = fmt.Sprintf("%s_%d", baseID, suffix)
		sampleDir = filepath.Join(samplesRoot, sampleID)
	}

	if err := os.MkdirAll(sampleDir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create sample directory: %w", err)
	}

	sample.ID = sampleID
	if len(imgBytes) > 0 {
		ext := detectImageExt(imgBytes)
		sample.ImageFile = "image" + ext
		imgPath := filepath.Join(sampleDir, sample.ImageFile)
		if err := writeFileAtomic(imgPath, imgBytes); err != nil {
			return "", fmt.Errorf("failed to write sample image: %w", err)
		}
	}

	raw, err := json.MarshalIndent(sample, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal dataset sample: %w", err)
	}
	samplePath := filepath.Join(sampleDir, "sample.json")
	if err := writeFileAtomic(samplePath, raw); err != nil {
		return "", fmt.Errorf("failed to write sample metadata: %w", err)
	}
	return sampleDir, nil
}

// LoadSamples reads all valid sample.json entries under <dir>/samples sorted chronologically by folder name.
func (s *DatasetStore) LoadSamples() ([]LoadedSample, error) {
	entries, err := os.ReadDir(s.SamplesDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make([]LoadedSample, 0), nil
		}
		return nil, fmt.Errorf("failed to read dataset samples directory: %w", err)
	}

	dirNames := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			dirNames = append(dirNames, e.Name())
		}
	}
	sort.Strings(dirNames)

	samples := make([]LoadedSample, 0, len(dirNames))
	for _, name := range dirNames {
		sampleDir := filepath.Join(s.SamplesDir(), name)
		samplePath := filepath.Join(sampleDir, "sample.json")
		raw, readErr := os.ReadFile(samplePath)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("failed to read sample %s: %w", samplePath, readErr)
		}
		var sample DatasetSample
		if unmarshalErr := json.Unmarshal(raw, &sample); unmarshalErr != nil {
			return nil, fmt.Errorf("failed to parse sample %s: %w", samplePath, unmarshalErr)
		}
		if sample.ID == "" {
			sample.ID = name
		}
		imgPath := ""
		if sample.ImageFile != "" {
			imgPath = filepath.Join(sampleDir, sample.ImageFile)
		}
		samples = append(samples, LoadedSample{
			Sample:    sample,
			Dir:       sampleDir,
			ImagePath: imgPath,
		})
	}
	return samples, nil
}

func detectImageExt(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return ".png"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp"
	default:
		return ".jpg"
	}
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("failed to write temporary file %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to commit file %s: %w", path, err)
	}
	return nil
}
