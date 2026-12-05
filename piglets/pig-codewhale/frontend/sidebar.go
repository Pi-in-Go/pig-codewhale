package frontend

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	sidebarMinSplitCols = 86
	sidebarGutterWidth  = 2 // 1-col vertical divider '│' + 1-col gap

	sbDividerDark   = "\x1b[38;2;74;80;88m"
	sbDividerLight  = "\x1b[38;2;208;215;222m"
	sbSelBgDark     = "\x1b[48;2;56;189;248m"  // CodeWhale ocean highlight
	sbSelBgLight    = "\x1b[48;2;186;230;253m" // Light ocean highlight
	sbSelFgNavyBold = "\x1b[38;2;0;16;40;1m"
	sbDotActiveCyan = "\x1b[38;2;56;189;248m"
)

type sidebarTab int

const (
	sidebarTabSessions sidebarTab = iota
	sidebarTabFleets
	sidebarTabReceipts
	sidebarTabCount
)

func (t sidebarTab) label() string {
	switch t {
	case sidebarTabFleets:
		return "Fleets"
	case sidebarTabReceipts:
		return "Receipts"
	default:
		return "Sessions"
	}
}

var canonicalFleetOrder = []string{"planner", "coder", "reviewer", "fast"}

var defaultFleetModels = map[string]string{
	"planner":  "claude-sonnet-4-5",
	"coder":    "deepseek-chat",
	"reviewer": "claude-sonnet-4-5",
	"fast":     "deepseek-flash",
}

// ReceiptSummary is a lightweight parsed view of .codewhale/receipts.jsonl for the Receipts tab.
type ReceiptSummary struct {
	TurnIndex int    `json:"turnIndex"`
	Timestamp string `json:"timestamp"`
	Mode      string `json:"mode"`
	FleetRole string `json:"fleetRole,omitempty"`
	Model     string `json:"model,omitempty"`
	PrevHash  string `json:"prevHash"`
	Hash      string `json:"hash"`
}

type receiptListState struct {
	Items  []ReceiptSummary
	Valid  bool
	Reason string
	Count  int
}

func sidebarLeftWidth(cols int) int {
	maxW := min(40, cols-50)
	w := 36
	if w > maxW {
		w = maxW
	}
	if w < 26 {
		w = 26
	}
	return w
}

func (s *codewhaleSession) effectiveSessionsLocked() []SessionSummary {
	if len(s.state.Sessions) > 0 {
		out := make([]SessionSummary, len(s.state.Sessions))
		for i, sess := range s.state.Sessions {
			if strings.TrimSpace(sess.Title) == "" {
				sess.Title = "Untitled session"
			}
			if sess.Source == "" {
				sess.Source = "pig"
			}
			if sess.Cwd == "" {
				sess.Cwd = s.effectiveCwdLocked()
			}
			out[i] = sess
		}
		return out
	}

	return []SessionSummary{
		{
			ID:     "current",
			Source: "pig",
			Title:  "Current CodeWhale session",
			Cwd:    s.effectiveCwdLocked(),
			Active: true,
		},
	}
}

type fleetRow struct {
	Role   string
	Model  string
	Active bool
}

func (s *codewhaleSession) effectiveFleetsLocked() []fleetRow {
	activeRole := strings.ToLower(strings.TrimSpace(s.state.FleetRole))
	if activeRole == "" {
		activeRole = "coder"
	}
	rows := make([]fleetRow, 0, len(canonicalFleetOrder))
	for _, role := range canonicalFleetOrder {
		model := ""
		if s.state.FleetRoles != nil {
			model = strings.TrimSpace(s.state.FleetRoles[role])
		}
		if model == "" {
			model = defaultFleetModels[role]
		}
		rows = append(rows, fleetRow{
			Role:   role,
			Model:  model,
			Active: role == activeRole,
		})
	}
	return rows
}

