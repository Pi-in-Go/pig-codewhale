package frontend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

var sgrColorRegex = regexp.MustCompile(`\x1b\[[0-9;]*m`)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func openTestSession(t *testing.T, cols, rows int, noColor bool, send func(string)) (*codewhaleSession, *syncBuffer) {
	t.Helper()
	buf := &syncBuffer{}
	f := New()
	sess, err := f.Open(fe.Env{
		Out:     buf,
		Columns: cols,
		Send:    send,
		Getenv: func(k string) string {
			if k == "NO_COLOR" && noColor {
				return "1"
			}
			if k == "LINES" {
				return strings.TrimSpace(string(rune('0')))
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	cw := sess.(*codewhaleSession)
	cw.mu.Lock()
	cw.cols = cols
	cw.rows = rows
	cw.mu.Unlock()
	t.Cleanup(func() { _ = cw.Close() })
	return cw, buf
}

func containsBraille(s string) bool {
	for _, r := range s {
		if r >= 0x2800 && r <= 0x28FF {
			return true
		}
	}
	return false
}

func TestFrontendStateExtractionAndNoColorCompliance(t *testing.T) {
	var buf bytes.Buffer
	f := New()
	sess, err := f.Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Getenv: func(k string) string {
			if k == "NO_COLOR" {
				return "1"
			}
			if k == "LINES" {
				return "28"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sess.Close()

	statePayload, _ := json.Marshal(CodeWhaleState{
		Version:       "0.1.0",
		Mode:          "plan",
		ModeLabel:     "Plan",
		FleetRole:     "planner",
		Model:         "claude-sonnet-4-5",
		Cwd:           "/tmp/workspace",
		GitBranch:     "main",
		ReceiptCount:  7,
		SnapshotCount: 3,
	})

	buf.Reset()
	err = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{
				Kind:   fe.Insert,
				Region: fe.RegionDock,
				ID:     "footer",
				Node: fe.Footer{
					Model:             "claude-sonnet-4-5",
					ExtensionStatuses: []string{"codewhale-state:" + string(statePayload)},
				},
			},
			{
				Kind:   fe.Insert,
				Region: fe.RegionDock,
				ID:     "editor",
				Node:   fe.Editor{Text: "", Sendable: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	rendered := buf.String()
	// Must never leak raw codewhale-state: JSON.
	if strings.Contains(rendered, "codewhale-state:") {
		t.Fatalf("raw codewhale-state JSON leaked into terminal output")
	}
	// Must show PiG-CodeWhale header, [Plan] badge, fleet:planner, receipts:7.
	for _, want := range []string{"PiG-CodeWhale", "[Plan]", "fleet:planner", "receipts:7"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered output missing %q", want)
		}
	}
	// NO_COLOR=1 must produce zero SGR color codes.
	if matches := sgrColorRegex.FindAllString(rendered, -1); len(matches) > 0 {
		t.Fatalf("NO_COLOR=1 emitted %d SGR sequences: %v", len(matches), matches[:min(5, len(matches))])
	}
}

func TestShiftTabCyclesModeViaEnvSend(t *testing.T) {
	var sent []string
	var buf bytes.Buffer
	f := Frontend()
	sess, err := f.Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Getenv:  func(string) string { return "" },
		Send: func(text string) {
			sent = append(sent, text)
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sess.Close()

	if !sess.HandleInput("\x1b[Z") {
		t.Fatalf("expected Shift+Tab to be handled")
	}
	if len(sent) != 1 || sent[0] != "/mode cycle" {
		t.Fatalf("expected /mode cycle sent, got %v", sent)
	}
}

func TestResizeSafetyAndColorOutput(t *testing.T) {
	cw, _ := openTestSession(t, 60, 18, false, nil)

	cw.mu.Lock()
	frame := cw.renderScreenLocked(60, 18)
	cw.mu.Unlock()

	if !strings.Contains(frame, "PiG-CodeWhale") {
		t.Fatalf("60x18 render missing PiG-CodeWhale header")
	}
	if !strings.Contains(frame, "[Accept Edits]") {
		t.Fatalf("60x18 render missing default [Accept Edits] posture badge")
	}
	if len(sgrColorRegex.FindAllString(frame, -1)) < 5 {
		t.Fatalf("expected styled SGR output when NO_COLOR is unset")
	}
}

func TestWatermarkCanonicalAndFrameMarkVisibility(t *testing.T) {
	cw, buf := openTestSession(t, 120, 36, false, nil)

	// Empty startup with custom Frame.Mark renders centered braille watermark.
	mark := &fe.Mark{
		Width:  16,
		Height: 14,
		Pixels: []fe.MarkPixel{
			{X: 3, Y: 1, Color: "#111111"},
			{X: 4, Y: 4, Color: "#F8A5C2"},
			{X: 5, Y: 5, Color: "#FFFFFF"},
			{X: 6, Y: 6, Color: "#050505"},
		},
	}
	buf.Reset()
	if err := cw.Apply(fe.Frame{
		Mark: mark,
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	startup := buf.String()
	if !containsBraille(startup) {
		t.Fatalf("expected braille watermark on empty 120x36 startup")
	}

	// Typing into composer hides the watermark.
	buf.Reset()
	if err := cw.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "hello", Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply typing failed: %v", err)
	}
	if containsBraille(buf.String()) {
		t.Fatalf("watermark must hide while typing in composer")
	}

	// Clearing composer again shows watermark until a turn exists; adding MarkdownText hides it permanently.
	buf.Reset()
	if err := cw.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "turn-1", Node: fe.MarkdownText{Text: "Hello from CodeWhale"}},
		},
	}); err != nil {
		t.Fatalf("Apply turn failed: %v", err)
	}
	if containsBraille(buf.String()) {
		t.Fatalf("watermark must hide once a conversation turn exists")
	}
}

func TestLeftSplitSidebarSessionsFleetsReceiptsAndNarrowFallback(t *testing.T) {
	tmpDir := t.TempDir()
	cwDir := filepath.Join(tmpDir, ".codewhale")
	if err := os.MkdirAll(cwDir, 0o755); err != nil {
		t.Fatalf("mkdir .codewhale: %v", err)
	}
	receiptsData := `{"turnIndex":1,"timestamp":"2026-12-05T10:00:00Z","mode":"accept-edits","fleetRole":"coder","prevHash":"genesis","hash":"abc123def4567890"}` + "\n"
	if err := os.WriteFile(filepath.Join(cwDir, "receipts.jsonl"), []byte(receiptsData), 0o644); err != nil {
		t.Fatalf("write receipts.jsonl: %v", err)
	}

	var sent []string
	cw, buf := openTestSession(t, 120, 36, false, func(cmd string) {
		sent = append(sent, cmd)
	})

	stateJSON, _ := json.Marshal(CodeWhaleState{
		Version:      "0.1.0",
		Mode:         "accept-edits",
		ModeLabel:    "Accept Edits",
		FleetRole:    "coder",
		FleetRoles:   map[string]string{"planner": "claude-sonnet-4-5", "coder": "deepseek-chat", "reviewer": "claude-opus-4-1", "fast": "deepseek-flash"},
		Cwd:          tmpDir,
		ReceiptCount: 1,
		Sessions: []SessionSummary{
			{ID: "sess-active", Source: "pig", Title: "Current branch", Active: true},
			{ID: "cw-42", Source: "codewhale", Title: "Refactor receipts", Active: false},
		},
	})
	_ = cw.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Node: fe.Footer{ExtensionStatuses: []string{"codewhale-state:" + string(stateJSON)}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
		},
	})

	// Open sidebar with '←' on empty composer at 120x36 -> docked left-split with '│' divider + right pane.
	buf.Reset()
	if !cw.HandleInput("\x1b[D") {
		t.Fatalf("expected left arrow on empty composer to open sidebar")
	}
	wideView := tui.StripTerminalSequences(buf.String())
	for _, want := range []string{"CodeWhale Sidebar", "Sessions", "Fleets", "Receipts", "Refactor receipts", "│", "PiG-CodeWhale"} {
		if !strings.Contains(wideView, want) {
			t.Fatalf("120x36 left-split sidebar missing %q", want)
		}
	}

	// Move down to cw-42 and press Enter -> sends /takeover cw-42 and closes sidebar.
	cw.HandleInput("\x1b[B")
	cw.HandleInput("\r")
	if len(sent) != 1 || sent[0] != "/takeover cw-42" {
		t.Fatalf("expected /takeover cw-42, got %v", sent)
	}

	// Reopen via Ctrl+X a chord, Tab to Fleets, move to planner (up from coder), Enter -> /fleet use planner.
	if !cw.HandleInput("\x18") || !cw.HandleInput("a") {
		t.Fatalf("expected Ctrl+X a to reopen sidebar")
	}
	buf.Reset()
	cw.HandleInput("\t")
	fleetsView := tui.StripTerminalSequences(buf.String())
	for _, want := range []string{"planner", "coder", "reviewer", "fast", "claude-opus-4-1"} {
		if !strings.Contains(fleetsView, want) {
			t.Fatalf("Fleets tab missing %q", want)
		}
	}
	cw.HandleInput("\x1b[A") // coder -> planner
	cw.HandleInput("\r")
	if len(sent) != 2 || sent[1] != "/fleet use planner" {
		t.Fatalf("expected /fleet use planner, got %v", sent)
	}

	// Reopen, Tab to Receipts, check SHA-256 receipt & Chain Verified, Enter -> /receipts verify.
	cw.HandleInput("\x1b[D")
	buf.Reset()
	cw.HandleInput("\t")
	receiptsView := tui.StripTerminalSequences(buf.String())
	for _, want := range []string{"Chain Verified", "abc123def456"} {
		if !strings.Contains(receiptsView, want) {
			t.Fatalf("Receipts tab missing %q", want)
		}
	}
	cw.HandleInput("\r")
	if len(sent) != 3 || sent[2] != "/receipts verify" {
		t.Fatalf("expected /receipts verify, got %v", sent)
	}

	// Narrow viewport (<86 cols): fullscreen sidebar without right-pane header.
	cw.mu.Lock()
	cw.cols = 70
	cw.rows = 24
	cw.sidebarOpen = true
	narrowView := tui.StripTerminalSequences(cw.renderScreenLocked(70, 24))
	cw.mu.Unlock()
	if !strings.Contains(narrowView, "CodeWhale Sidebar") {
		t.Fatalf("narrow (<86) sidebar missing header")
	}
	if strings.Contains(narrowView, ">_ PiG-CodeWhale") {
		t.Fatalf("narrow (<86) sidebar should be fullscreen, not split with main header")
	}

	// Right arrow closes sidebar and restores composer focus.
	cw.HandleInput("\x1b[C")
	cw.mu.Lock()
	stillOpen := cw.sidebarOpen
	cw.mu.Unlock()
	if stillOpen {
		t.Fatalf("expected right arrow to close sidebar")
	}
}

func TestLightAndDarkThemeBlendingAndDiffColors(t *testing.T) {
	cw, buf := openTestSession(t, 100, 30, false, nil)

	diffCard := fe.ToolCard{
		Name:   "edit",
		Header: "edit main.go",
		Status: fe.ToolDone,
		Diff: &fe.Diff{
			Text: "@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()\n",
		},
	}

	// Dark theme.
	buf.Reset()
	_ = cw.Apply(fe.Frame{
		Theme: &fe.Theme{Dark: true, Colors: map[string]string{"pageBg": "#10141A"}},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "card-1", Node: diffCard},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	darkOut := buf.String()
	if !strings.Contains(darkOut, bgDiffAddDark) || !strings.Contains(darkOut, bgDiffDelDark) {
		t.Fatalf("dark theme diff card missing dark add/del background SGRs")
	}

	// Light theme.
	buf.Reset()
	_ = cw.Apply(fe.Frame{
		Theme: &fe.Theme{Dark: false, Colors: map[string]string{"pageBg": "#FFFFFF"}},
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionMain, ID: "card-1", Node: diffCard},
		},
	})
	lightOut := buf.String()
	if !strings.Contains(lightOut, bgDiffAddLight) || !strings.Contains(lightOut, bgDiffDelLight) {
		t.Fatalf("light theme diff card missing light add/del background SGRs")
	}
	if darkOut == lightOut {
		t.Fatalf("expected light and dark themes to render distinct SGR palettes")
	}
}

func TestWorkingShimmerSpinnerAndShortcutsDrawerAndNoColor(t *testing.T) {
	// 1. Working shimmer spinner advances on 100ms ticker and stops cleanly in Suspend()/Close().
	cw, buf := openTestSession(t, 100, 28, false, nil)
	buf.Reset()
	_ = cw.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "working", Node: fe.Working{Message: "Working", StartedAt: time.Now().Add(-2 * time.Second)}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	firstOut := tui.StripTerminalSequences(buf.String())
	if !strings.Contains(firstOut, "Working (") || !strings.Contains(firstOut, "esc to interrupt)") {
		t.Fatalf("expected working shimmer text, got: %q", firstOut)
	}
	time.Sleep(240 * time.Millisecond)
	cw.mu.Lock()
	ticks := cw.spinnerTick
	running := cw.spinRunning
	cw.mu.Unlock()
	if !running || ticks == 0 {
		t.Fatalf("expected spinner goroutine to tick (running=%v, ticks=%d)", running, ticks)
	}
	cw.Suspend()
	cw.mu.Lock()
	runningAfterSuspend := cw.spinRunning
	cw.mu.Unlock()
	if runningAfterSuspend {
		t.Fatalf("expected Suspend() to stop spinner goroutine")
	}
	cw.Resume()

	// 2. '?' on empty composer toggles shortcuts drawer; Esc closes it.
	buf.Reset()
	if !cw.HandleInput("?") {
		t.Fatalf("expected '?' on empty composer to toggle shortcuts drawer")
	}
	shortcutsOut := tui.StripTerminalSequences(buf.String())
	for _, want := range []string{"Shortcuts", "Shift+Tab", "Ctrl+T / Ctrl+O", "Sessions / Fleets / Receipts"} {
		if !strings.Contains(shortcutsOut, want) {
			t.Fatalf("shortcuts drawer missing %q", want)
		}
	}
	if !cw.HandleInput("\x1b") {
		t.Fatalf("expected Esc to close shortcuts drawer")
	}

	// 3. NO_COLOR=1 with watermark + sidebar + diff + shortcuts emits 0 color SGRs.
	nc, ncBuf := openTestSession(t, 120, 36, true, nil)
	ncBuf.Reset()
	_ = nc.Apply(fe.Frame{
		Theme: &fe.Theme{Dark: false, Colors: map[string]string{"pageBg": "#FFFFFF"}},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	nc.HandleInput("?")
	nc.HandleInput("\x1b")
	nc.HandleInput("\x1b[D")
	nc.HandleInput("\t")
	nc.HandleInput("\t")
	if matches := sgrColorRegex.FindAllString(ncBuf.String(), -1); len(matches) > 0 {
		t.Fatalf("NO_COLOR=1 emitted %d SGR sequences across watermark/shortcuts/sidebar: %v", len(matches), matches[:min(5, len(matches))])
	}
}
