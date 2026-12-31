package pigcodewhale

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	// DefaultAutoReviewDecisionMinConfidence is the minimum decision-model
	// confidence required before Auto-Review acts on its answer.
	DefaultAutoReviewDecisionMinConfidence = 0.75
	// DefaultAutoReviewDecisionTimeoutSecs is the decision-model timeout.
	DefaultAutoReviewDecisionTimeoutSecs = 90
	// MaxAutoReviewDecisionTimeoutSecs caps the decision-model timeout.
	MaxAutoReviewDecisionTimeoutSecs = 300

	retiredFleetRolesWarning = "config.toml table `[fleet.roles]` is ignored; define custom roles in `[fleet.profiles]` and set tools and time limits on the task"
	retiredRegistryChannel   = "registry"
)

// CanonicalFleetRoles defines the supported role-based model routing slots.
var CanonicalFleetRoles = []string{"planner", "coder", "reviewer", "fast"}

// CodeWhaleConfig holds read-only settings parsed from ~/.codewhale/config.toml
// merged with workspace .codewhale/fleets.json.
type CodeWhaleConfig struct {
	CodeWhaleHome      string                   `json:"codewhaleHome"`
	DefaultMode        PermissionMode           `json:"defaultMode"`
	DefaultModel       string                   `json:"defaultModel,omitempty"`
	ActiveRole         string                   `json:"activeRole"`
	Roles              map[string]string        `json:"roles"`
	Verbosity          string                   `json:"verbosity,omitempty"`     // "normal" | "concise" | "lean"
	ChromeDensity      string                   `json:"chromeDensity,omitempty"` // "comfortable" | "quiet"
	CloudFacts         CloudFactsConfig         `json:"cloudFacts,omitempty"`
	AutoReviewDecision AutoReviewDecisionConfig `json:"autoReviewDecision,omitempty"`
	ConfigSources      []string                 `json:"configSources,omitempty"`
	IgnoredFiles       []string                 `json:"ignoredFiles,omitempty"`
	Warnings           []string                 `json:"warnings,omitempty"`
}

// CloudFactsConfig mirrors the [cloud_facts] table's recognised settings.
type CloudFactsConfig struct {
	Enabled  *bool  `json:"enabled,omitempty"`
	Channel  string `json:"channel,omitempty"`
	URL      string `json:"url,omitempty"`
	TTLHours int    `json:"ttlHours,omitempty"`
}

// AutoReviewDecisionConfig mirrors the opt-in [auto_review.decision] guardian
// route. An unset route leaves the text reviewer as the default.
type AutoReviewDecisionConfig struct {
	Provider      string   `json:"provider,omitempty"`
	Model         string   `json:"model,omitempty"`
	BaseURL       string   `json:"baseUrl,omitempty"`
	APIKeyEnv     string   `json:"apiKeyEnv,omitempty"`
	MinConfidence *float64 `json:"minConfidence,omitempty"`
	TimeoutSecs   int      `json:"timeoutSecs,omitempty"`
}

// EffectiveMinConfidence returns the configured confidence floor, defaulting to
// DefaultAutoReviewDecisionMinConfidence and clamped to [0, 1].
func (c AutoReviewDecisionConfig) EffectiveMinConfidence() float64 {
	if c.MinConfidence == nil || math.IsNaN(*c.MinConfidence) || math.IsInf(*c.MinConfidence, 0) {
		return DefaultAutoReviewDecisionMinConfidence
	}
	return math.Min(1, math.Max(0, *c.MinConfidence))
}

// EffectiveTimeoutSecs returns the configured timeout, defaulting to
// DefaultAutoReviewDecisionTimeoutSecs and capped at MaxAutoReviewDecisionTimeoutSecs.
func (c AutoReviewDecisionConfig) EffectiveTimeoutSecs() int {
	if c.TimeoutSecs <= 0 {
		return DefaultAutoReviewDecisionTimeoutSecs
	}
	if c.TimeoutSecs > MaxAutoReviewDecisionTimeoutSecs {
		return MaxAutoReviewDecisionTimeoutSecs
	}
	return c.TimeoutSecs
}