func (s *codewhaleSession) loadReceiptsLocked() receiptListState {
	cwd := s.effectiveCwdLocked()
	if cwd == "" {
		return receiptListState{
			Valid: true,
			Count: s.state.ReceiptCount,
		}
	}
	path := filepath.Join(cwd, ".codewhale", "receipts.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return receiptListState{
			Valid: true,
			Count: s.state.ReceiptCount,
		}
	}
	defer f.Close()

	var items []ReceiptSummary
	valid := true
	reason := ""
	prev := "genesis"

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec ReceiptSummary
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			valid = false
			reason = fmt.Sprintf("malformed JSON at #%d", len(items)+1)
			break
		}
		if rec.PrevHash != "" && rec.PrevHash != prev && len(items) > 0 {
			valid = false
			reason = fmt.Sprintf("chain break at turn %d", rec.TurnIndex)
		}
		if rec.Hash == "" {
			// Fallback deterministic short digest if a test fixture omitted hash.
			sum := sha256.Sum256([]byte(line))
			rec.Hash = hex.EncodeToString(sum[:])
		}
		prev = rec.Hash
		items = append(items, rec)
	}

	// Show most recent first in the sidebar list.
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}

	count := len(items)
	if count == 0 && s.state.ReceiptCount > 0 {
		count = s.state.ReceiptCount
	}
	return receiptListState{
		Items:  items,
		Valid:  valid,
		Reason: reason,
		Count:  count,
	}
}

func (s *codewhaleSession) initSidebarSelectionLocked() {
	s.sidebarScroll = 0
	s.sidebarSelected = 0
	switch s.sidebarTab {
	case sidebarTabSessions:
		sessions := s.effectiveSessionsLocked()
		for i, sess := range sessions {
			if sess.Active {
				s.sidebarSelected = i
				return
			}
		}
	case sidebarTabFleets:
		fleets := s.effectiveFleetsLocked()
		for i, fl := range fleets {
			if fl.Active {
				s.sidebarSelected = i
				return
			}
		}
	}
}

func (s *codewhaleSession) sidebarItemCountLocked() int {
	switch s.sidebarTab {
	case sidebarTabFleets:
		return len(s.effectiveFleetsLocked())
	case sidebarTabReceipts:
		r := s.loadReceiptsLocked()
		return len(r.Items)
	default:
		return len(s.effectiveSessionsLocked())
	}
}

func (s *codewhaleSession) handleSidebarInputLocked(data string) (handled bool, sendCmd string, sendFn func(string)) {
	// Let Ctrl+C / Ctrl+D pass through to the host.
	if tui.MatchesKey(data, tui.Key.Ctrl("c")) || tui.MatchesKey(data, tui.Key.Ctrl("d")) {
		return false, "", nil
	}

	switch {
	case isEscapeKey(data), isRightKey(data):
		s.sidebarOpen = false
		s.paintLocked()
		return true, "", nil

	case isUpKey(data), isRuneKey(data, "k"):
		n := s.sidebarItemCountLocked()
		if n > 0 && s.sidebarSelected > 0 {
			s.sidebarSelected--
			s.paintLocked()
		}
		return true, "", nil

	case isDownKey(data), isRuneKey(data, "j"):
		n := s.sidebarItemCountLocked()
		if n > 0 && s.sidebarSelected < n-1 {
			s.sidebarSelected++
			s.paintLocked()
		}
		return true, "", nil

	case isShiftTabKey(data):
		s.sidebarTab = (s.sidebarTab - 1 + sidebarTabCount) % sidebarTabCount
		s.initSidebarSelectionLocked()
		s.paintLocked()
		return true, "", nil

	case isTabKey(data):
		s.sidebarTab = (s.sidebarTab + 1) % sidebarTabCount
		s.initSidebarSelectionLocked()
		s.paintLocked()
		return true, "", nil

	case isEnterKey(data):
		switch s.sidebarTab {
		case sidebarTabSessions:
			sessions := s.effectiveSessionsLocked()
			var target *SessionSummary
			if s.sidebarSelected >= 0 && s.sidebarSelected < len(sessions) {
				cp := sessions[s.sidebarSelected]
				target = &cp
			}
			s.sidebarOpen = false
			s.paintLocked()
			if target != nil && !target.Active && target.ID != "" && target.ID != "current" {
				if s.env.Send != nil {
					return true, "/takeover " + target.ID, s.env.Send
				}
			}
			return true, "", nil

		case sidebarTabFleets:
			fleets := s.effectiveFleetsLocked()
			var role string
			if s.sidebarSelected >= 0 && s.sidebarSelected < len(fleets) {
				role = fleets[s.sidebarSelected].Role
			}
			s.sidebarOpen = false
			s.paintLocked()
			if role != "" && s.env.Send != nil {
				return true, "/fleet use " + role, s.env.Send
			}
			return true, "", nil

		case sidebarTabReceipts:
			s.sidebarOpen = false
			s.paintLocked()
			if s.env.Send != nil {
				return true, "/receipts verify", s.env.Send
			}
			return true, "", nil
		}
	}

	// Consume other keys while the sidebar owns focus so they do not leak into the composer.
	return true, "", nil
}

