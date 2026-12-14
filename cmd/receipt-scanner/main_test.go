package main

import "testing"

func TestParseConfig(t *testing.T) {
	tests := []struct {
		name             string
		args             []string
		wantAddr         string
		wantModel        string
		wantEmbedModel   string
		wantTarget       string
		wantDatasetDir   string
		wantSynonymsPath string
		wantOpen         bool
		wantErr          bool
	}{
		{
			name:           "Defaults",
			args:           nil,
			wantAddr:       "127.0.0.1:8095",
			wantModel:      "qwen3-vl:4b-instruct",
			wantEmbedModel: "bge-m3",
			wantTarget:     "https://api.ayurami.com",
			wantOpen:       false,
		},
		{
			name:             "Custom flags including dataset, synonyms, and embed model",
			args:             []string{"-addr", "127.0.0.1:9001", "-model", "qwen2.5vl:7b", "-embed-model", "qwen3-embedding:0.6b", "-target", "http://localhost:8082", "-dataset", "/tmp/golden", "-synonyms", "/tmp/syn.json", "-open"},
			wantAddr:         "127.0.0.1:9001",
			wantModel:        "qwen2.5vl:7b",
			wantEmbedModel:   "qwen3-embedding:0.6b",
			wantTarget:       "http://localhost:8082",
			wantDatasetDir:   "/tmp/golden",
			wantSynonymsPath: "/tmp/syn.json",
			wantOpen:         true,
		},
		{
			name:    "Unknown flag returns error",
			args:    []string{"-bogus"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseConfig(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if cfg.addr != tt.wantAddr || cfg.model != tt.wantModel || cfg.embedModel != tt.wantEmbedModel || cfg.targetAPI != tt.wantTarget || cfg.datasetDir != tt.wantDatasetDir || cfg.synonymsPath != tt.wantSynonymsPath || cfg.openApp != tt.wantOpen {
				t.Errorf("parseConfig() = %+v, want addr=%s model=%s embed=%s target=%s dataset=%s synonyms=%s open=%v", cfg, tt.wantAddr, tt.wantModel, tt.wantEmbedModel, tt.wantTarget, tt.wantDatasetDir, tt.wantSynonymsPath, tt.wantOpen)
			}
		})
	}
}
