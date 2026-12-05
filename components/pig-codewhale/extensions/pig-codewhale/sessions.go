package pigcodewhale

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	codewhaleLinkCustomType = "codewhale-session-link"
	maxSessionScanFiles     = 60
	maxPublishedSessions    = 40
	maxSessionLineBytes     = 4 * 1024 * 1024
)

// SessionSummary describes a CodeWhale, PiG, or linked bidirectional session.
type SessionSummary struct {
	ID            string `json:"id"`
	Source        string `json:"source"` // "codewhale" | "pig" | "linked"
	Title         string `json:"title"`
	Cwd           string `json:"cwd,omitempty"`
	Active        bool   `json:"active,omitempty"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
	Path          string `json:"path,omitempty"`
	CodeWhalePath string `json:"codewhalePath,omitempty"`
	PigPath       string `json:"pigPath,omitempty"`
	MessageCount  int    `json:"messageCount,omitempty"`
}

// LinkedSession tracks an active PiG session linked to a CodeWhale JSONL session
// for append-only bidirectional write-back.
type LinkedSession struct {
	CodeWhaleID   string
	CodeWhalePath string
	PigPath       string
}

type sessionMessageRecord struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	Role      string `json:"role,omitempty"`
	Content   string `json:"content,omitempty"`
	Text      string `json:"text,omitempty"`
	Title     string `json:"title,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	Source    string `json:"source,omitempty"`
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

// DiscoverSessions scans both CodeWhale (~/.codewhale/sessions/*.jsonl) and
// PiG (~/.pig/agent/sessions/**/*.jsonl) sessions, sorted newest-first.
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