func (s *codewhaleSession) renderSidebarLocked(width, rows int) []string {
	out := make([]string, rows)
	if width <= 0 || rows <= 0 {
		return out
	}
	pal := s.paletteLocked()

	// Row 0: Title header.
	title := "  " + s.style(pal.fgOcean+ansiBold, "CodeWhale") + " " + s.style(pal.fgMuted, "Sidebar")
	out[0] = clampLineWidth(title, width)

	// Row 1: 3-tab strip (Sessions | Fleets | Receipts).
	if rows >= 2 {
		out[1] = clampLineWidth(s.renderSidebarTabsLocked(width, pal), width)
	}

	// Row 2: subtle rule.
	if rows >= 3 {
		ruleW := max(1, width-2)
		out[2] = clampLineWidth(" "+s.style(pal.fgBorder, strings.Repeat("─", ruleW)), width)
	}

	listTop := 3
	footerRow := rows - 1
	listBudget := footerRow - listTop

	if listBudget > 0 {
		var body []string
		switch s.sidebarTab {
		case sidebarTabFleets:
			body = s.renderSidebarFleetsLocked(width, listBudget, pal)
		case sidebarTabReceipts:
			body = s.renderSidebarReceiptsLocked(width, listBudget, pal)
		default:
			body = s.renderSidebarSessionsLocked(width, listBudget, pal)
		}
		for i := 0; i < listBudget && i < len(body); i++ {
			out[listTop+i] = clampLineWidth(body[i], width)
		}
	}

	// Bottom footer hint.
	if rows >= 4 {
		hint := "  tab switch · ↑/↓ move · enter · →/esc"
		switch s.sidebarTab {
		case sidebarTabSessions:
			hint = "  tab · ↑/↓ · enter takeover · →/esc"
		case sidebarTabFleets:
			hint = "  tab · ↑/↓ · enter /fleet use · →/esc"
		case sidebarTabReceipts:
			hint = "  tab · enter /receipts verify · →/esc"
		}
		trunc := tui.TruncateToWidth(hint, width, "…", false)
		out[footerRow] = clampLineWidth(s.style(ansiDim+pal.fgMuted, trunc), width)
	}

	return out
}

func (s *codewhaleSession) renderSidebarTabsLocked(width int, pal themePalette) string {
	tabs := []sidebarTab{sidebarTabSessions, sidebarTabFleets, sidebarTabReceipts}
	var b strings.Builder
	b.WriteString("  ")
	for i, tab := range tabs {
		if i > 0 {
			b.WriteString(" ")
		}
		label := " " + tab.label() + " "
		if tab == s.sidebarTab {
			if s.noColor {
				b.WriteString("[" + tab.label() + "]")
			} else {
				b.WriteString(pal.bgComposer + pal.fgOcean + ansiBold + label + ansiReset)
			}
		} else {
			b.WriteString(s.style(pal.fgMuted, label))
		}
	}
	return tui.TruncateToWidth(b.String(), width, "…", false)
}

