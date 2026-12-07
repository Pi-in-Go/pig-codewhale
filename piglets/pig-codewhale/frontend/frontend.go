package frontend

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
)

const (
	codewhaleStatePrefix = "codewhale-state:"
	defaultCols          = 80
	defaultRows          = 24
	minRenderCols        = 12
	minRenderRows        = 5
)

// SessionSummary mirrors the discovered session metadata published by pig-codewhale.
type SessionSummary struct {
	ID            string `json:"id"`
	Source        string `json:"source"`
	Title         string `json:"title"`
	Cwd           string `json:"cwd,omitempty"`
	Active        bool   `json:"active,omitempty"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
	Path          string `json:"path,omitempty"`
	CodeWhalePath string `json:"codewhalePath,omitempty"`
	PigPath       string `json:"pigPath,omitempty"`
	MessageCount  int    `json:"messageCount,omitempty"`
}

// CodeWhaleState mirrors the JSON snapshot published by the pig-codewhale extension.
type CodeWhaleState struct {
	Version       string            `json:"version"`
	Mode          string            `json:"mode"`
	ModeLabel     string            `json:"modeLabel"`
	FleetRole     string            `json:"fleetRole"`
	FleetRoles    map[string]string `json:"fleetRoles,omitempty"`
	Model         string            `json:"model"`
	Cwd           string            `json:"cwd"`
	GitBranch     string            `json:"gitBranch"`
	GitDirty      bool              `json:"gitDirty"`
	ReceiptCount  int               `json:"receiptCount"`
	SnapshotCount int               `json:"snapshotCount"`
	LinkedSession string            `json:"linkedSession,omitempty"`
	Sessions      []SessionSummary  `json:"sessions,omitempty"`
	Warnings      []string          `json:"warnings,omitempty"`
}

// Frontend is the factory symbol discovered by PiG's fused Piglet builder.
func Frontend() fe.Frontend {
	return ternfe.Or(newCodeWhaleNativeFrontend(), &codewhaleFrontend{})
}

// New returns the pig-codewhale native PiG D91 TUI frontend (Tern-native with ANSI fallback).
func New() fe.Frontend {
	return Frontend()
}

type codewhaleFrontend struct{}

func (f *codewhaleFrontend) Open(env fe.Env) (fe.Session, error) {
	getenv := env.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if getenv("PIG_CODEWHALE_STOCK_TUI") == "1" {
		return nil, nil
	}

	cols, rows := resolveInitialSize(env.Columns, getenv)
	noColor := getenv("NO_COLOR") != ""
	mouseEnabled := getenv("PIG_CODEWHALE_NO_MOUSE") != "1"

	s := &codewhaleSession{
		env:          env,
		out:          env.Out,
		getenv:       getenv,
		cols:         cols,
		rows:         rows,
		noColor:      noColor,
		mouseEnabled: mouseEnabled,
		nodes: map[fe.Region][]treeNode{
			fe.RegionMain:    nil,
			fe.RegionDock:    nil,
			fe.RegionOverlay: nil,
		},
		overlayCache: make(map[string]fe.Overlay),
		stopCh:       make(chan struct{}),
		state: CodeWhaleState{
			Version:   "0.1.0",
			Mode:      "accept-edits",
			ModeLabel: "Accept Edits",
			FleetRole: "coder",
		},
	}

	s.enterAltScreenLocked()
	s.startResizeWatcher()
	return s, nil
}

func resolveInitialSize(envCols int, getenv func(string) string) (cols, rows int) {
	if qCols, qRows, ok := queryTerminalSize(); ok && qCols > 0 && qRows > 0 {
		return qCols, qRows
	}
	cols = envCols
	if cols <= 0 {
		if v, err := strconv.Atoi(strings.TrimSpace(getenv("COLUMNS"))); err == nil && v > 0 {
			cols = v
		}
	}
	if cols <= 0 {
		cols = defaultCols
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getenv("LINES"))); err == nil && v > 0 {
		rows = v
	}
	if rows <= 0 {
		rows = defaultRows
	}
	return cols, rows
}

type treeNode struct {
	ID   string
	Node fe.Node
}

type codewhaleSession struct {
	mu           sync.Mutex
	env          fe.Env
	out          io.Writer
	getenv       func(string) string
	cols         int
	rows         int
	noColor      bool
	mouseEnabled bool
	altActive    bool
	suspended    bool
	closed       bool

	nodes        map[fe.Region][]treeNode
	theme        *fe.Theme
	mark         *fe.Mark
	sessionFile  string
	programState string

	state          CodeWhaleState
	hasState       bool
	lastFooter     *fe.Footer
	lastEditor     *fe.Editor
	overlayCache   map[string]fe.Overlay
	overlayOrder   []string
	activeOverlays map[string]struct{}

	sidebarOpen     bool
	sidebarTab      sidebarTab
	sidebarSelected int
	sidebarScroll   int
	shortcutsOpen   bool
	expandTools     bool
	ctrlXPrefix     bool

	scrollOffset int
	spinnerTick  int
	workingSince time.Time
	stopCh       chan struct{}
	stopOnce     sync.Once
	spinStopCh   chan struct{}
	spinRunning  bool
	lastPaint    string
}

var (
	_ fe.Session                     = (*codewhaleSession)(nil)
	_ fe.ScreenSession               = (*codewhaleSession)(nil)
	_ fe.ProgramStatusSession        = (*codewhaleSession)(nil)
	_ fe.StructuredTranscriptSession = (*codewhaleSession)(nil)
)

func (s *codewhaleSession) StructuredTranscript() fe.StructuredTranscriptOptions {
	return fe.StructuredTranscriptOptions{
		Toasts:         true,
		AssistantTurns: true,
		FormCards:      true,
	}
}

func (s *codewhaleSession) startResizeWatcher() {
	go watchResize(s.stopCh, func(cols, rows int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.suspended {
			return
		}
		if cols > 0 && rows > 0 && (cols != s.cols || rows != s.rows) {
			s.cols = cols
			s.rows = rows
			s.paintLocked()
		}
	})
}

func (s *codewhaleSession) refreshSizeLocked() {
	if qCols, qRows, ok := queryTerminalSize(); ok && qCols > 0 && qRows > 0 {
		s.cols = qCols
		s.rows = qRows
		return
	}
	if s.cols <= 0 {
		s.cols = defaultCols
	}
	if s.rows <= 0 {
		s.rows = defaultRows
	}
}

func (s *codewhaleSession) enterAltScreenLocked() {
	if s.out == nil || s.altActive {
		return
	}
	var seq strings.Builder
	seq.WriteString("\x1b[?1049h\x1b[?7l\x1b[?25l\x1b[2J\x1b[H")
	if s.mouseEnabled {
		seq.WriteString("\x1b[?1000h\x1b[?1006h")
	}
	_, _ = io.WriteString(s.out, seq.String())
	s.altActive = true
}

func (s *codewhaleSession) leaveAltScreenLocked() {
	if s.out == nil || !s.altActive {
		return
	}
	var seq strings.Builder
	if s.mouseEnabled {
		seq.WriteString("\x1b[?1006l\x1b[?1000l")
	}
	seq.WriteString("\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l")
	_, _ = io.WriteString(s.out, seq.String())
	s.altActive = false
}

func (s *codewhaleSession) InputReady() {}

func (s *codewhaleSession) Columns() (main, dock int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshSizeLocked()
	w := s.cols
	if w < minRenderCols {
		w = minRenderCols
	}
	return w, w
}

func (s *codewhaleSession) Screen() (fe.Screen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended {
		return fe.Screen{}, false
	}
	s.refreshSizeLocked()
	return fe.Screen{
		Columns: s.cols,
		Rows:    s.rows,
	}, true
}

func (s *codewhaleSession) ProgramStatus(report string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.programState = report
}

func (s *codewhaleSession) Apply(frame fe.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.refreshSizeLocked()

	if frame.SessionFile != nil {
		s.sessionFile = *frame.SessionFile
	}
	if frame.Theme != nil {
		t := *frame.Theme
		if frame.Theme.Colors != nil {
			t.Colors = make(map[string]string, len(frame.Theme.Colors))
			for k, v := range frame.Theme.Colors {
				t.Colors[k] = v
			}
		}
		s.theme = &t
	}
	if frame.Mark != nil {
		cp := *frame.Mark
		if len(frame.Mark.Pixels) > 0 {
			cp.Pixels = make([]fe.MarkPixel, len(frame.Mark.Pixels))
			copy(cp.Pixels, frame.Mark.Pixels)
		}
		s.mark = &cp
	}

	for _, op := range frame.Ops {
		s.applyOpLocked(op)
	}

	s.syncDerivedStateLocked()
	s.syncSpinnerLocked()
	if !s.suspended {
		s.paintLocked()
	}
	return nil
}

func (s *codewhaleSession) applyOpLocked(op fe.Op) {
	list := s.nodes[op.Region]
	switch op.Kind {
	case fe.Insert:
		idx := op.Index
		if idx < 0 {
			idx = 0
		}
		if idx > len(list) {
			idx = len(list)
		}
		item := treeNode{ID: op.ID, Node: op.Node}
		list = append(list, treeNode{})
		copy(list[idx+1:], list[idx:])
		list[idx] = item
		s.nodes[op.Region] = list
	case fe.Update:
		for i := range list {
			if list[i].ID == op.ID {
				list[i].Node = op.Node
				s.nodes[op.Region] = list
				return
			}
		}
		s.nodes[op.Region] = append(list, treeNode{ID: op.ID, Node: op.Node})
	case fe.Remove:
		for i := range list {
			if list[i].ID == op.ID {
				list = append(list[:i], list[i+1:]...)
				s.nodes[op.Region] = list
				break
			}
		}
		if op.Region == fe.RegionOverlay {
			delete(s.overlayCache, op.ID)
			s.removeOverlayOrderLocked(op.ID)
		}
	}
}

func (s *codewhaleSession) removeOverlayOrderLocked(id string) {
	for i, existing := range s.overlayOrder {
		if existing == id {
			s.overlayOrder = append(s.overlayOrder[:i], s.overlayOrder[i+1:]...)
			return
		}
	}
}

func (s *codewhaleSession) syncDerivedStateLocked() {
	if s.activeOverlays == nil {
		s.activeOverlays = make(map[string]struct{})
	}
	clear(s.activeOverlays)
	for _, n := range s.nodes[fe.RegionOverlay] {
		ov, ok := n.Node.(fe.Overlay)
		if !ok {
			continue
		}
		s.activeOverlays[n.ID] = struct{}{}
		if len(ov.Lines) > 0 {
			s.overlayCache[n.ID] = ov
			found := false
			for _, id := range s.overlayOrder {
				if id == n.ID {
					found = true
					break
				}
			}
			if !found {
				s.overlayOrder = append(s.overlayOrder, n.ID)
			}
		}
	}

	for _, n := range s.nodes[fe.RegionDock] {
		switch v := n.Node.(type) {
		case fe.Editor:
			cp := v
			s.lastEditor = &cp
		case fe.Footer:
			sanitized := s.extractStateLocked(v)
			s.lastFooter = &sanitized
		}
	}
}

func (s *codewhaleSession) extractStateLocked(f fe.Footer) fe.Footer {
	if len(f.ExtensionStatuses) == 0 {
		return f
	}
	cleaned := make([]string, 0, len(f.ExtensionStatuses))
	for _, raw := range f.ExtensionStatuses {
		plain := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if idx := strings.Index(plain, codewhaleStatePrefix); idx >= 0 {
			payload := strings.TrimSpace(plain[idx+len(codewhaleStatePrefix):])
			var parsed CodeWhaleState
			if err := json.Unmarshal([]byte(payload), &parsed); err == nil {
				s.state = parsed
				s.hasState = true
			}
			// Always strip codewhale-state: so raw JSON never leaks onto screen.
			continue
		}
		if plain != "" {
			cleaned = append(cleaned, raw)
		}
	}
	f.ExtensionStatuses = cleaned
	return f
}

func (s *codewhaleSession) hasWorkingLocked() bool {
	for _, n := range s.nodes[fe.RegionDock] {
		if _, ok := n.Node.(fe.Working); ok {
			return true
		}
	}
	return false
}

func (s *codewhaleSession) syncSpinnerLocked() {
	working := s.hasWorkingLocked()
	if working {
		if s.workingSince.IsZero() {
			s.workingSince = time.Now()
		}
	} else {
		s.workingSince = time.Time{}
	}
	if working && !s.spinRunning && !s.closed && !s.suspended {
		stop := make(chan struct{})
		s.spinStopCh = stop
		s.spinRunning = true
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-s.stopCh:
					return
				case <-ticker.C:
					s.mu.Lock()
					if s.closed || s.suspended || !s.hasWorkingLocked() {
						if s.spinStopCh == stop {
							s.spinRunning = false
							s.spinStopCh = nil
						}
						s.mu.Unlock()
						return
					}
					s.spinnerTick++
					s.paintLocked()
					s.mu.Unlock()
				}
			}
		}()
	} else if !working && s.spinRunning {
		close(s.spinStopCh)
		s.spinStopCh = nil
		s.spinRunning = false
	}
}

func (s *codewhaleSession) HandleInput(data string) bool {
	if data == "" || tui.IsKeyRelease(data) {
		return false
	}

	var sendCmd string
	var sendFn func(string)
	handled := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.suspended {
			return false
		}
		if s.hasCapturingOverlayLocked() || s.hasActiveSelectorOrSettingsLocked() {
			return false
		}

		// Handle Ctrl+X chord prefix (Ctrl+x a toggles the left-split sidebar).
		if s.ctrlXPrefix {
			s.ctrlXPrefix = false
			if isRuneKey(data, "a") {
				s.sidebarOpen = !s.sidebarOpen
				if s.sidebarOpen {
					s.shortcutsOpen = false
					s.initSidebarSelectionLocked()
				}
				s.paintLocked()
				return true
			}
		}
		if tui.MatchesKey(data, tui.Key.Ctrl("x")) {
			s.ctrlXPrefix = true
			return true
		}

		// Handle keys while the docked sidebar owns focus.
		if s.sidebarOpen {
			var sbHandled bool
			sbHandled, sendCmd, sendFn = s.handleSidebarInputLocked(data)
			return sbHandled
		}

		// Handle keys while the shortcuts drawer is open.
		if s.shortcutsOpen {
			if isEscapeKey(data) || isQuestionKey(data) {
				s.shortcutsOpen = false
				s.paintLocked()
				return true
			}
		}

		// Shift+Tab cycles the 5-mode permission posture via /mode cycle.
		if isShiftTabKey(data) {
			if s.env.Send != nil {
				sendCmd = "/mode cycle"
				sendFn = s.env.Send
			}
			return true
		}

		// Pressing '←' on an empty composer opens the Sessions/Fleets/Receipts sidebar.
		if isLeftKey(data) && s.isComposerEmptyLocked() {
			s.sidebarOpen = true
			s.shortcutsOpen = false
			s.initSidebarSelectionLocked()
			s.paintLocked()
			return true
		}

		// Pressing '?' on an empty composer toggles the shortcuts drawer.
		if isQuestionKey(data) && s.isComposerEmptyLocked() {
			s.shortcutsOpen = !s.shortcutsOpen
			if s.shortcutsOpen {
				s.sidebarOpen = false
			}
			s.paintLocked()
			return true
		}

		// Ctrl+T / Ctrl+O toggles tool card expansion.
		if tui.MatchesKey(data, tui.Key.Ctrl("t")) || tui.MatchesKey(data, tui.Key.Ctrl("o")) {
			s.expandTools = !s.expandTools
			s.paintLocked()
			return true
		}

		// PageUp / PageDown / End scroll the transcript viewport.
		if tui.MatchesKey(data, tui.Key.PageUp) {
			s.scrollOffset += max(1, s.rows/2)
			s.paintLocked()
			return true
		}
		if tui.MatchesKey(data, tui.Key.PageDown) {
			s.scrollOffset -= max(1, s.rows/2)
			if s.scrollOffset < 0 {
				s.scrollOffset = 0
			}
			s.paintLocked()
			return true
		}
		if tui.MatchesKey(data, tui.Key.End) {
			if s.scrollOffset > 0 {
				s.scrollOffset = 0
				s.paintLocked()
				return true
			}
			return false
		}
		return false
	}()

	if sendCmd != "" && sendFn != nil {
		sendFn(sendCmd)
	}
	return handled
}

func isEscapeKey(data string) bool {
	return data == "\x1b" || tui.MatchesKey(data, tui.Key.Escape)
}

func isLeftKey(data string) bool {
	return data == "\x1b[D" || tui.MatchesKey(data, "left") || tui.MatchesKey(data, tui.Key.Left)
}

func isRightKey(data string) bool {
	return data == "\x1b[C" || tui.MatchesKey(data, "right") || tui.MatchesKey(data, tui.Key.Right)
}

func isUpKey(data string) bool {
	return data == "\x1b[A" || tui.MatchesKey(data, "up") || tui.MatchesKey(data, tui.Key.Up)
}

func isDownKey(data string) bool {
	return data == "\x1b[B" || tui.MatchesKey(data, "down") || tui.MatchesKey(data, tui.Key.Down)
}

func isTabKey(data string) bool {
	return data == "\t" || tui.MatchesKey(data, "tab") || tui.MatchesKey(data, tui.Key.Tab)
}

func isShiftTabKey(data string) bool {
	return data == "\x1b[Z" || tui.MatchesKey(data, "shift+tab") || tui.MatchesKey(data, tui.Key.Shift("tab"))
}

func isEnterKey(data string) bool {
	return data == "\r" || data == "\n" || tui.MatchesKey(data, "enter") || tui.MatchesKey(data, tui.Key.Enter)
}

func isRuneKey(data, want string) bool {
	if strings.EqualFold(data, want) {
		return true
	}
	if ch, ok := tui.DecodePrintableKey(data); ok && strings.EqualFold(ch, want) {
		return true
	}
	return false
}

func isQuestionKey(data string) bool {
	if data == "?" {
		return true
	}
	if ch, ok := tui.DecodePrintableKey(data); ok && ch == "?" {
		return true
	}
	return false
}

func (s *codewhaleSession) isComposerEmptyLocked() bool {
	for _, n := range s.nodes[fe.RegionDock] {
		if ed, ok := n.Node.(fe.Editor); ok {
			return ed.Text == ""
		}
	}
	if s.lastEditor != nil {
		return s.lastEditor.Text == ""
	}
	return true
}

func (s *codewhaleSession) effectiveCwdLocked() string {
	if strings.TrimSpace(s.state.Cwd) != "" {
		return strings.TrimSpace(s.state.Cwd)
	}
	if s.lastFooter != nil && strings.TrimSpace(s.lastFooter.Cwd) != "" {
		return strings.TrimSpace(s.lastFooter.Cwd)
	}
	return ""
}

func (s *codewhaleSession) hasCapturingOverlayLocked() bool {
	for _, n := range s.nodes[fe.RegionOverlay] {
		if ov, ok := n.Node.(fe.Overlay); ok && !ov.NonCapturing {
			return true
		}
	}
	return false
}

func (s *codewhaleSession) hasActiveSelectorOrSettingsLocked() bool {
	for _, n := range s.nodes[fe.RegionDock] {
		switch n.Node.(type) {
		case fe.Selector, fe.Settings:
			return true
		}
	}
	return false
}

func (s *codewhaleSession) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended {
		return
	}
	s.suspended = true
	if s.spinRunning {
		close(s.spinStopCh)
		s.spinStopCh = nil
		s.spinRunning = false
	}
	s.leaveAltScreenLocked()
}

func (s *codewhaleSession) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.suspended {
		return
	}
	s.suspended = false
	s.lastPaint = ""
	s.refreshSizeLocked()
	s.enterAltScreenLocked()
	s.syncSpinnerLocked()
	s.paintLocked()
}

func (s *codewhaleSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.spinRunning {
		close(s.spinStopCh)
		s.spinStopCh = nil
		s.spinRunning = false
	}
	s.leaveAltScreenLocked()
	return nil
}
