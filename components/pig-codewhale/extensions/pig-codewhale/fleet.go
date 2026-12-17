package pigcodewhale

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CanonicalFleetRoles defines the supported role-based model routing slots.
var CanonicalFleetRoles = []string{"planner", "coder", "reviewer", "fast"}

// CodeWhaleConfig holds read-only settings parsed from ~/.codewhale/config.toml
// merged with workspace .codewhale/fleets.json.
type CodeWhaleConfig struct {
	CodeWhaleHome string            `json:"codewhaleHome"`
	DefaultMode   PermissionMode    `json:"defaultMode"`
	DefaultModel  string            `json:"defaultModel,omitempty"`
	ActiveRole    string            `json:"activeRole"`
	Roles         map[string]string `json:"roles"`
	Verbosity     string            `json:"verbosity,omitempty"`     // "normal" | "concise" | "lean"
	ChromeDensity string            `json:"chromeDensity,omitempty"` // "comfortable" | "quiet"
	ConfigSources []string          `json:"configSources,omitempty"`
	IgnoredFiles  []string          `json:"ignoredFiles,omitempty"`
	Warnings      []string          `json:"warnings,omitempty"`
}

// NormalizeVerbosity validates a config.toml root verbosity value.
func NormalizeVerbosity(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "normal", "concise", "lean":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// NormalizeChromeDensity validates a config.toml root chrome_density value.
func NormalizeChromeDensity(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "comfortable", "quiet":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// FleetFile is the JSON schema stored in <cwd>/.codewhale/fleets.json.
type FleetFile struct {
	ActiveRole string            `json:"activeRole,omitempty"`
	Roles      map[string]string `json:"roles"`
}

// DefaultFleetRoles returns sensible default role-to-model mappings.
func DefaultFleetRoles() map[string]string {
	return map[string]string{
		"planner":  "claude-sonnet-4-5",
		"coder":    "deepseek-chat",
		"reviewer": "claude-sonnet-4-5",
		"fast":     "deepseek-flash",
	}
}

// ResolveCodeWhaleHome returns $CODEWHALE_HOME if set, else ~/.codewhale.
func ResolveCodeWhaleHome(homeDir string) string {
	if env := strings.TrimSpace(os.Getenv("CODEWHALE_HOME")); env != "" {
		return env
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return ".codewhale"
	}
	return filepath.Join(homeDir, ".codewhale")
}

// LoadCodeWhaleConfig loads configuration read-only from ~/.codewhale/config.toml
// and, only when projectTrusted is true, overlays workspace <cwd>/.codewhale/fleets.json.
// It NEVER mutates config.toml.
func LoadCodeWhaleConfig(cwd, homeDir string, projectTrusted bool) CodeWhaleConfig {
	cwHome := ResolveCodeWhaleHome(homeDir)
	cfg := CodeWhaleConfig{
		CodeWhaleHome: cwHome,
		DefaultMode:   ModeAcceptEdits,
		ActiveRole:    "coder",
		Roles:         DefaultFleetRoles(),
		Verbosity:     "normal",
		ChromeDensity: "comfortable",
	}

	// 1. Read-only drop-in from ~/.codewhale/config.toml
	tomlPath := filepath.Join(cwHome, "config.toml")
	if raw, err := os.ReadFile(tomlPath); err == nil {
		cfg.ConfigSources = append(cfg.ConfigSources, tomlPath)
		parseCodeWhaleTOML(string(raw), &cfg)
	}

	// 2. Workspace .codewhale/fleets.json overlay (only under explicit project trust).
	if cwd != "" {
		fleetPath := filepath.Join(cwd, ".codewhale", "fleets.json")
		if _, statErr := os.Stat(fleetPath); statErr == nil {
			if !projectTrusted {
				cfg.IgnoredFiles = append(cfg.IgnoredFiles, ".codewhale/fleets.json")
			} else if raw, err := os.ReadFile(fleetPath); err == nil {
				var ff FleetFile
				if err := json.Unmarshal(raw, &ff); err != nil {
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("invalid %s: %v", fleetPath, err))
				} else {
					cfg.ConfigSources = append(cfg.ConfigSources, fleetPath)
					for role, model := range ff.Roles {
						r := normalizeDeclaredFleetRole(role)
						if r != "" && strings.TrimSpace(model) != "" {
							cfg.Roles[r] = strings.TrimSpace(model)
						}
					}
					if r := normalizeFleetRole(ff.ActiveRole); r != "" {
						if _, ok := cfg.Roles[r]; ok {
							cfg.ActiveRole = r
						} else {
							cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("ignored unknown activeRole in %s", fleetPath))
						}
					}
				}
			}
		}
	}

	// Ensure ActiveRole is always one of the declared role names, never free text.
	if _, ok := cfg.Roles[cfg.ActiveRole]; !ok {
		cfg.ActiveRole = "coder"
	}

	return cfg
}