func (s *codewhaleSession) renderSidebarSelectedRow(plain string, width int, pal themePalette) string {
	padded := padRight(tui.TruncateToWidth(plain, width, "…", false), width)
	if s.noColor {
		return padded
	}
	bg := sbSelBgDark
	if !pal.isDark {
		bg = sbSelBgLight
	}
	return bg + sbSelFgNavyBold + padded + ansiReset
}

func (s *codewhaleSession) renderSidebarSessionsLocked(width, budget int, pal themePalette) []string {
	sessions := s.effectiveSessionsLocked()
	if len(sessions) == 0 {
		return []string{s.style(ansiDim+pal.fgMuted, "  No sessions discovered.")}
	}
	if s.sidebarSelected < 0 {
		s.sidebarSelected = 0
	}
	if s.sidebarSelected >= len(sessions) {
		s.sidebarSelected = len(sessions) - 1
	}

	vrows := make([]string, 0, len(sessions)*2)
	selStart := 0
	selEnd := 0
	for i, sess := range sessions {
		selected := i == s.sidebarSelected
		if selected {
			selStart = len(vrows)
			selEnd = len(vrows) + 1
		}
		dot := "○"
		dotStyle := ansiDim + pal.fgMuted
		if sess.Active {
			dot = "●"
			dotStyle = sbDotActiveCyan + ansiBold
		}
		selGlyph := " "
		if selected {
			selGlyph = "›"
		}
		title := oneLine(strings.TrimSpace(sess.Title))
		if title == "" {
			title = sess.ID
		}
		meta := sess.Source
		if sess.ID != "" {
			meta += " · " + shortID(sess.ID, 12)
		}
		if sess.Active {
			meta += " · active"
		}

		titleBudget := max(4, width-6)
		metaBudget := max(4, width-6)
		tTrunc := tui.TruncateToWidth(title, titleBudget, "…", false)
		mTrunc := tui.TruncateToWidth(meta, metaBudget, "…", false)

		if selected {
			vrows = append(vrows,
				s.renderSidebarSelectedRow(" "+selGlyph+" "+dot+" "+tTrunc, width, pal),
				s.renderSidebarSelectedRow("     "+mTrunc, width, pal),
			)
		} else {
			vrows = append(vrows,
				" "+selGlyph+" "+s.style(dotStyle, dot)+" "+s.style(pal.fgPrimary, tTrunc),
				"     "+s.style(ansiDim+pal.fgMuted, mTrunc),
			)
		}
	}

	return s.sliceSidebarRowsLocked(vrows, selStart, selEnd, budget)
}

func (s *codewhaleSession) renderSidebarFleetsLocked(width, budget int, pal themePalette) []string {
	fleets := s.effectiveFleetsLocked()
	if s.sidebarSelected < 0 {
		s.sidebarSelected = 0
	}
	if s.sidebarSelected >= len(fleets) {
		s.sidebarSelected = len(fleets) - 1
	}

	vrows := make([]string, 0, len(fleets)*2+1)
	vrows = append(vrows, "  "+s.style(ansiDim+pal.fgMuted, "ROLE        MODEL"))

	selStart := 0
	selEnd := 0
	for i, fl := range fleets {
		selected := i == s.sidebarSelected
		if selected {
			selStart = len(vrows)
			selEnd = len(vrows)
		}
		marker := " "
		if fl.Active {
			marker = "●"
		}
		selGlyph := " "
		if selected {
			selGlyph = "›"
		}
		roleCol := fmt.Sprintf("%-9s", fl.Role)
		modelBudget := max(4, width-16)
		modelTrunc := tui.TruncateToWidth(fl.Model, modelBudget, "…", false)

		if selected {
			vrows = append(vrows, s.renderSidebarSelectedRow(fmt.Sprintf(" %s %s %s %s", selGlyph, marker, roleCol, modelTrunc), width, pal))
		} else {
			dotStyled := s.style(pal.fgMuted, marker)
			roleStyled := s.style(pal.fgPrimary, roleCol)
			if fl.Active {
				dotStyled = s.style(pal.fgTeal+ansiBold, marker)
				roleStyled = s.style(pal.fgTeal+ansiBold, roleCol)
			}
			vrows = append(vrows, " "+selGlyph+" "+dotStyled+" "+roleStyled+" "+s.style(pal.fgMuted, modelTrunc))
		}
	}

	return s.sliceSidebarRowsLocked(vrows, selStart, selEnd, budget)
}

