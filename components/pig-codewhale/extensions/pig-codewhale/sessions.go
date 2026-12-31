package pigcodewhale

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	codewhaleLinkCustomType = "codewhale-session-link"
	maxSessionScanFiles     = 60
	maxPublishedSessions    = 40
	maxSessionLineBytes     = 4 * 1024 * 1024

	interactiveSessionMode = "agent"
	maxSessionRoleBytes    = 4 * 1024
	maxAgentProfileBytes   = 64 * 1024
	maxSessionRoleIDLen    = 64
	maxRoleDisplayNameLen  = 80
)

// SessionSummary describes a CodeWhale, PiG, or linked bidirectional session.
type SessionSummary struct {
	ID            string       `json:"id"`
	Source        string       `json:"source"` // "codewhale" | "pig" | "linked"
	Title         string       `json:"title"`
	Cwd           string       `json:"cwd,omitempty"`
	Mode          string       `json:"mode,omitempty"`
	Role          *SessionRole `json:"role,omitempty"`
	Active        bool         `json:"active,omitempty"`
	UpdatedAt     string       `json:"updatedAt,omitempty"`
	Path          string       `json:"path,omitempty"`
	CodeWhalePath string       `json:"codewhalePath,omitempty"`
	PigPath       string       `json:"pigPath,omitempty"`
	MessageCount  int          `json:"messageCount,omitempty"`
}

// SessionRole is the identity a person gives one conversation. It is saved
// with the conversation and fixed after the first message; it is guidance for
// the model and never changes permissions.
type SessionRole struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Text        string `json:"text"`
	SourcePath  string `json:"sourcePath,omitempty"`
	SHA256      string `json:"sha256"`
}

// LinkedSession tracks an active PiG session linked to a CodeWhale JSONL session
// for append-only bidirectional write-back.
type LinkedSession struct {
	CodeWhaleID   string
	CodeWhalePath string
	PigPath       string
}

