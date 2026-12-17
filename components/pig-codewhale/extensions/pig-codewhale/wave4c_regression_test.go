package pigcodewhale

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPigletManifestKeepsBuiltInToolsAndPiGv095Schema(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "..", "..", "piglets", "pig-codewhale", "piglet.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	manifest := string(raw)
	if strings.Contains(manifest, "tools: []") {
		t.Fatalf("piglet.yaml must not set tools: [], which strips all built-in tools leaving CodeWhale with 0 tools")
	}
	if strings.Contains(manifest, "projectTrust:") {
		t.Fatalf("piglet.yaml must not contain unsupported PiG v0.9.5 field projectTrust:")
	}
}
