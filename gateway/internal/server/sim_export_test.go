package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSimExportTraces(t *testing.T) {
	if os.Getenv("ACPCODE_SIM_EXPORT") == "" {
		t.Skip("set ACPCODE_SIM_EXPORT=1 to export simulator traces")
	}
	dir := filepath.Join("..", "..", "..", "ACPClient", "Tests", "Fixtures", "sim-traces")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, seed := range []uint64{1, 2, 3, 4} {
		result := runSimScriptTrace(t, seed, 12)
		path := filepath.Join(dir, fmt.Sprintf("seed-%d.jsonl", seed))
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		enc := json.NewEncoder(f)
		for _, step := range result.Steps {
			if err := enc.Encode(step); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		finalPath := filepath.Join(dir, fmt.Sprintf("seed-%d-final.json", seed))
		data, err := json.MarshalIndent(result.FinalEvents, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(finalPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
