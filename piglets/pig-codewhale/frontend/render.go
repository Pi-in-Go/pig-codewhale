package frontend

import (
	"fmt"
	"io"
	"strings"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	fgBorder   = "\x1b[38;5;240m"
	fgMuted    = "\x1b[38;2;148;163;184m"
	fgPrimary  = "\x1b[38;5;255m"
	fgOcean    = "\x1b[38;2;56;189;248m"  // CodeWhale cyan/ocean accent
	fgTeal     = "\x1b[38;2;45;212;191m"  // Fleet pill accent
	fgSuccess  = "\x1b[38;2;74;222;128m"  // Accept Edits / verified green
	fgWarning  = "\x1b[38;2;251;191;36m"  // Ask / Auto-Review amber
	fgPlan     = "\x1b[38;2;192;132;252m" // Plan violet
	fgDanger   = "\x1b[38;2;248;113;113m" // Full Access coral red
	bgComposer = "\x1b[48;2;24;30;38m"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (s *codewhaleSession) style(code, text string) string {
	if s.noColor || code == "" {
		return text
	}
	return code + text + ansiReset
}

func (s *codewhaleSession) modeColorLocked() string {
	switch s.state.Mode {
	case "plan":
		return fgPlan
	case "ask":
		return fgWarning
	case "accept-edits":
		return fgSuccess
	case "auto-review":
		return fgOcean
	case "full-access":
		return fgDanger
	default:
		return fgSuccess
	}
}

func (s *codewhaleSession) modeBadgeTextLocked() string {
	label := strings.TrimSpace(s.state.ModeLabel)
	if label == "" {
		switch s.state.Mode {
		case "ask":
			label = "Ask"
		case "plan":
			label = "Plan"
		case "auto-review":
			label = "Auto-Review"
		case "full-access":
			label = "Full Access"
		default:
			label = "Accept Edits"
		}
	}
	return "[" + label + "]"
}

func (s *codewhaleSession) paintLocked() {
	if s.out == nil || s.closed || s.suspended {
		return
	}
	cols := s.cols
	rows := s.rows
	if cols < minRenderCols {
		cols = minRenderCols
	}
	if rows < minRenderRows {
		rows = minRenderRows
	}

	frame := s.renderScreenLocked(cols, rows)
	if frame == s.lastPaint {
		return
	}
	s.lastPaint = frame
	_, _ = io.WriteString(s.out, frame)
}

func (s *codewhaleSession) renderScreenLocked(cols, rows int) string {
	// Build bottom dock (composer + status bar).
	dockLines := s.renderDockLocked(cols)
	if len(dockLines) > rows-2 {
		dockLines = dockLines[len(dockLines)-(rows-2):]
	}

	mainBudget := rows - len(dockLines)
	if mainBudget < 1 {
		mainBudget = 1
	}

	// Build header + transcript lines.
	bodyLines := s.renderHeaderLocked(cols)
	transcript := s.renderTranscriptLocked(cols)
	bodyLines = append(bodyLines, transcript...)

	// Apply scroll offset and slice to mainBudget.
	maxScroll := max(0, len(bodyLines)-mainBudget)
	if s.scrollOffset > maxScroll {
		s.scrollOffset = maxScroll
	}
	end := len(bodyLines) - s.scrollOffset
	start := end - mainBudget
	if start < 0 {
		start = 0
	}
	visibleMain := bodyLines[start:end]

	screen := make([]string, 0, rows)
	screen = append(screen, visibleMain...)
	for len(screen) < mainBudget {
		screen = append(screen, "")
	}
	screen = append(screen, dockLines...)
	if len(screen) > rows {
		screen = screen[:rows]
	}

	// Overlay rendering (if any active overlay exists).
	if ovLines := s.renderActiveOverlayLocked(cols, rows); len(ovLines) > 0 {
		startRow := max(0, (rows-len(ovLines))/2)
		for i, line := range ovLines {
			r := startRow + i
			if r >= 0 && r < len(screen) {
				screen[r] = line
			}
		}
	}

	// Emit full-frame repaint using synchronized cursor home + line clear.
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i := range rows {
		line := ""
		if i < len(screen) {
			line = clampVisualWidth(screen[i], cols)
		}
		if s.noColor {
			line = tui.StripTerminalSequences(line)
		}
		b.WriteString(line)
		b.WriteString("\x1b[K")
		if i < rows-1 {
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

func (s *codewhaleSession) renderHeaderLocked(cols int) []string {
	inner := cols - 3
	if inner < 8 {
		inner = 8
	}
	topBorder := s.style(fgBorder, "╭"+strings.Repeat("─", inner)+"╮")
	botBorder := s.style(fgBorder, "╰"+strings.Repeat("─", inner)+"╯")

	titlePlain := ">_ PiG-CodeWhale v" + nonEmpty(s.state.Version, "0.1.0")
	modeBadge := s.modeBadgeTextLocked()
	fleetRole := nonEmpty(s.state.FleetRole, "coder")
	fleetPill := "fleet:" + fleetRole
	receiptsBadge := fmt.Sprintf("receipts:%d", s.state.ReceiptCount)

	row1Plain := fmt.Sprintf(" %s  %s  %s  %s ", titlePlain, modeBadge, fleetPill, receiptsBadge)
	var row1Styled string
	if s.noColor {
		row1Styled = row1Plain
	} else {
		row1Styled = " " +
			s.style(ansiBold+fgOcean, titlePlain) + "  " +
			s.style(ansiBold+s.modeColorLocked(), modeBadge) + "  " +
			s.style(fgTeal, fleetPill) + "  " +
			s.style(fgMuted, receiptsBadge) + " "
	}

	model := nonEmpty(s.state.Model, "default")
	if s.lastFooter != nil && strings.TrimSpace(s.lastFooter.Model) != "" {
		model = strings.TrimSpace(s.lastFooter.Model)
	}
	cwd := s.state.Cwd
	if cwd == "" && s.lastFooter != nil {
		cwd = s.lastFooter.Cwd
	}
	branchPart := ""
	if s.state.GitBranch != "" {
		dirty := ""
		if s.state.GitDirty {
			dirty = "*"
		}
		branchPart = " (" + s.state.GitBranch + dirty + ")"
	}
	row2Text := fmt.Sprintf(" model: %s · %s%s · /mode /fleet /receipts /undo ", model, shortPath(cwd), branchPart)
	row2Styled := s.style(fgMuted, row2Text)

	return []string{
		topBorder,
		s.boxRow(row1Styled, inner),
		s.boxRow(row2Styled, inner),
		botBorder,
	}
}

func (s *codewhaleSession) boxRow(content string, inner int) string {
	clamped := clampVisualWidth(content, inner)
	vis := tui.VisibleWidth(clamped)
	pad := max(0, inner-vis)
	left := s.style(fgBorder, "│")
	right := s.style(fgBorder, "│")
	return left + clamped + strings.Repeat(" ", pad) + right
}

func (s *codewhaleSession) renderTranscriptLocked(cols int) []string {
	var out []string
	for _, n := range s.nodes[fe.RegionMain] {
		switch v := n.Node.(type) {
		case fe.MarkdownText:
			txt := strings.TrimSpace(v.Text)
			if txt == "" {
				continue
			}
			for _, line := range wrapPlainLines(txt, max(10, cols-2)) {
				out = append(out, " "+line)
			}
			out = append(out, "")
		case fe.ToolCard:
			header := fmt.Sprintf("● %s", v.Name)
			if s.noColor {
				out = append(out, header)
			} else {
				out = append(out, s.style(fgOcean, header))
			}
		case fe.Toast:
			msg := strings.TrimSpace(tui.StripTerminalSequences(v.Text))
			if msg == "" && len(v.Lines) > 0 {
				msg = strings.TrimSpace(tui.StripTerminalSequences(strings.Join(v.Lines, " ")))
			}
			if msg != "" {
				out = append(out, s.style(fgMuted, "  "+msg))
			}
		case fe.Lines:
			// Suppress stock startup banner noise when quietStartup is active.
			joined := strings.TrimSpace(tui.StripTerminalSequences(strings.Join(v.Lines, "\n")))
			if joined == "" || strings.Contains(joined, "codewhale-state:") {
				continue
			}
			if strings.Contains(joined, "[Context]") || strings.Contains(joined, "[Extensions]") {
				continue
			}
			for _, l := range v.Lines {
				plain := tui.StripTerminalSequences(l)
				if strings.TrimSpace(plain) == "" {
					continue
				}
				out = append(out, " "+plain)
			}
		}
	}
	return out
}

func (s *codewhaleSession) renderDockLocked(cols int) []string {
	var lines []string

	// Working indicator if active.
	if s.hasWorkingLocked() {
		spin := spinnerFrames[s.spinnerTick%len(spinnerFrames)]
		lines = append(lines, s.style(fgOcean, fmt.Sprintf(" %s CodeWhale working…", spin)))
	}

	// Selector or Settings dialog in dock if active.
	for _, n := range s.nodes[fe.RegionDock] {
		switch v := n.Node.(type) {
		case fe.Selector:
			lines = append(lines, s.style(ansiBold+fgOcean, " "+v.Title))
			if strings.TrimSpace(v.Confirm) != "" {
				lines = append(lines, s.style(fgWarning, "  "+strings.TrimSpace(v.Confirm)))
			}
			limit := min(len(v.Items), 6)
			for i := range limit {
				prefix := "   "
				if v.Items[i].ID == v.Selected {
					prefix = " ▸ "
				}
				row := prefix + v.Items[i].Label
				if strings.TrimSpace(v.Items[i].Detail) != "" {
					row += " — " + strings.TrimSpace(v.Items[i].Detail)
				}
				lines = append(lines, row)
			}
		}
	}

	// Rounded composer box.
	inner := cols - 3
	if inner < 8 {
		inner = 8
	}
	promptText := "Ask PiG-CodeWhale to do anything (Shift+Tab cycles posture)"
	if s.lastEditor != nil && strings.TrimSpace(s.lastEditor.Text) != "" {
		promptText = firstVisualLine(s.lastEditor.Text)
	}
	composerBody := " › " + promptText
	if !s.noColor {
		if s.lastEditor == nil || strings.TrimSpace(s.lastEditor.Text) == "" {
			composerBody = " " + s.style(fgOcean, "›") + " " + s.style(fgMuted, promptText)
		} else {
			composerBody = " " + s.style(fgOcean, "›") + " " + s.style(fgPrimary, promptText)
		}
	}

	lines = append(lines,
		s.style(fgBorder, "╭"+strings.Repeat("─", inner)+"╮"),
		s.boxRow(composerBody, inner),
		s.style(fgBorder, "╰"+strings.Repeat("─", inner)+"╯"),
	)

	// Bottom status line: posture badge, Shift+Tab hint, fleet pill, receipts count.
	modeBadge := s.modeBadgeTextLocked()
	fleetRole := nonEmpty(s.state.FleetRole, "coder")
	leftStatus := fmt.Sprintf(" %s Shift+Tab · fleet:%s · receipts:%d · snaps:%d",
		modeBadge, fleetRole, s.state.ReceiptCount, s.state.SnapshotCount)
	if !s.noColor {
		leftStatus = " " +
			s.style(ansiBold+s.modeColorLocked(), modeBadge) + " " +
			s.style(fgMuted, "Shift+Tab") + " · " +
			s.style(fgTeal, "fleet:"+fleetRole) + " · " +
			s.style(fgMuted, fmt.Sprintf("receipts:%d · snaps:%d", s.state.ReceiptCount, s.state.SnapshotCount))
	}
	lines = append(lines, clampVisualWidth(leftStatus, cols))

	return lines
}

func (s *codewhaleSession) renderActiveOverlayLocked(cols, rows int) []string {
	if len(s.overlayOrder) == 0 {
		return nil
	}
	topID := s.overlayOrder[len(s.overlayOrder)-1]
	ov, ok := s.overlayCache[topID]
	if !ok || len(ov.Lines) == 0 {
		return nil
	}
	maxH := max(3, rows-4)
	lines := ov.Lines
	if len(lines) > maxH {
		lines = lines[:maxH]
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, clampVisualWidth(l, cols))
	}
	return out
}

func clampVisualWidth(line string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if tui.VisibleWidth(line) <= maxCols {
		return line
	}
	plain := tui.StripTerminalSequences(line)
	r := []rune(plain)
	if len(r) <= maxCols {
		return plain
	}
	if maxCols <= 1 {
		return string(r[:maxCols])
	}
	return string(r[:maxCols-1]) + "…"
}

func wrapPlainLines(text string, width int) []string {
	var out []string
	for _, raw := range strings.Split(text, "\n") {
		if len([]rune(raw)) <= width {
			out = append(out, raw)
			continue
		}
		r := []rune(raw)
		for len(r) > width {
			out = append(out, string(r[:width]))
			r = r[width:]
		}
		if len(r) > 0 {
			out = append(out, string(r))
		}
	}
	return out
}

func firstVisualLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func shortPath(p string) string {
	if p == "" {
		return "."
	}
	parts := strings.Split(strings.TrimRight(p, "/\\"), "/")
	if len(parts) <= 2 {
		return p
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}