type sessionMessageRecord struct {
	Type        string       `json:"type"`
	ID          string       `json:"id,omitempty"`
	Role        string       `json:"role,omitempty"`
	Content     string       `json:"content,omitempty"`
	Text        string       `json:"text,omitempty"`
	Title       string       `json:"title,omitempty"`
	Cwd         string       `json:"cwd,omitempty"`
	Mode        string       `json:"mode,omitempty"`
	SessionRole *SessionRole `json:"sessionRole,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
	Source      string       `json:"source,omitempty"`
}

// ResolvePigAgentDir returns PIG_CODING_AGENT_DIR if set, else ~/.pig/agent.
func ResolvePigAgentDir(homeDir string) string {
	if env := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); env != "" {
		return env
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return filepath.Join(".pig", "agent")
	}
	return filepath.Join(homeDir, ".pig", "agent")
}

// IsNonInteractiveSessionMode reports whether mode names a non-interactive
// exec or stream-json session that stays hidden from default session lists.
func IsNonInteractiveSessionMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "exec", "stream-json":
		return true
	default:
		return false
	}
}

// IsSessionHiddenFromDefaultLists reports whether a session is a
// non-interactive exec/stream-json session that has not been promoted by an
// interactive resume. Older sessions without a mode stay visible.
func IsSessionHiddenFromDefaultLists(s SessionSummary) bool {
	return !s.Active && IsNonInteractiveSessionMode(s.Mode)
}

// DiscoverSessions scans both CodeWhale (~/.codewhale/sessions/*.jsonl) and
// PiG (~/.pig/agent/sessions/**/*.jsonl) sessions, sorted newest-first.
// Non-interactive exec/stream-json sessions are hidden until resumed
// interactively (the active session file, or a promoted session mode).
func DiscoverSessions(cwHome, pigAgentDir, activeSessionFile string, linked *LinkedSession) []SessionSummary {
	var out []SessionSummary

	// 1. Scan CodeWhale sessions (~/.codewhale/sessions/*.jsonl).
	cwDir := filepath.Join(cwHome, "sessions")
	if entries, err := os.ReadDir(cwDir); err == nil {
		count := 0
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			if count >= maxSessionScanFiles {
				break
			}
			count++
			fullPath := filepath.Join(cwDir, e.Name())
			sum := parseCodeWhaleSessionFile(fullPath)
			if linked != nil && linked.CodeWhalePath == fullPath {
				sum.Source = "linked"
				sum.Active = true
				sum.PigPath = linked.PigPath
			}
			if activeSessionFile != "" && activeSessionFile == fullPath {
				sum.Active = true
			}
			out = append(out, sum)
		}
	}

	// 2. Scan PiG sessions (<pigAgentDir>/sessions/**/*.jsonl).
	pigDir := filepath.Join(pigAgentDir, "sessions")
	pigCount := 0
	_ = filepath.WalkDir(pigDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if pigCount >= maxSessionScanFiles {
			return nil
		}
		pigCount++
		if linked != nil && linked.PigPath == path {
			return nil
		}
		sum := parsePigSessionFile(path)
		if activeSessionFile != "" && activeSessionFile == path {
			sum.Active = true
		}
		out = append(out, sum)
		return nil
	})

	visible := out[:0]
	for _, sum := range out {
		if IsSessionHiddenFromDefaultLists(sum) {
			continue
		}
		visible = append(visible, sum)
	}
	out = visible
	sort.Slice(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	if len(out) > maxPublishedSessions {
		out = out[:maxPublishedSessions]
	}
	return out
}

func parseCodeWhaleSessionFile(path string) SessionSummary {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	sum := SessionSummary{
		ID:            base,
		Source:        "codewhale",
		Title:         "Untitled CodeWhale session",
		Path:          path,
		CodeWhalePath: path,
	}
	if info, err := os.Stat(path); err == nil {
		sum.UpdatedAt = info.ModTime().UTC().Format(time.RFC3339)
	}

	f, err := os.Open(path)
	if err != nil {
		return sum
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxSessionLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec sessionMessageRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.ID != "" && rec.Type == "session" {
			sum.ID = rec.ID
		}
		if rec.Mode != "" {
			sum.Mode = rec.Mode
		}
		if rec.SessionRole != nil {
			cp := *rec.SessionRole
			sum.Role = &cp
		}
		if rec.Cwd != "" && sum.Cwd == "" {
			sum.Cwd = rec.Cwd
		}
		if rec.Title != "" {
			sum.Title = truncateRunes(rec.Title, 72)
		}
		if rec.Timestamp != "" && rec.Timestamp > sum.UpdatedAt {
			sum.UpdatedAt = rec.Timestamp
		}
		if rec.Role == "user" || rec.Role == "assistant" {
			sum.MessageCount++
			if sum.Title == "Untitled CodeWhale session" && rec.Role == "user" {
				txt := strings.TrimSpace(rec.Content)
				if txt == "" {
					txt = strings.TrimSpace(rec.Text)
				}
				if txt != "" {
					sum.Title = truncateRunes(firstLine(txt), 72)
				}
			}
		}
	}
	return sum
}

func parsePigSessionFile(path string) SessionSummary {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	sum := SessionSummary{
		ID:      base,
		Source:  "pig",
		Title:   "Untitled PiG session",
		Path:    path,
		PigPath: path,
	}
	if info, err := os.Stat(path); err == nil {
		sum.UpdatedAt = info.ModTime().UTC().Format(time.RFC3339)
	}

	f, err := os.Open(path)
	if err != nil {
		return sum
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxSessionLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if t, _ := m["type"].(string); t == "session" {
			if id, _ := m["id"].(string); id != "" {
				sum.ID = id
			}
			if cwd, _ := m["cwd"].(string); cwd != "" {
				sum.Cwd = cwd
			}
			if mode, _ := m["mode"].(string); mode != "" {
				sum.Mode = mode
			}
		}
		if t, _ := m["type"].(string); t == "session_role" {
			if raw, ok := m["sessionRole"]; ok {
				buf, err := json.Marshal(raw)
				if err == nil {
					var role SessionRole
					if json.Unmarshal(buf, &role) == nil && role.ID != "" {
						sum.Role = &role
					}
				}
			}
		}
		if t, _ := m["type"].(string); t == "session_info" {
			if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
				sum.Title = truncateRunes(strings.TrimSpace(name), 72)
			}
		}
		if t, _ := m["type"].(string); t == "message" {
			sum.MessageCount++
			if sum.Title == "Untitled PiG session" {
				if msg, ok := m["message"].(map[string]any); ok {
					if role, _ := msg["role"].(string); role == "user" {
						if txt := extractAnyText(msg["content"]); txt != "" {
							sum.Title = truncateRunes(firstLine(txt), 72)
						}
					}
				}
			}
		}
	}
	return sum
}

// PromoteSessionFile marks a hidden exec/stream-json session as interactively
// resumed so it appears in default session lists again.
func PromoteSessionFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	info, _ := os.Stat(path)
	perm := os.FileMode(0o644)
	if info != nil {
		perm = info.Mode().Perm()
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			continue
		}
		if t, _ := obj["type"].(string); t != "session" {
			continue
		}
		mode, _ := obj["mode"].(string)
		if !IsNonInteractiveSessionMode(mode) {
			continue
		}
		obj["mode"] = interactiveSessionMode
		encoded, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		lines[i] = string(encoded)
		changed = true
	}
	if !changed {
		return nil
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(strings.Join(lines, "\n")); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	return os.Rename(tmpPath, path)
}

// ValidateSessionRoleID reports whether id is a valid session role id:
// 1-64 characters of [A-Za-z0-9._-], starting with a letter or digit, and
// without "..".
func ValidateSessionRoleID(id string) bool {
	if len(id) == 0 || len(id) > maxSessionRoleIDLen || strings.Contains(id, "..") {
		return false
	}
	first := id[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || (first >= '0' && first <= '9')) {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// ResolveSessionRole resolves a role id from the workspace or personal role
// and agent-profile folders. The most specific existing source wins.
func ResolveSessionRole(workspace, homeDir, id string) (SessionRole, error) {
	id = strings.TrimSpace(id)
	if !ValidateSessionRoleID(id) {
		return SessionRole{}, fmt.Errorf("role id must be 1-%d characters of [A-Za-z0-9._-] and start with a letter or digit", maxSessionRoleIDLen)
	}
	cwHome := ResolveCodeWhaleHome(homeDir)
	type source struct {
		path      string
		workspace bool
		profile   bool
	}
	sources := []source{
		{path: filepath.Join(workspace, ".codewhale", "roles", id+".md"), workspace: true},
		{path: filepath.Join(workspace, ".codewhale", "agents", id+".toml"), workspace: true, profile: true},
		{path: filepath.Join(cwHome, "roles", id+".md")},
		{path: filepath.Join(cwHome, "agents", id+".toml"), profile: true},
	}
	for _, src := range sources {
		limit := maxSessionRoleBytes
		if src.profile {
			limit = maxAgentProfileBytes
		}
		raw, ok, err := readRoleSource(workspace, src.path, src.workspace, limit)
		if err != nil {
			return SessionRole{}, fmt.Errorf("cannot read role %q: %w", id, err)
		}
		if !ok {
			continue
		}
		if src.profile {
			return parseAgentProfileRole(raw, src.path, id)
		}
		return finishSessionRole(id, raw, src.path)
	}
	return SessionRole{}, fmt.Errorf("unknown role %q: expected .codewhale/roles/%s.md or .codewhale/agents/%s.toml in the workspace, or roles/%s.md or agents/%s.toml in $CODEWHALE_HOME", id, id, id, id, id)
}

func readRoleSource(workspace, path string, workspaceScoped bool, limit int) (string, bool, error) {
	if workspaceScoped {
		rel, err := filepath.Rel(workspace, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return "", false, fmt.Errorf("role path escapes the workspace")
		}
		cur := workspace
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			cur = filepath.Join(cur, part)
			info, err := os.Lstat(cur)
			if err != nil {
				if os.IsNotExist(err) {
					return "", false, nil
				}
				return "", false, err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", false, fmt.Errorf("workspace role file must not be a link")
			}
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("role source must be a regular file")
	}
	if info.Size() > int64(limit) {
		return "", false, fmt.Errorf("role text exceeds the %d-byte limit", limit)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if len(raw) > limit {
		return "", false, fmt.Errorf("role text exceeds the %d-byte limit", limit)
	}
	if !utf8.Valid(raw) {
		return "", false, fmt.Errorf("role file must be readable UTF-8 text")
	}
	return string(raw), true, nil
}

func finishSessionRole(id, text, sourcePath string) (SessionRole, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return SessionRole{}, fmt.Errorf("role text is empty")
	}
	if len(trimmed) > maxSessionRoleBytes {
		return SessionRole{}, fmt.Errorf("role text exceeds the %d-byte limit", maxSessionRoleBytes)
	}
	sum := sha256.Sum256([]byte(trimmed))
	return SessionRole{
		ID:          id,
		DisplayName: firstRoleHeading(trimmed),
		Text:        trimmed,
		SourcePath:  sourcePath,
		SHA256:      hex.EncodeToString(sum[:]),
	}, nil
}

func firstRoleHeading(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			return sanitizeRoleDisplayName(strings.Trim(line, "# "))
		}
		return ""
	}
	return ""
}

func sanitizeRoleDisplayName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= maxRoleDisplayNameLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func parseAgentProfileRole(raw, path, id string) (SessionRole, error) {
	displayName, persona, instructionsText := "", "", ""
	section := ""
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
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
		switch section {
		case "":
			switch key {
			case "display_name":
				displayName = val
			case "name":
				if displayName == "" {
					displayName = val
				}
			case "persona":
				persona = val
			}
		case "instructions":
			if key == "text" {
				instructionsText = val
			}
		}
	}
	text := instructionsText
	if text == "" {
		text = persona
	}
	role, err := finishSessionRole(id, text, path)
	if err != nil {
		return SessionRole{}, err
	}
	if name := sanitizeRoleDisplayName(displayName); name != "" {
		role.DisplayName = name
	}
	return role, nil
}

// Name returns the role's display name, falling back to its id.
func (r SessionRole) Name() string {
	if strings.TrimSpace(r.DisplayName) != "" {
		return r.DisplayName
	}
	return r.ID
}

func (r SessionRole) sourceLabel() string {
	if strings.TrimSpace(r.SourcePath) == "" {
		return "inline text"
	}
	dir := filepath.Base(filepath.Dir(r.SourcePath))
	file := filepath.Base(r.SourcePath)
	if dir == "." || dir == string(filepath.Separator) || dir == "" {
		return file
	}
	return dir + "/" + file
}

// Guidance is the conversation guidance recorded for the model. It is
// guidance only and never grants permissions or tools.
func (r SessionRole) Guidance() string {
	text := escapeRoleEnvelopeTags(strings.TrimSpace(r.Text))
	return fmt.Sprintf(
		"The person chose this session role when the conversation started. It describes the work this conversation owns and the boundaries it keeps. Use it as guidance for the whole conversation. It does not override system, developer, or direct user instructions, and it cannot widen permissions, tools, paths, network access, or approval policy. Role: %s (%s). Source: %s\n\n%s",
		r.Name(), r.ID, r.sourceLabel(), text,
	)
}

func escapeRoleEnvelopeTags(text string) string {
	lower := strings.ToLower(text)
	var b strings.Builder
	last := 0
	for i := range len(text) {
		if lower[i] != '<' {
			continue
		}
		rest := strings.TrimPrefix(lower[i+1:], "/")
		if strings.HasPrefix(rest, "system-reminder") || strings.HasPrefix(rest, "codewhale:") {
			b.WriteString(text[last:i])
			b.WriteString("&lt;")
			last = i + 1
		}
	}
	b.WriteString(text[last:])
	return b.String()
}

// SaveSessionRole appends the resolved role to a JSONL session file so it is
// restored with the conversation.
func SaveSessionRole(path string, role *SessionRole) error {
	if strings.TrimSpace(path) == "" || role == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	cp := *role
	rec := sessionMessageRecord{
		Type:        "session_role",
		SessionRole: &cp,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Source:      "pig-codewhale",
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(raw, '\n'))
	return err
}

// LoadSessionRole returns the latest saved role in path, or nil when none is
// recorded.
func LoadSessionRole(path string) (*SessionRole, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var role *SessionRole
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxSessionLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec sessionMessageRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.SessionRole != nil && rec.SessionRole.ID != "" {
			cp := *rec.SessionRole
			role = &cp
		}
	}
	if err := sc.Err(); err != nil {
		return role, err
	}
	return role, nil
}

// AppendCodeWhaleTurn appends a turn event to a linked CodeWhale session JSONL file
// in append-only mode so upstream CodeWhale can resume seamlessly.
func AppendCodeWhaleTurn(cwPath, role, text string) error {
	if strings.TrimSpace(cwPath) == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cwPath), 0o755); err != nil {
		return err
	}
	rec := sessionMessageRecord{
		Type:      "message",
		Role:      role,
		Content:   text,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Source:    "pig-codewhale",
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(cwPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(raw, '\n'))
	return err
}

// ReadCodeWhaleTranscript reads user/assistant messages from a CodeWhale JSONL session.
func ReadCodeWhaleTranscript(cwPath string) ([]sessionMessageRecord, error) {
	f, err := os.Open(cwPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var msgs []sessionMessageRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxSessionLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec sessionMessageRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.Role == "user" || rec.Role == "assistant" {
			if rec.Content == "" && rec.Text != "" {
				rec.Content = rec.Text
			}
			msgs = append(msgs, rec)
		}
	}
	return msgs, sc.Err()
}

// FindSessionByID resolves a session by exact ID or unique prefix.
func FindSessionByID(sessions []SessionSummary, query string) (SessionSummary, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return SessionSummary{}, fmt.Errorf("session id required")
	}
	var matches []SessionSummary
	for _, s := range sessions {
		if s.ID == q {
			return s, nil
		}
		if strings.HasPrefix(strings.ToLower(s.ID), strings.ToLower(q)) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return SessionSummary{}, fmt.Errorf("ambiguous session prefix %q (%d matches)", q, len(matches))
	}
	return SessionSummary{}, fmt.Errorf("session %q not found", q)
}

func extractAnyText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		var parts []string
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["text"].(string); strings.TrimSpace(t) != "" {
					parts = append(parts, strings.TrimSpace(t))
				}
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}