func (s *codewhaleSession) renderSidebarReceiptsLocked(width, budget int, pal themePalette) []string {
	recState := s.loadReceiptsLocked()
	vrows := make([]string, 0, len(recState.Items)*2+3)

	statusBadge := s.style(pal.fgSuccess+ansiBold, "✓ Chain Verified")
	if !recState.Valid {
		statusBadge = s.style(pal.fgDanger+ansiBold, "✗ Chain Broken")
	}
	vrows = append(vrows, "  "+statusBadge+s.style(pal.fgMuted, fmt.Sprintf(" (%d)", recState.Count)))
	if recState.Reason != "" {
		vrows = append(vrows, "  "+s.style(pal.fgDanger, tui.TruncateToWidth(recState.Reason, max(4, width-3), "…", false)))
	}
	vrows = append(vrows, "")

	if len(recState.Items) == 0 {
		vrows = append(vrows, "  "+s.style(ansiDim+pal.fgMuted, "No turn receipts recorded yet."))
		vrows = append(vrows, "  "+s.style(ansiDim+pal.fgMuted, "Press Enter to run /receipts verify."))
		return s.sliceSidebarRowsLocked(vrows, 0, 0, budget)
	}

	if s.sidebarSelected < 0 {
		s.sidebarSelected = 0
	}
	if s.sidebarSelected >= len(recState.Items) {
		s.sidebarSelected = len(recState.Items) - 1
	}

	selStart := 0
	selEnd := 0
	for i, item := range recState.Items {
		selected := i == s.sidebarSelected
		if selected {
			selStart = len(vrows)
			selEnd = len(vrows) + 1
		}
		selGlyph := " "
		if selected {
			selGlyph = "›"
		}
		shortHash := shortID(item.Hash, 12)
		line1 := fmt.Sprintf("#%d %s", item.TurnIndex, shortHash)
		meta := nonEmpty(item.Mode, "accept-edits")
		if item.FleetRole != "" {
			meta += " · " + item.FleetRole
		}
		l1Trunc := tui.TruncateToWidth(line1, max(4, width-5), "…", false)
		mTrunc := tui.TruncateToWidth(meta, max(4, width-5), "…", false)

		if selected {
			vrows = append(vrows,
				s.renderSidebarSelectedRow(" "+selGlyph+" "+l1Trunc, width, pal),
				s.renderSidebarSelectedRow("   "+mTrunc, width, pal),
			)
		} else {
			vrows = append(vrows,
				" "+selGlyph+" "+s.style(pal.fgPrimary, l1Trunc),
				"   "+s.style(ansiDim+pal.fgMuted, mTrunc),
			)
		}
	}

	return s.sliceSidebarRowsLocked(vrows, selStart, selEnd, budget)
}

func (s *codewhaleSession) sliceSidebarRowsLocked(vrows []string, selStart, selEnd, budget int) []string {
	if budget <= 0 || len(vrows) == 0 {
		return nil
	}
	if selStart < s.sidebarScroll {
		s.sidebarScroll = selStart
	}
	if selEnd >= s.sidebarScroll+budget {
		s.sidebarScroll = selEnd - budget + 1
	}
	maxScroll := max(0, len(vrows)-budget)
	if s.sidebarScroll > maxScroll {
		s.sidebarScroll = maxScroll
	}
	if s.sidebarScroll < 0 {
		s.sidebarScroll = 0
	}
	end := min(len(vrows), s.sidebarScroll+budget)
	return vrows[s.sidebarScroll:end]
}

func shortID(id string, maxLen int) string {
	r := []rune(strings.TrimSpace(id))
	if len(r) <= maxLen || maxLen <= 1 {
		return string(r)
	}
	return string(r[:maxLen])
}
