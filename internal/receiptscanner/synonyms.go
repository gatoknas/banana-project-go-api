package receiptscanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// DefaultSynonyms returns a fresh copy of the built-in Colombian produce, grocery,
// and thermal-POS abbreviation/synonym mappings used during product matching.
func DefaultSynonyms() map[string]string {
	return map[string]string{
		"guineo":   "banano",
		"bananas":  "banano",
		"bonanas":  "banano",
		"cambur":   "banano",
		"plat":     "platano",
		"platanos": "platano",
		"vde":      "verde",
		"cbll":     "cebolla",
		"ceb":      "cebolla",
		"bio":      "biodegradable",
		"blo":      "biodegradable",
		"tso":      "t50",
		"cer":      "cerveza",
		"cerv":     "cerveza",
		"ltn":      "lata",
		"agu":      "aguila",
		"aguilltn": "aguila lata",
		"vele":     "veleno",
		"pq":       "paquete",
		"pau":      "paquete",
		"pao":      "paquete",
		"po":       "paquete",
		"cj":       "caja",
		"cu":       "caja",
		"und":      "unidad",
		"uno":      "unidad",
		"gde":      "grande",
		"peq":      "pequena",
		"refri":    "refrigerada",
		"liq":      "liquido",
		"vaini":    "vainilla",
		"cond":     "condensada",
		"lech":     "leche",
		"gal":      "galleta",
		"serv":     "servilleta",
		"cuch":     "cuchara",
		"bol":      "bolsa",
		"mza":      "manzana",
		"nar":      "naranja",
		"lim":      "limon",
		"marac":    "maracuya",
		"aguac":    "aguacate",
		"pech":     "pechuga",
		"qso":      "queso",
	}
}

// SynonymFile represents the user-editable JSON schema stored on disk in synonyms.json.
type SynonymFile struct {
	Synonyms map[string]string `json:"synonyms"`
}

// SynonymStore manages loading and persisting the editable local synonym/abbreviation dictionary
// strictly outside the git repository under os.UserConfigDir by default.
type SynonymStore struct {
	path string
	mu   sync.RWMutex
	dict map[string]string
}

// DefaultSynonymsPath resolves the default user-local editable synonyms.json path.
func DefaultSynonymsPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to locate user config directory: %w", err)
	}
	return filepath.Join(cfgDir, "ayurami-receipt-scanner", "synonyms.json"), nil
}

// NewSynonymStore loads an editable synonyms.json file, merging built-in defaults with any user overrides.
// If the file does not exist yet, it seeds a starter editable file with DefaultSynonyms().
func NewSynonymStore(path string) (*SynonymStore, error) {
	if path == "" {
		resolved, err := DefaultSynonymsPath()
		if err != nil {
			return nil, err
		}
		path = resolved
	}
	s := &SynonymStore{
		path: path,
		dict: DefaultSynonyms(),
	}
	if err := s.Load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the filesystem path of synonyms.json.
func (s *SynonymStore) Path() string {
	return s.path
}

// Load merges persisted user synonyms over built-in defaults (creating a starter file if absent).
func (s *SynonymStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	merged := DefaultSynonyms()
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.dict = merged
			return s.saveLocked()
		}
		return fmt.Errorf("failed to read synonyms file: %w", err)
	}

	var parsed SynonymFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("failed to parse synonyms file: %w", err)
	}
	// Also support flat map JSON {"guineo":"banano"} if the user edits the file directly without a wrapper.
	source := parsed.Synonyms
	if source == nil {
		var flat map[string]string
		if flatErr := json.Unmarshal(raw, &flat); flatErr == nil {
			source = flat
		}
	}
	for k, v := range source {
		nk := NormalizeText(k)
		nv := NormalizeText(v)
		if nk != "" && nv != "" {
			merged[nk] = nv
		}
	}
	s.dict = merged
	return nil
}

// Snapshot returns a concurrency-safe copy of the active synonym dictionary.
func (s *SynonymStore) Snapshot() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cp := make(map[string]string, len(s.dict))
	for k, v := range s.dict {
		cp[k] = v
	}
	return cp
}

func (s *SynonymStore) saveLocked() error {
	raw, err := json.MarshalIndent(SynonymFile{Synonyms: s.dict}, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal synonyms file: %w", err)
	}
	return writeFileAtomic(s.path, raw)
}

// ExpandSynonyms normalizes text and expands any known abbreviation or synonym tokens using dict
// (falling back to DefaultSynonyms when dict is nil).
func ExpandSynonyms(text string, dict map[string]string) string {
	norm := NormalizeText(text)
	if norm == "" {
		return ""
	}
	if dict == nil {
		dict = DefaultSynonyms()
	}
	if len(dict) == 0 {
		return norm
	}
	tokens := strings.Fields(norm)
	out := make([]string, 0, len(tokens)+2)
	for _, tok := range tokens {
		if repl, ok := dict[tok]; ok && repl != "" {
			out = append(out, strings.Fields(repl)...)
		} else {
			out = append(out, tok)
		}
	}
	return strings.Join(out, " ")
}
