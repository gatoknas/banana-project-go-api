package receiptscanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynonymStoreLifecycle(t *testing.T) {
	tests := []struct {
		name        string
		seedContent string
		useDefault  bool
		wantKey     string
		wantVal     string
		wantErr     bool
	}{
		{
			name:    "Missing file seeds starter synonyms.json with Colombian defaults",
			wantKey: "guineo",
			wantVal: "banano",
		},
		{
			name:        "Wrapped JSON merges user custom overrides over defaults",
			seedContent: `{"synonyms":{"guineo":"banano criollo","plta":"platano verde"}}`,
			wantKey:     "plta",
			wantVal:     "platano verde",
		},
		{
			name:        "Flat JSON map is also accepted for manual editing",
			seedContent: `{"cbll":"cebolla cabezona"}`,
			wantKey:     "cbll",
			wantVal:     "cebolla cabezona",
		},
		{
			name:        "Corrupt JSON returns error",
			seedContent: `{invalid`,
			wantErr:     true,
		},
		{
			name:       "Default path resolves under user config dir",
			useDefault: true,
			wantKey:    "plat",
			wantVal:    "platano",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if !tt.useDefault {
				path = filepath.Join(t.TempDir(), "synonyms.json")
				if tt.seedContent != "" {
					if err := os.WriteFile(path, []byte(tt.seedContent), 0o600); err != nil {
						t.Fatalf("WriteFile() error = %v", err)
					}
				}
			}

			store, err := NewSynonymStore(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewSynonymStore() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if tt.useDefault && !strings.HasSuffix(store.Path(), filepath.Join("ayurami-receipt-scanner", "synonyms.json")) {
				t.Errorf("default Path() = %q", store.Path())
			}
			snap := store.Snapshot()
			if got := snap[tt.wantKey]; got != tt.wantVal {
				t.Errorf("Snapshot()[%q] = %q, want %q", tt.wantKey, got, tt.wantVal)
			}
		})
	}
}

func TestExpandSynonyms(t *testing.T) {
	tests := []struct {
		name string
		in   string
		dict map[string]string
		want string
	}{
		{
			name: "Expands Colombian POS abbreviations using defaults when dict is nil",
			in:   "LIC CER POKER LTN IVA 18",
			dict: nil,
			want: "lic cerveza poker lata iva 18",
		},
		{
			name: "Expands multi-word alias and OCR typo token",
			in:   "BOLSA BIO TSO SOSTENIBLE",
			dict: DefaultSynonyms(),
			want: "bolsa biodegradable t50 sostenible",
		},
		{
			name: "Expands regional produce synonym",
			in:   "PLAT VDE / GUINEO",
			dict: DefaultSynonyms(),
			want: "platano verde banano",
		},
		{
			name: "Empty dictionary returns normalized text unchanged",
			in:   "Guineo",
			dict: map[string]string{},
			want: "guineo",
		},
		{
			name: "Blank input returns empty string",
			in:   "   ",
			dict: nil,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExpandSynonyms(tt.in, tt.dict); got != tt.want {
				t.Errorf("ExpandSynonyms(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