// parseCodeWhaleTOML is a lightweight, zero-dependency TOML reader for CodeWhale's
// config.toml supporting top-level keys (default_mode, mode, model, active_role)
// and [fleet] / [fleet.roles] tables.
func parseCodeWhaleTOML(content string, cfg *CodeWhaleConfig) {
	section := ""
	for _, rawLine := range strings.Split(content, "\n") {
		line := stripTOMLComment(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		val := unquoteTOMLValue(strings.TrimSpace(line[eq+1:]))
		if val == "" {
			continue
		}

		switch section {
		case "":
			switch key {
			case "default_mode", "mode", "permission_mode", "permission_posture":
				if parsed, ok := ParseMode(val); ok {
					cfg.DefaultMode = parsed
				}
			case "model", "default_model":
				cfg.DefaultModel = val
			case "active_role", "fleet_role":
				if r := normalizeFleetRole(val); r != "" {
					if _, ok := cfg.Roles[r]; ok {
						cfg.ActiveRole = r
					}
				}
			case "verbosity":
				if v, ok := NormalizeVerbosity(val); ok {
					cfg.Verbosity = v
				}
			case "chrome_density":
				if d, ok := NormalizeChromeDensity(val); ok {
					cfg.ChromeDensity = d
				}
			}
		case "fleet", "fleet.roles":
			switch key {
			case "active_role", "default_role":
				if r := normalizeFleetRole(val); r != "" {
					if _, ok := cfg.Roles[r]; ok {
						cfg.ActiveRole = r
					}
				}
			default:
				if r := normalizeDeclaredFleetRole(key); r != "" {
					cfg.Roles[r] = val
				}
			}
		case "permissions":
			if key == "mode" || key == "posture" || key == "default_mode" {
				if parsed, ok := ParseMode(val); ok {
					cfg.DefaultMode = parsed
				}
			}
		}
	}
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble && c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLValue(val string) string {
	if len(val) >= 2 {
		if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
			return val[1 : len(val)-1]
		}
	}
	return val
}

func normalizeFleetRole(role string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	switch r {
	case "planner", "plan", "architect":
		return "planner"
	case "coder", "code", "implement", "worker":
		return "coder"
	case "reviewer", "review", "audit":
		return "reviewer"
	case "fast", "quick", "explore", "flash":
		return "fast"
	default:
		return r
	}
}

// normalizeDeclaredFleetRole normalizes a role name and validates that it is
// safe for use as a fleet role identifier (alphanumeric, '-', '_'; max 32 chars).
func normalizeDeclaredFleetRole(role string) string {
	r := normalizeFleetRole(role)
	if r == "" || len(r) > 32 {
		return ""
	}
	for i := range len(r) {
		c := r[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return ""
		}
	}
	return r
}

// SaveWorkspaceFleet persists the workspace fleet role map to <cwd>/.codewhale/fleets.json.
// SaveWorkspaceFleet persists the workspace fleet role map to <cwd>/.codewhale/fleets.json
// atomically via os.CreateTemp while preserving existing file permissions.
func SaveWorkspaceFleet(cwd string, activeRole string, roles map[string]string) error {
	if strings.TrimSpace(cwd) == "" {
		return fmt.Errorf("cannot save fleet config: empty workspace directory")
	}
	dir := filepath.Join(cwd, ".codewhale")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ff := FleetFile{
		ActiveRole: activeRole,
		Roles:      roles,
	}
	raw, err := json.MarshalIndent(ff, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	path := filepath.Join(dir, "fleets.json")
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmpFile, err := os.CreateTemp(dir, ".fleets-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	return os.Rename(tmpPath, path)
}

// FormatFleetStatus renders a concise multi-line summary of the active fleet roles.
func FormatFleetStatus(activeRole string, roles map[string]string, sources []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CodeWhale Multi-Model Fleet (active role: %s)\n", activeRole)
	keys := make([]string, 0, len(roles))
	seen := make(map[string]bool)
	for _, canon := range CanonicalFleetRoles {
		if _, ok := roles[canon]; ok {
			keys = append(keys, canon)
			seen[canon] = true
		}
	}
	var extra []string
	for k := range roles {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	keys = append(keys, extra...)

	for _, r := range keys {
		marker := "  "
		if r == activeRole {
			marker = "* "
		}
		fmt.Fprintf(&b, "%s%-10s -> %s\n", marker, r, roles[r])
	}
	if len(sources) > 0 {
		fmt.Fprintf(&b, "Sources: %s", strings.Join(sources, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}
