package pigcodewhale

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// isProjectExplicitlyTrusted enforces explicit project trust before reading
// project-local CodeWhale files.
//
// PiG's host IsProjectTrusted() only requires a trust prompt for PiG's own
// project files under .pig/.pi (internal/codingagent/trust_manager.go:33-42)
// and returns true when no such files exist and no decision is stored
// (coding/cli/cli_runtime_build.go:205-211, coding/cli/project_trust.go:44-50:
// saved == nil || *saved).
//
// Therefore this helper requires:
//  1. ctx.IsProjectTrusted() == true with nil error; AND
//  2. either an explicit stored decision == true for cwd or its nearest
//     ancestor in <agentDir>/trust.json (matching ProjectTrustStore.GetEntry,
//     internal/codingagent/trust_manager.go:307-330), OR
//     defaultProjectTrust == "always" in <agentDir>/settings.json.
func isProjectExplicitlyTrusted(ctx sdk.Context, cwd, homeDir string) bool {
	if strings.TrimSpace(cwd) == "" {
		return false
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return false
	}
	return hasExplicitProjectTrust(cwd, ResolvePigAgentDir(homeDir))
}

// hasExplicitProjectTrust checks <agentDir>/trust.json (nearest ancestor walk,
// mirroring ProjectTrustStore.GetEntry at internal/codingagent/trust_manager.go:307-330)
// and falls back to <agentDir>/settings.json defaultProjectTrust == "always".
func hasExplicitProjectTrust(cwd, agentDir string) bool {
	if strings.TrimSpace(cwd) == "" || strings.TrimSpace(agentDir) == "" {
		return false
	}
	if decision, ok := lookupTrustStoreDecision(agentDir, cwd); ok {
		return decision
	}
	return hasDefaultProjectTrustAlways(agentDir)
}

func lookupTrustStoreDecision(agentDir, cwd string) (bool, bool) {
	trustPath := filepath.Join(agentDir, "trust.json")
	raw, err := os.ReadFile(trustPath)
	if err != nil {
		return false, false
	}
	raw = stripUTF8BOM(raw)
	var data map[string]*bool
	if err := json.Unmarshal(raw, &data); err != nil || len(data) == 0 {
		return false, false
	}

	// Build normalized lookup map for matching (case-folded on Windows/macOS).
	byKey := make(map[string]*bool, len(data))
	for k, v := range data {
		if v == nil {
			continue
		}
		nk := trustPathKey(canonicalTrustPath(k))
		if nk != "" {
			byKey[nk] = v
		}
	}
	if len(byKey) == 0 {
		return false, false
	}

	current := canonicalTrustPath(cwd)
	for {
		if v, ok := byKey[trustPathKey(current)]; ok && v != nil {
			return *v, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false, false
		}
		current = parent
	}
}

func hasDefaultProjectTrustAlways(agentDir string) bool {
	settingsPath := filepath.Join(agentDir, "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return false
	}
	raw = stripUTF8BOM(raw)
	var settings struct {
		DefaultProjectTrust string `json:"defaultProjectTrust"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(settings.DefaultProjectTrust), "always")
}

func canonicalTrustPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func trustPathKey(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

func stripUTF8BOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}
