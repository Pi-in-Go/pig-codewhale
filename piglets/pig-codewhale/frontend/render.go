package frontend

import (
	"fmt"
	"io"
	"strings"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	ansiReset = "\x1b[0m"
	ansiBold  = "\x1b[1m"
	ansiDim   = "\x1b[2m"

	// Default dark-theme SGR tokens.
	fgBorderDark   = "\x1b[38;5;240m"
	fgMutedDark    = "\x1b[38;2;148;163;184m"
	fgSubtleDark   = "\x1b[38;5;250m"
	fgPrimaryDark  = "\x1b[38;5;255m"
	fgOceanDark    = "\x1b[38;2;56;189;248m"  // CodeWhale cyan/ocean accent
	fgTealDark     = "\x1b[38;2;45;212;191m"  // Fleet pill accent
	fgSuccessDark  = "\x1b[38;2;74;222;128m"  // Accept Edits / verified green
	fgWarningDark  = "\x1b[38;2;251;191;36m"  // Ask / Auto-Review amber
	fgPlanDark     = "\x1b[38;2;192;132;252m" // Plan violet
	fgDangerDark   = "\x1b[38;2;248;113;113m" // Full Access coral red
	fgDiffAddDark  = "\x1b[38;5;42m"
	fgDiffDelDark  = "\x1b[38;5;203m"
	fgDiffHunkDark = "\x1b[38;5;75m"
	bgComposerDark = "\x1b[48;2;24;30;38m"
	bgDrawerDark   = "\x1b[48;2;22;28;36m"
	bgDiffAddDark  = "\x1b[48;2;33;58;43m"    // #213A2B
	bgDiffDelDark  = "\x1b[48;2;74;34;29m"    // #4A221D
	bgDiffAddLight = "\x1b[48;2;218;251;225m" // #DAFBE1
	bgDiffDelLight = "\x1b[48;2;255;235;233m" // #FFEBE9
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type themePalette struct {
	isDark     bool
	termBg     rgbColor
	fgBorder   string
	fgMuted    string
	fgSubtle   string
	fgPrimary  string
	fgOcean    string
	fgTeal     string
	fgSuccess  string
	fgWarning  string
	fgPlan     string
	fgDanger   string
	fgDiffAdd  string
	fgDiffDel  string
	fgDiffHunk string
	bgComposer string
	bgDrawer   string
	bgDiffAdd  string
	bgDiffDel  string
}

func (s *codewhaleSession) paletteLocked() themePalette {
	isDark := true
	hasPageBg := false
	var pageBg rgbColor
	if s.theme != nil {
		isDark = s.theme.Dark
		if raw, ok := s.theme.Colors["pageBg"]; ok {
			if parsed, valid := parseHexRGB(raw); valid {
				pageBg = parsed
				hasPageBg = true
			}
		}
	}

	if isDark {
		termBg := rgbColor{16, 20, 26}
		composerBg := bgComposerDark
		drawerBg := bgDrawerDark
		if hasPageBg {
			termBg = pageBg
			composerBg = blendRGB(termBg, rgbColor{255, 255, 255}, 0.10).bgSGR()
			drawerBg = blendRGB(termBg, rgbColor{255, 255, 255}, 0.08).bgSGR()
		}
		return themePalette{
			isDark:     true,
			termBg:     termBg,
			fgBorder:   fgBorderDark,
			fgMuted:    fgMutedDark,
			fgSubtle:   fgSubtleDark,
			fgPrimary:  fgPrimaryDark,
			fgOcean:    fgOceanDark,
			fgTeal:     fgTealDark,
			fgSuccess:  fgSuccessDark,
			fgWarning:  fgWarningDark,
			fgPlan:     fgPlanDark,
			fgDanger:   fgDangerDark,
			fgDiffAdd:  fgDiffAddDark,
			fgDiffDel:  fgDiffDelDark,
			fgDiffHunk: fgDiffHunkDark,
			bgComposer: composerBg,
			bgDrawer:   drawerBg,
			bgDiffAdd:  bgDiffAddDark,
			bgDiffDel:  bgDiffDelDark,
		}
	}

	// Light theme palette blended from Frame.Theme pageBg (or #FCFDFE default).
	termBg := rgbColor{252, 253, 255}
	composerRGB := rgbColor{240, 244, 248}
	drawerRGB := rgbColor{234, 240, 246}
	if hasPageBg {
		termBg = pageBg
		composerRGB = blendRGB(termBg, rgbColor{0, 0, 0}, 0.04)
		drawerRGB = blendRGB(termBg, rgbColor{0, 0, 0}, 0.06)
	}
	return themePalette{
		isDark:     false,
		termBg:     termBg,
		fgBorder:   "\x1b[38;2;186;194;204m",
		fgMuted:    "\x1b[38;2;100;110;122m",
		fgSubtle:   "\x1b[38;2;64;72;82m",
		fgPrimary:  "\x1b[38;2;24;28;34m",
		fgOcean:    "\x1b[38;2;2;132;199m",  // Deep ocean cyan on light bg
		fgTeal:     "\x1b[38;2;13;148;136m", // Deep teal on light bg
		fgSuccess:  "\x1b[38;2;26;127;55m",
		fgWarning:  "\x1b[38;2;154;103;0m",
		fgPlan:     "\x1b[38;2;126;34;206m",
		fgDanger:   "\x1b[38;2;207;34;46m",
		fgDiffAdd:  "\x1b[38;2;17;99;41m",
		fgDiffDel:  "\x1b[38;2;164;14;38m",
		fgDiffHunk: "\x1b[38;2;2;132;199m",
		bgComposer: composerRGB.bgSGR(),
		bgDrawer:   drawerRGB.bgSGR(),
		bgDiffAdd:  bgDiffAddLight,
		bgDiffDel:  bgDiffDelLight,
	}
}

func (s *codewhaleSession) style(code, text string) string {
	if s.noColor || code == "" {
		return text
	}
	return code + text + ansiReset
}

func (s *codewhaleSession) modeColorLocked(pal themePalette) string {
	switch s.state.Mode {
	case "plan":
		return pal.fgPlan
	case "ask":
		return pal.fgWarning
	case "accept-edits":
		return pal.fgSuccess
	case "auto-review":
		return pal.fgOcean
	case "full-access":
		return pal.fgDanger
	default:
		return pal.fgSuccess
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
	var screen []string

	if s.sidebarOpen {
		if cols < sidebarMinSplitCols {
			screen = s.renderSidebarLocked(cols, rows)
		} else {
			leftW := sidebarLeftWidth(cols)
			rightW := cols - leftW - sidebarGutterWidth
			leftLines := s.renderSidebarLocked(leftW, rows)
			rightLines := s.renderMainPaneLocked(rightW, rows)
			pal := s.paletteLocked()
			divColor := sbDividerDark
			if !pal.isDark {
				divColor = sbDividerLight
			}
			divider := s.style(divColor, "│") + " "
			reset := ""
			if !s.noColor {
				reset = ansiReset
			}
			screen = make([]string, rows)
			for r := range rows {
				l := ""
				if r < len(leftLines) {
					l = leftLines[r]
				}
				l = padRight(clampLineWidth(l, leftW), leftW)
				rr := ""
				if r < len(rightLines) {
					rr = rightLines[r]
				}
				rr = clampLineWidth(rr, rightW)
				screen[r] = l + reset + divider + rr
			}
		}
	} else {
		screen = s.renderMainPaneLocked(cols, rows)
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

	// Emit full-frame repaint using cursor home + line clear.
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i := range rows {
		line := ""
		if i < len(screen) {
			line = clampLineWidth(screen[i], cols)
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

func (s *codewhaleSession) renderMainPaneLocked(cols, rows int) []string {
	// Build bottom dock (working shimmer + optional shortcuts drawer + composer + status bar).
	dockLines := s.renderDockLocked(cols, rows)
	if len(dockLines) > rows-2 {
		dockLines = dockLines[len(dockLines)-(rows-2):]
	}

	mainBudget := rows - len(dockLines)
	if mainBudget < 1 {
		mainBudget = 1
	}

	headerLines := s.renderHeaderLocked(cols)
	transcript := s.renderTranscriptLocked(cols)
	bodyLines := make([]string, 0, len(headerLines)+len(transcript))
	bodyLines = append(bodyLines, headerLines...)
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

	mainView := make([]string, mainBudget)
	for i := 0; i < len(visibleMain) && i < mainBudget; i++ {
		mainView[i] = visibleMain[i]
	}

	// Centered canonical 16x14 PiG braille watermark on empty startup.
	if s.shouldShowWatermarkLocked() && s.scrollOffset == 0 {
		if stageW, stageH, topRow, leftCol, ok := watermarkStageRect(cols, rows, len(headerLines), mainBudget); ok {
			wmLines := s.renderWatermarkLines(stageW, stageH)
			pad := strings.Repeat(" ", leftCol)
			for i, wl := range wmLines {
				r := topRow + i
				if r >= 0 && r < mainBudget && wl != "" {
					mainView[r] = pad + wl
				}
			}
		}
	}

	screen := make([]string, 0, rows)
	screen = append(screen, mainView...)
	screen = append(screen, dockLines...)
	for len(screen) < rows {
		screen = append(screen, "")
	}
	if len(screen) > rows {
		screen = screen[:rows]
	}
	return screen
}

func (s *codewhaleSession) shouldShowWatermarkLocked() bool {
	if s.shortcutsOpen {
		return false
	}
	if len(s.overlayOrder) > 0 {
		return false
	}
	if !s.isComposerEmptyLocked() {
		return false
	}
	if s.hasActiveSelectorOrSettingsLocked() || s.hasWorkingLocked() {
		return false
	}
	for _, n := range s.nodes[fe.RegionMain] {
		switch n.Node.(type) {
		case fe.MarkdownText, fe.Thinking, fe.ToolCard, fe.AssistantTurn, fe.FormCard:
			return false
		}
	}
	return true
}

func (s *codewhaleSession) renderHeaderLocked(cols int) []string {
	pal := s.paletteLocked()
	inner := cols - 3
	if inner < 8 {
		inner = 8
	}
	topBorder := s.style(pal.fgBorder, "╭"+strings.Repeat("─", inner)+"╮")
	botBorder := s.style(pal.fgBorder, "╰"+strings.Repeat("─", inner)+"╯")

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
			s.style(ansiBold+pal.fgOcean, titlePlain) + "  " +
			s.style(ansiBold+s.modeColorLocked(pal), modeBadge) + "  " +
			s.style(pal.fgTeal, fleetPill) + "  " +
			s.style(pal.fgMuted, receiptsBadge) + " "
	}

	model := nonEmpty(s.state.Model, "default")
	if s.lastFooter != nil && strings.TrimSpace(s.lastFooter.Model) != "" {
		model = strings.TrimSpace(s.lastFooter.Model)
	}
	cwd := s.effectiveCwdLocked()
	branchPart := ""
	if s.state.GitBranch != "" {
		dirty := ""
		if s.state.GitDirty {
			dirty = "*"
		}
		branchPart = " (" + s.state.GitBranch + dirty + ")"
	}
	row2Text := fmt.Sprintf(" model: %s · %s%s · /mode /fleet /receipts /undo ", model, shortPath(cwd), branchPart)
	row2Styled := s.style(pal.fgMuted, row2Text)

	return []string{
		topBorder,
		s.boxRow(row1Styled, inner, pal),
		s.boxRow(row2Styled, inner, pal),
		botBorder,
	}
}

func (s *codewhaleSession) boxRow(content string, inner int, pal themePalette) string {
	clamped := clampVisualWidth(content, inner)
	vis := tui.VisibleWidth(clamped)
	pad := max(0, inner-vis)
	left := s.style(pal.fgBorder, "│")
	right := s.style(pal.fgBorder, "│")
	return left + clamped + strings.Repeat(" ", pad) + right
}

func (s *codewhaleSession) renderTranscriptLocked(cols int) []string {
	pal := s.paletteLocked()
	var out []string
	for _, n := range s.nodes[fe.RegionMain] {
		switch v := n.Node.(type) {
		case fe.MarkdownText:
			txt := strings.TrimSpace(v.Text)
			if txt == "" {
				continue
			}
			for _, line := range wrapPlainLines(txt, max(10, cols-2)) {
				out = append(out, " "+s.style(pal.fgPrimary, line))
			}
			out = append(out, "")
		case fe.AssistantTurn:
			for _, p := range v.Parts {
				if p.Markdown == nil {
					continue
				}
				txt := strings.TrimSpace(p.Markdown.Text)
				if txt == "" {
					continue
				}
				for _, line := range wrapPlainLines(txt, max(10, cols-2)) {
					out = append(out, " "+s.style(pal.fgPrimary, line))
				}
				out = append(out, "")
			}
		case fe.ToolCard:
			out = append(out, s.renderToolCardLocked(v, cols, pal)...)
		case fe.Toast:
			msg := strings.TrimSpace(tui.StripTerminalSequences(v.Text))
			if msg == "" && len(v.Lines) > 0 {
				msg = strings.TrimSpace(tui.StripTerminalSequences(strings.Join(v.Lines, " ")))
			}
			if msg != "" {
				out = append(out, s.style(pal.fgMuted, "  "+msg))
			}
		case fe.Lines:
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

func (s *codewhaleSession) renderToolCardLocked(card fe.ToolCard, cols int, pal themePalette) []string {
	bullet := s.style(pal.fgOcean, "●")
	switch card.Status {
	case fe.ToolDone:
		bullet = s.style(pal.fgSuccess, "●")
	case fe.ToolError:
		bullet = s.style(pal.fgDanger, "●")
	case fe.ToolCancelled:
		bullet = s.style(pal.fgWarning, "●")
	case fe.ToolRunning, fe.ToolPending:
		spin := spinnerFrames[s.spinnerTick%len(spinnerFrames)]
		bullet = s.style(pal.fgOcean, spin)
	}

	title := strings.TrimSpace(card.Header)
	if title == "" {
		title = strings.TrimSpace(card.Name)
	}
	if title == "" {
		title = "tool"
	}

	diffStats := ""
	if card.Diff != nil && strings.TrimSpace(card.Diff.Text) != "" {
		adds, dels := countDiffChanges(card.Diff.Text)
		diffStats = " " + s.style(pal.fgMuted, "(") +
			s.style(pal.fgDiffAdd, fmt.Sprintf("+%d", adds)) + " " +
			s.style(pal.fgDiffDel, fmt.Sprintf("-%d", dels)) +
			s.style(pal.fgMuted, ")")
	}

	expanded := card.Expanded || s.expandTools
	hint := ""
	if card.Output != "" || card.Diff != nil || len(card.Result) > 0 {
		if expanded {
			hint = s.style(pal.fgMuted, " [Ctrl+T collapse]")
		} else {
			hint = s.style(pal.fgMuted, " [Ctrl+T expand]")
		}
	}

	header := fmt.Sprintf(" %s %s%s%s", bullet, s.style(pal.fgPrimary+ansiBold, title), diffStats, hint)
	out := []string{tui.TruncateToWidth(header, cols, "…", false)}

	avail := max(4, cols-5)
	if card.Diff != nil && strings.TrimSpace(card.Diff.Text) != "" {
		diffLines := strings.Split(strings.TrimRight(card.Diff.Text, "\n"), "\n")
		limit := len(diffLines)
		if !expanded && limit > 8 {
			limit = 8
		}
		for i := range limit {
			styled := s.styleDiffLine(diffLines[i], pal, avail)
			out = append(out, s.style(pal.fgBorder, "  │ ")+styled)
		}
		if !expanded && len(diffLines) > limit {
			out = append(out, s.style(pal.fgMuted, fmt.Sprintf("  └ … %d more diff lines (Ctrl+T)", len(diffLines)-limit)))
		}
		return out
	}

	bodyLines := card.Result
	if len(bodyLines) == 0 && strings.TrimSpace(card.Output) != "" {
		bodyLines = strings.Split(strings.TrimRight(card.Output, "\n"), "\n")
	}
	if len(bodyLines) == 0 {
		return out
	}

	limit := len(bodyLines)
	if !expanded && limit > 4 {
		limit = 4
	}
	for i := range limit {
		out = append(out, s.style(pal.fgBorder, "  │ ")+tui.TruncateToWidth(bodyLines[i], avail, "…", false))
	}
	if !expanded && len(bodyLines) > limit {
		out = append(out, s.style(pal.fgMuted, fmt.Sprintf("  └ … %d more lines (Ctrl+T)", len(bodyLines)-limit)))
	}
	return out
}

func countDiffChanges(diffText string) (adds, dels int) {
	for _, line := range strings.Split(diffText, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+"):
			adds++
		case strings.HasPrefix(line, "-"):
			dels++
		}
	}
	return adds, dels
}

func (s *codewhaleSession) styleDiffLine(line string, pal themePalette, avail int) string {
	trunc := tui.TruncateToWidth(line, avail, "…", false)
	switch {
	case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
		return s.style(pal.fgMuted+ansiBold, trunc)
	case strings.HasPrefix(line, "@@"):
		return s.style(pal.fgDiffHunk, trunc)
	case strings.HasPrefix(line, "+"):
		if s.noColor {
			return trunc
		}
		return pal.bgDiffAdd + pal.fgDiffAdd + padRight(trunc, avail) + ansiReset
	case strings.HasPrefix(line, "-"):
		if s.noColor {
			return trunc
		}
		return pal.bgDiffDel + pal.fgDiffDel + padRight(trunc, avail) + ansiReset
	default:
		return s.style(pal.fgSubtle, trunc)
	}
}

func (s *codewhaleSession) renderWorkingRowLocked(w fe.Working, cols int, pal themePalette) string {
	frames := w.Frames
	if len(frames) == 0 {
		frames = spinnerFrames
	}
	spin := frames[s.spinnerTick%len(frames)]
	msg := strings.TrimSpace(w.Message)
	if msg == "" {
		msg = "Working"
	}
	elapsedSec := 0
	if !w.StartedAt.IsZero() {
		if d := time.Since(w.StartedAt); d > 0 {
			elapsedSec = int(d.Seconds())
		}
	} else if !s.workingSince.IsZero() {
		if d := time.Since(s.workingSince); d > 0 {
			elapsedSec = int(d.Seconds())
		}
	}
	meta := fmt.Sprintf(" (%ds • esc to interrupt)", elapsedSec)
	row := " " + s.style(pal.fgOcean+ansiBold, spin+" ") + s.style(pal.fgOcean, msg) + s.style(ansiDim+pal.fgMuted, meta)
	return tui.TruncateToWidth(row, cols, "…", false)
}

func (s *codewhaleSession) renderShortcutsDrawerLocked(cols, maxRows int, pal themePalette) []string {
	if maxRows < 3 {
		return nil
	}
	entries := [][2]string{
		{"Shift+Tab", "cycle 5-mode permission posture"},
		{"← / Ctrl+X a", "toggle Sessions / Fleets / Receipts sidebar"},
		{"Ctrl+T / Ctrl+O", "expand / collapse tool output & diffs"},
		{"PgUp / PgDn", "scroll transcript (End jumps to bottom)"},
		{"?", "toggle this shortcuts drawer (Esc to close)"},
	}
	maxItems := max(1, maxRows-2)
	if len(entries) > maxItems {
		entries = entries[:maxItems]
	}
	out := make([]string, 0, len(entries)+2)
	out = append(out, s.renderShadedBandRow(cols, pal.bgDrawer, pal.fgOcean+ansiBold, "  Shortcuts", ansiDim+pal.fgMuted, "  (? or Esc to close)"))
	for _, e := range entries {
		keyCol := fmt.Sprintf("  %-18s", e[0])
		desc := tui.TruncateToWidth(e[1], max(4, cols-tui.VisibleWidth(keyCol)-1), "…", false)
		out = append(out, s.renderShadedBandRow(cols, pal.bgDrawer, pal.fgPrimary+ansiBold, keyCol, pal.fgMuted, desc))
	}
	out = append(out, s.renderShadedEmptyRow(cols, pal.bgDrawer))
	return out
}

func (s *codewhaleSession) renderShadedEmptyRow(cols int, bg string) string {
	if s.noColor || bg == "" {
		return ""
	}
	return bg + strings.Repeat(" ", cols) + ansiReset
}

func (s *codewhaleSession) renderShadedBandRow(cols int, bg, leadStyle, leadText, textStyle, text string) string {
	if s.noColor || bg == "" {
		return tui.TruncateToWidth(leadText+text, cols, "…", false)
	}
	var b strings.Builder
	b.WriteString(bg)
	if leadStyle != "" {
		b.WriteString(leadStyle)
	}
	b.WriteString(leadText)
	b.WriteString(ansiReset)
	b.WriteString(bg)
	if textStyle != "" {
		b.WriteString(textStyle)
	}
	b.WriteString(text)
	used := tui.VisibleWidth(leadText) + tui.VisibleWidth(text)
	if used < cols {
		b.WriteString(ansiReset)
		b.WriteString(bg)
		b.WriteString(strings.Repeat(" ", cols-used))
	}
	b.WriteString(ansiReset)
	return b.String()
}

func (s *codewhaleSession) renderDockLocked(cols, rows int) []string {
	pal := s.paletteLocked()
	var lines []string

	// Working shimmer spinner above composer when active.
	for _, n := range s.nodes[fe.RegionDock] {
		if w, ok := n.Node.(fe.Working); ok {
			lines = append(lines, s.renderWorkingRowLocked(w, cols, pal))
			break
		}
	}

	// Selector dialog in dock if active.
	for _, n := range s.nodes[fe.RegionDock] {
		switch v := n.Node.(type) {
		case fe.Selector:
			lines = append(lines, s.style(ansiBold+pal.fgOcean, " "+v.Title))
			if strings.TrimSpace(v.Confirm) != "" {
				lines = append(lines, s.style(pal.fgWarning, "  "+strings.TrimSpace(v.Confirm)))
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

	// Shortcuts drawer above composer when toggled with '?'.
	if s.shortcutsOpen {
		drawerBudget := max(3, rows-8)
		lines = append(lines, s.renderShortcutsDrawerLocked(cols, drawerBudget, pal)...)
	}

	// Rounded composer box.
	inner := cols - 3
	if inner < 8 {
		inner = 8
	}
	promptText := "Ask PiG-CodeWhale to do anything (Shift+Tab posture · ← sidebar · ? shortcuts)"
	if s.lastEditor != nil && strings.TrimSpace(s.lastEditor.Text) != "" {
		promptText = firstVisualLine(s.lastEditor.Text)
	}
	composerBody := " › " + promptText
	if !s.noColor {
		if s.lastEditor == nil || strings.TrimSpace(s.lastEditor.Text) == "" {
			composerBody = " " + s.style(pal.fgOcean, "›") + " " + s.style(pal.fgMuted, promptText)
		} else {
			composerBody = " " + s.style(pal.fgOcean, "›") + " " + s.style(pal.fgPrimary, promptText)
		}
	}

	lines = append(lines,
		s.style(pal.fgBorder, "╭"+strings.Repeat("─", inner)+"╮"),
		s.boxRow(composerBody, inner, pal),
		s.style(pal.fgBorder, "╰"+strings.Repeat("─", inner)+"╯"),
	)

	// Bottom status line: posture badge, Shift+Tab hint, fleet pill, receipts & snapshots count.
	modeBadge := s.modeBadgeTextLocked()
	fleetRole := nonEmpty(s.state.FleetRole, "coder")
	leftStatus := fmt.Sprintf(" %s Shift+Tab · fleet:%s · receipts:%d · snaps:%d · ? help",
		modeBadge, fleetRole, s.state.ReceiptCount, s.state.SnapshotCount)
	if !s.noColor {
		leftStatus = " " +
			s.style(ansiBold+s.modeColorLocked(pal), modeBadge) + " " +
			s.style(pal.fgMuted, "Shift+Tab") + " · " +
			s.style(pal.fgTeal, "fleet:"+fleetRole) + " · " +
			s.style(pal.fgMuted, fmt.Sprintf("receipts:%d · snaps:%d · ? help", s.state.ReceiptCount, s.state.SnapshotCount))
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

func clampLineWidth(line string, cols int) string {
	if cols <= 0 {
		return ""
	}
	if tui.VisibleWidth(line) > cols {
		line = tui.TruncateToWidth(line, cols, "", false)
	}
	if strings.Contains(line, "\x1b[") && !strings.HasSuffix(line, ansiReset) {
		line += ansiReset
	}
	return line
}

func clampVisualWidth(line string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if tui.VisibleWidth(line) <= maxCols {
		return line
	}
	return tui.TruncateToWidth(line, maxCols, "…", false)
}

func padRight(text string, targetWidth int) string {
	w := tui.VisibleWidth(text)
	if w >= targetWidth {
		return text
	}
	return text + strings.Repeat(" ", targetWidth-w)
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

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