// Validate rejects decision-guardian settings that upstream rejects. Empty
// provider or model means the guardian is not configured.
func (c AutoReviewDecisionConfig) Validate() error {
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	model := strings.TrimSpace(c.Model)
	if provider == "" && model == "" {
		return nil
	}
	if provider != "openrouter" && provider != "typesafe" && provider != "typesafe-ai" {
		return errors.New("invalid auto_review.decision.provider: expected \"openrouter\" or \"typesafe\"")
	}
	if model == "" || hasWhitespaceOrControl(model) || len(model) > 256 {
		return errors.New("invalid auto_review.decision.model: expected a non-empty model identifier of at most 256 characters without whitespace or control characters")
	}
	if c.BaseURL != "" && (strings.TrimSpace(c.BaseURL) != c.BaseURL || hasWhitespaceOrControl(c.BaseURL)) {
		return errors.New("invalid auto_review.decision.base_url: expected a non-empty URL without whitespace or control characters")
	}
	if c.APIKeyEnv != "" && (strings.TrimSpace(c.APIKeyEnv) != c.APIKeyEnv || hasWhitespaceOrControl(c.APIKeyEnv)) {
		return errors.New("invalid auto_review.decision.api_key_env: expected an environment variable name without whitespace or control characters")
	}
	if c.MinConfidence != nil && (math.IsNaN(*c.MinConfidence) || math.IsInf(*c.MinConfidence, 0) || *c.MinConfidence < 0 || *c.MinConfidence > 1) {
		return errors.New("invalid auto_review.decision.min_confidence: expected a number between 0 and 1")
	}
	return nil
}

func hasWhitespaceOrControl(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// IsRetiredRegistryURL reports whether raw points at the retired signed
// provider registry endpoint.
func IsRetiredRegistryURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Hostname(), "codewhale.net") {
		return false
	}
	return u.Path == "/api/facts/v1/registry" || u.Path == "/api/facts/v1/registry/"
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
	rolesWarned := false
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

		if section == "fleet.roles" || strings.HasPrefix(section, "fleet.roles.") {
			// Retired role presets still load, but nothing reads them. Keep the
			// config loadable and tell the user where custom roles belong now.
			if !rolesWarned {
				cfg.Warnings = append(cfg.Warnings, retiredFleetRolesWarning)
				rolesWarned = true
			}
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
		case "fleet":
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
		case "cloud_facts":
			switch key {
			case "enabled":
				if b, ok := parseTOMLBool(val); ok {
					cfg.CloudFacts.Enabled = &b
				}
			case "channel":
				cfg.CloudFacts.Channel = val
				if strings.EqualFold(strings.TrimSpace(val), retiredRegistryChannel) {
					cfg.Warnings = append(cfg.Warnings, `[cloud_facts] channel = "registry" was retired; use channel = "stable" or the model list`)
				}
			case "url":
				cfg.CloudFacts.URL = val
				if IsRetiredRegistryURL(val) {
					cfg.Warnings = append(cfg.Warnings, "[cloud_facts] url points at the retired signed provider registry")
				}
			case "ttl_hours":
				if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 {
					cfg.CloudFacts.TTLHours = n
				}
			}
		case "auto_review.decision":
			switch key {
			case "provider":
				cfg.AutoReviewDecision.Provider = val
			case "model":
				cfg.AutoReviewDecision.Model = val
			case "base_url", "baseurl":
				cfg.AutoReviewDecision.BaseURL = val
			case "api_key_env", "apikeyenv":
				cfg.AutoReviewDecision.APIKeyEnv = val
			case "min_confidence", "minconfidence":
				if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
					cfg.AutoReviewDecision.MinConfidence = &f
				} else {
					cfg.Warnings = append(cfg.Warnings, "invalid auto_review.decision.min_confidence: expected a number between 0 and 1")
				}
			case "timeout_secs", "timeoutsecs":
				if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
					cfg.AutoReviewDecision.TimeoutSecs = n
				} else {
					cfg.Warnings = append(cfg.Warnings, "invalid auto_review.decision.timeout_secs: expected a positive integer")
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
	if err := cfg.AutoReviewDecision.Validate(); err != nil {
		cfg.Warnings = append(cfg.Warnings, err.Error())
	}
}

func parseTOMLBool(val string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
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
