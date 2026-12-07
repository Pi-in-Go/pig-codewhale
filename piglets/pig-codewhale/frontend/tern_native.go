package frontend

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

const (
	codewhaleBrandName    = "pig-codewhale"
	codewhaleBrandVersion = "0.1.0"
)

// codewhaleNativeUIState holds interactive native-Tern state shared across hooks
// (sidebar refresh trigger, latest decoded CodeWhaleState snapshot, and Ctrl+X chord).
type codewhaleNativeUIState struct {
	mu          sync.Mutex
	refresh     func()
	state       *CodeWhaleState
	ctrlXPrefix bool
	sidebarHide bool
}

func (u *codewhaleNativeUIState) setRefresh(fn func()) {
	u.mu.Lock()
	u.refresh = fn
	u.mu.Unlock()
}

func (u *codewhaleNativeUIState) triggerRefresh() {
	u.mu.Lock()
	fn := u.refresh
	u.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (u *codewhaleNativeUIState) updateState(st CodeWhaleState) {
	u.mu.Lock()
	cp := st
	u.state = &cp
	u.mu.Unlock()
}

func (u *codewhaleNativeUIState) cachedState() (CodeWhaleState, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state == nil {
		return CodeWhaleState{}, false
	}
	return *u.state, true
}

func (u *codewhaleNativeUIState) sidebarHidden() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.sidebarHide
}

// handleKey maps pig-codewhale's keybinds that have real behavior in native Tern mode:
//   - Shift+Tab cycles the 5-mode permission posture via "/mode cycle" (frontend.go:542)
//   - Ctrl+X a toggles the docked side panel visibility (frontend.go:508-523)
func (u *codewhaleNativeUIState) handleKey(ev ternfe.KeyEvent) bool {
	u.mu.Lock()
	if u.ctrlXPrefix {
		u.ctrlXPrefix = false
		if ev.Key.Is("a") || ev.Raw == "a" || ev.Raw == "A" {
			u.sidebarHide = !u.sidebarHide
			fn := u.refresh
			u.mu.Unlock()
			if fn != nil {
				fn()
			}
			return true
		}
	}
	if ev.Key.Is("ctrl+x") || ev.Raw == "\x18" {
		u.ctrlXPrefix = true
		u.mu.Unlock()
		return true
	}
	u.mu.Unlock()

	if ev.Key.Is("shift+tab") || ev.Raw == "\x1b[Z" {
		if ev.Send != nil {
			ev.Send("/mode cycle")
		}
		return true
	}
	return false
}

// codewhaleNativeFrontend wraps ternfe.FrontendWith so that:
//   - PIG_CODEWHALE_STOCK_TUI=1 declines both native and ANSI (falling back to PiG's stock TUI).
//   - A nil Getenv on fe.Env (used by some unit tests) declines cleanly.
type codewhaleNativeFrontend struct {
	inner fe.Frontend
}

func newCodeWhaleNativeFrontend() fe.Frontend {
	uiState := &codewhaleNativeUIState{}
	return codewhaleNativeFrontend{
		inner: ternfe.FrontendWith(ternfe.Options{
			Brand: &ternfe.Brand{
				Name:    codewhaleBrandName,
				Version: codewhaleBrandVersion,
				Welcome: func(ctx ternfe.WelcomeContext) (tern.WireNode, bool) {
					return codewhaleWelcomeNode(ctx, uiState)
				},
			},
			ToolMapper: codewhaleToolMapper,
			SideRegion: &ternfe.SideRegion{
				Side:       ui.SideRight,
				Variant:    ui.OverlayEdge,
				Size:       ui.SizeSM,
				Role:       "codewhale.sidebar",
				Head:       ui.T(">_ " + codewhaleBrandName),
				SetRefresh: uiState.setRefresh,
				Nodes: func(ctx ternfe.SideRegionContext) []tern.Element {
					return codewhaleSideRegionNodes(ctx, uiState)
				},
			},
			WorkingRenderer: codewhaleWorkingRenderer,
			TurnReceipt: func(ctx ternfe.TurnReceiptContext) (tern.Element, bool) {
				return codewhaleTurnReceipt(ctx, uiState)
			},
			FormCardRenderer: &ternfe.FormCardRenderer{
				Build:    codewhaleFormCardBuild,
				OnAction: codewhaleFormCardAction,
			},
			ToastMapper: codewhaleToastMapper,
			AssistantTurnFooter: func(ctx ternfe.AssistantTurnContext) (tern.WireNode, bool) {
				return codewhaleAssistantTurnFooter(ctx, uiState)
			},
			FooterFilter: func(f fe.Footer) fe.Footer {
				return codewhaleFooterFilter(f, uiState)
			},
			OverlayMapper:   codewhaleOverlayMapper,
			DockLinesMapper: codewhaleDockLinesMapper,
			OnKey:           uiState.handleKey,
			StructuredTranscript: fe.StructuredTranscriptOptions{
				Toasts:         true,
				AssistantTurns: true,
				FormCards:      true,
			},
		}),
	}
}

func (f codewhaleNativeFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv == nil {
		return nil, nil
	}
	if env.Getenv("PIG_CODEWHALE_STOCK_TUI") == "1" {
		return nil, nil
	}
	return f.inner.Open(env)
}

// codewhaleWelcomeNode builds pig-codewhale's native Tern welcome card replacing
// PiG's startup header lines, mirroring renderHeaderLocked (render.go:360-409)
// strictly from real CodeWhaleState fields when present.
func codewhaleWelcomeNode(ctx ternfe.WelcomeContext, uiState *codewhaleNativeUIState) (tern.WireNode, bool) {
	name := strings.TrimSpace(ctx.Name)
	if name == "" {
		name = codewhaleBrandName
	}
	ver := strings.TrimSpace(ctx.Version)
	var st CodeWhaleState
	hasState := false
	if uiState != nil {
		st, hasState = uiState.cachedState()
	}
	if hasState && strings.TrimSpace(st.Version) != "" {
		ver = strings.TrimSpace(st.Version)
	}
	head := ">_ " + name
	if ver != "" {
		head += " (v" + strings.TrimPrefix(ver, "v") + ")"
	}

	children := []tern.WireNode{}
	if hasState {
		var spans []any
		addSep := func() {
			if len(spans) > 0 {
				spans = append(spans, map[string]any{"t": " · ", "s": "dim"})
			}
		}
		if m := strings.TrimSpace(st.Mode); m != "" {
			spans = append(spans, map[string]any{
				"t": codewhaleModeBadgeText(st.Mode, st.ModeLabel),
				"s": codewhaleModeSpanStyle(st.Mode),
			})
		}
		if role := strings.TrimSpace(st.FleetRole); role != "" {
			addSep()
			spans = append(spans, map[string]any{"t": "fleet:", "s": "dim"}, map[string]any{"t": role, "s": "accent"})
		}
		if st.ReceiptCount > 0 || st.SnapshotCount > 0 {
			addSep()
			spans = append(spans, map[string]any{
				"t": fmt.Sprintf("receipts:%d · snaps:%d", st.ReceiptCount, st.SnapshotCount),
				"s": "muted",
			})
		}
		if len(spans) > 0 {
			children = append(children, tern.WireNode{
				ID: ctx.ID + ".meta",
				K:  tern.KindText,
				P:  map[string]any{"spans": spans},
			})
		}
	}

	children = append(children, tern.WireNode{
		ID: ctx.ID + ".sub",
		K:  tern.KindText,
		P: map[string]any{
			"spans": []any{
				map[string]any{"t": "/mode", "s": "mono"},
				map[string]any{"t": " posture · ", "s": "dim"},
				map[string]any{"t": "/fleet", "s": "mono"},
				map[string]any{"t": " role · ", "s": "dim"},
				map[string]any{"t": "/receipts", "s": "mono"},
				map[string]any{"t": " receipts · ", "s": "dim"},
				map[string]any{"t": "/undo", "s": "mono"},
				map[string]any{"t": " snapshot · ", "s": "dim"},
				map[string]any{"t": "shift+tab", "s": "mono"},
				map[string]any{"t": " cycle posture", "s": "dim"},
			},
		},
	})

	return tern.WireNode{
		ID: ctx.ID,
		K:  tern.KindCard,
		P: map[string]any{
			"role": "codewhale.welcome",
			"head": head,
		},
		C: children,
	}, true
}

// codewhaleToolMapper maps PiG tool calls to native TSP kinds matching
// renderToolCardLocked (render.go:478-558) with native diff, shell, and file
// link presentations.
func codewhaleToolMapper(id string, tool fe.ToolCard) (ternfe.ToolPresentation, bool) {
	name := strings.ToLower(strings.TrimSpace(tool.Name))
	argStr := func(keys ...string) string {
		if tool.Arguments == nil {
			return ""
		}
		for _, k := range keys {
			if v, ok := tool.Arguments[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	badges := codewhaleToolStatusBadges(tool.Status)

	if tool.Diff != nil && strings.TrimSpace(tool.Diff.Text) != "" {
		return mapCodeWhaleDiffTool(id, tool, argStr), true
	}

	switch name {
	case "bash", "shell", "exec", "run_command", "command":
		cmd := oneLine(argStr("command", "cmd"))
		if cmd == "" {
			cmd = oneLine(strings.TrimPrefix(strings.TrimSpace(tool.Header), "$ "))
		}
		running := tool.Status == fe.ToolRunning || tool.Status == fe.ToolPending
		props := map[string]any{
			"lang": "bash",
			"presentation": map[string]any{
				"kind":    "command",
				"command": cmd,
				"running": running,
				"output":  tool.Output,
			},
			"preview":    map[string]any{"lines": 6},
			"liveOrigin": running,
		}
		var meta []any
		if tool.Elapsed > 0 {
			meta = append(meta, formatCodeWhaleDuration(tool.Elapsed))
		}
		var body []tern.WireNode
		outText := tool.Output
		if strings.TrimSpace(outText) == "" && len(tool.Result) > 0 {
			outText = strings.Join(tool.Result, "\n")
		}
		if strings.TrimSpace(outText) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P: map[string]any{
					"text": outText,
					"lang": "text",
				},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindShell,
			Role:       "codewhale.tool.shell",
			Title:      "Run command",
			Target:     cmd,
			TargetKind: "command",
			Badges:     badges,
			Meta:       meta,
			Props:      props,
			Body:       body,
		}, true

	case "edit", "write", "apply_patch", "patch", "replace":
		path := argStr("path", "file_path", "filePath")
		title := "Edit file"
		if name == "write" {
			title = "Write file"
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "codewhale.tool.edit",
			Title:      title,
			Target:     path,
			TargetKind: "path",
			Badges:     badges,
		}, true

	case "read", "read_file", "view_file":
		path := argStr("path", "file_path", "filePath")
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "codewhale.tool.read",
			Title:      "Read file",
			Target:     path,
			TargetKind: "path",
			Badges:     badges,
		}, true

	case "grep", "search", "find", "glob":
		target := argStr("pattern", "query", "path")
		title := "Search"
		if name == "glob" || name == "find" {
			title = "Find files"
		}
		return ternfe.ToolPresentation{
			Kind:   tern.KindTool,
			Role:   "codewhale.tool.search",
			Title:  title,
			Target: target,
			Badges: badges,
		}, true
	}
	return ternfe.ToolPresentation{}, false
}

func mapCodeWhaleDiffTool(_ string, tool fe.ToolCard, argStr func(...string) string) ternfe.ToolPresentation {
	path := argStr("path", "file_path", "filePath")
	diffText := strings.TrimSpace(tool.Diff.Text)
	adds, dels := countDiffChanges(diffText)
	badges := codewhaleToolStatusBadges(tool.Status)
	if adds > 0 {
		badges = append(badges, map[string]any{"t": fmt.Sprintf("+%d", adds), "s": "ok"})
	}
	if dels > 0 {
		badges = append(badges, map[string]any{"t": fmt.Sprintf("-%d", dels), "s": "bad"})
	}
	props := map[string]any{
		"patch": diffText,
	}
	if path != "" {
		props["path"] = path
		if lang := codewhaleLangFromPath(path); lang != "" {
			props["lang"] = lang
		}
	}
	if adds > 0 {
		props["added"] = adds
	}
	if dels > 0 {
		props["removed"] = dels
	}
	return ternfe.ToolPresentation{
		Kind:       tern.KindDiff,
		Role:       "codewhale.tool.diff",
		Title:      "Edit file",
		Target:     path,
		TargetKind: "path",
		Badges:     badges,
		Props:      props,
	}
}

// parseCodeWhaleStateFromFooter extracts CodeWhaleState from Footer.ExtensionStatuses
// ("codewhale-state:<json>").
func parseCodeWhaleStateFromFooter(footer fe.Footer) (CodeWhaleState, bool) {
	for _, raw := range footer.ExtensionStatuses {
		plain := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if idx := strings.Index(plain, codewhaleStatePrefix); idx >= 0 {
			payload := strings.TrimSpace(plain[idx+len(codewhaleStatePrefix):])
			var parsed CodeWhaleState
			if err := json.Unmarshal([]byte(payload), &parsed); err == nil {
				return parsed, true
			}
		}
	}
	return CodeWhaleState{}, false
}

// codewhaleSideRegionNodes builds pig-codewhale's side panel in Tern's layer
// when wide enough (>= 86 cols, matching sidebarMinSplitCols in sidebar.go:17)
// and not hidden via Ctrl+X a. Shows only real data from CodeWhaleState and
// fe.Footer — never hard-coded defaultFleetModels.
func codewhaleSideRegionNodes(ctx ternfe.SideRegionContext, uiState *codewhaleNativeUIState) []tern.Element {
	if !ctx.HasFooter || ctx.Cols < sidebarMinSplitCols {
		return nil
	}
	if uiState != nil && uiState.sidebarHidden() {
		return nil
	}
	f := ctx.Footer
	st, hasState := parseCodeWhaleStateFromFooter(f)
	if hasState && uiState != nil {
		uiState.updateState(st)
	} else if !hasState && uiState != nil {
		st, hasState = uiState.cachedState()
	}

	model := strings.TrimSpace(st.Model)
	if model == "" {
		model = strings.TrimSpace(f.Model)
	}
	cwd := strings.TrimSpace(st.Cwd)
	if cwd == "" {
		cwd = strings.TrimSpace(f.Cwd)
	}
	branch := strings.TrimSpace(st.GitBranch)
	if branch == "" {
		branch = strings.TrimSpace(f.GitBranch)
	}

	var pairs []ui.Pair
	if hasState && strings.TrimSpace(st.Mode) != "" {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Posture"),
			V: ui.Spans(ui.Span{
				T: codewhaleModeBadgeText(st.Mode, st.ModeLabel),
				S: codewhaleModeSpanStyle(st.Mode),
			}),
		})
	}
	if hasState && strings.TrimSpace(st.FleetRole) != "" {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Fleet"),
			V: ui.Spans(ui.Span{T: st.FleetRole, S: "accent"}),
		})
	}
	if model != "" {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Model"),
			V: ui.Spans(ui.Span{T: model, S: "accent"}),
		})
	}
	if cwd != "" {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Dir"),
			V: ui.Spans(ui.Span{T: shortPath(cwd), S: "mono"}),
		})
	}
	if branch != "" {
		br := branch
		if hasState && st.GitDirty {
			br += "*"
		}
		pairs = append(pairs, ui.Pair{
			K: ui.T("Branch"),
			V: ui.Spans(ui.Span{T: br, S: "mono"}),
		})
	}
	if hasState {
		pairs = append(pairs,
			ui.Pair{K: ui.T("Receipts"), V: ui.T(strconv.Itoa(st.ReceiptCount))},
			ui.Pair{K: ui.T("Snapshots"), V: ui.T(strconv.Itoa(st.SnapshotCount))},
		)
	}
	if hasState && strings.TrimSpace(st.LinkedSession) != "" {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Takeover"),
			V: ui.Spans(ui.Span{T: st.LinkedSession, S: "mono"}),
		})
	}
	if ctx.Working {
		pairs = append(pairs, ui.Pair{
			K: ui.T("Status"),
			V: ui.Spans(ui.Span{T: "working", S: "warning"}),
		})
	}

	if len(pairs) == 0 {
		return nil
	}
	els := []tern.Element{
		ui.KV{
			Common: ui.Common{Key: "status", Role: "codewhale.sidebar.status"},
			Items:  pairs,
		},
	}

	if !f.ContextUsage.Unknown && f.ContextUsage.ContextWindow > 0 {
		usedPct := math.Max(0, math.Min(100, f.ContextUsage.Percent))
		leftPct := math.Max(0, 100-usedPct)
		val := usedPct / 100.0
		warnAt, badAt := 0.70, 0.90
		els = append(els, ui.Meter{
			Common:     ui.Common{Key: "context", Role: "codewhale.sidebar.context"},
			Value:      &val,
			Style:      ui.MeterBlocks,
			Steps:      10,
			Thresholds: &ui.Thresholds{Warn: &warnAt, Bad: &badAt},
			Label:      ui.T(fmt.Sprintf("%.0f%% context left", leftPct)),
			Total:      ui.T(fmt.Sprintf("%.0f%% used", usedPct)),
		})
	}

	// Fleet roles table strictly from real CodeWhaleState.FleetRoles (never defaultFleetModels).
	if hasState && len(st.FleetRoles) > 0 {
		activeRole := strings.ToLower(strings.TrimSpace(st.FleetRole))
		var rows []ui.TableRow
		seen := make(map[string]struct{}, len(st.FleetRoles))
		for _, role := range canonicalFleetOrder {
			if m := strings.TrimSpace(st.FleetRoles[role]); m != "" {
				seen[role] = struct{}{}
				label := role
				if role == activeRole {
					label = "● " + role
				}
				rows = append(rows, ui.TableRow{
					ID: "fleet-" + role,
					Cells: map[string]ui.Cell{
						"role":  ui.T(label),
						"model": ui.T(m),
					},
				})
			}
		}
		for role, m := range st.FleetRoles {
			if _, ok := seen[role]; ok || strings.TrimSpace(m) == "" {
				continue
			}
			label := role
			if strings.ToLower(role) == activeRole {
				label = "● " + role
			}
			rows = append(rows, ui.TableRow{
				ID: "fleet-" + role,
				Cells: map[string]ui.Cell{
					"role":  ui.T(label),
					"model": ui.T(strings.TrimSpace(m)),
				},
			})
		}
		if len(rows) > 0 {
			els = append(els, ui.Table{
				Common: ui.Common{Key: "fleets", Role: "codewhale.sidebar.fleets"},
				Cols: []ui.Column{
					{ID: "role", Head: ui.T("Fleet"), Mono: true},
					{ID: "model", Head: ui.T("Model"), Grow: 1},
				},
				Rows: rows,
			})
		}
	}

	// Discovered sessions table from real CodeWhaleState.Sessions.
	if hasState && len(st.Sessions) > 0 {
		limit := min(len(st.Sessions), 6)
		rows := make([]ui.TableRow, 0, limit)
		for i := range limit {
			sess := st.Sessions[i]
			title := nonEmpty(sess.Title, sess.ID)
			if sess.Active {
				title = "● " + title
			}
			rows = append(rows, ui.TableRow{
				ID: fmt.Sprintf("sess-%d", i),
				Cells: map[string]ui.Cell{
					"src":   ui.T(nonEmpty(sess.Source, "pig")),
					"title": ui.T(oneLine(title)),
				},
			})
		}
		els = append(els, ui.Table{
			Common: ui.Common{Key: "sessions", Role: "codewhale.sidebar.sessions"},
			Cols: []ui.Column{
				{ID: "src", Head: ui.T("Src"), Mono: true},
				{ID: "title", Head: ui.T("Session"), Grow: 1},
			},
			Rows: rows,
		})
	}

	if hasState && len(st.Warnings) > 0 {
		warnPairs := make([]ui.Pair, 0, len(st.Warnings))
		for i, w := range st.Warnings {
			warnPairs = append(warnPairs, ui.Pair{
				K: ui.T(strconv.Itoa(i + 1)),
				V: ui.Spans(ui.Span{T: oneLine(w), S: "warning"}),
			})
		}
		els = append(els, ui.KV{
			Common: ui.Common{Key: "warnings", Role: "codewhale.sidebar.warnings"},
			Items:  warnPairs,
		})
	}

	return els
}

// codewhaleWorkingRenderer draws pig-codewhale's working row with spinner,
// elapsed timer, and interruptible Stop button wired to Env.Interrupt.
func codewhaleWorkingRenderer(ctx ternfe.WorkingContext) (tern.Element, bool) {
	msg := strings.TrimSpace(ctx.Working.Message)
	if msg == "" {
		msg = "Working…"
	}
	kids := []tern.Element{
		ui.Spinner{
			Common: ui.Common{Key: "spin", Role: "codewhale.working.spinner"},
			Label:  ui.T(msg),
			Style:  ui.SpinnerBraille,
		},
	}
	if !ctx.StartedAt.IsZero() {
		kids = append(kids, ui.Elapsed{
			Common: ui.Common{Key: "elapsed", Role: "codewhale.working.elapsed"},
			Format: ui.ElapsedShort,
		})
	}
	if ctx.Interrupt != nil {
		interrupt := ctx.Interrupt
		kids = append(kids, ui.Button{
			Common: ui.Common{
				Key:     "stop",
				Role:    "codewhale.working.stop",
				Tone:    ui.ToneError,
				OnClick: func(*tern.Action) { interrupt() },
			},
			Text: "Stop",
			Keys: []string{"escape"},
		})
	}
	return ui.Row{
		Common:   ui.Common{Key: ctx.ID, Role: "codewhale.working"},
		Gap:      ui.GapSM,
		Align:    ui.AlignCenter,
		Children: kids,
	}, true
}

// (model · posture · fleet · duration · context left).
func codewhaleTurnReceipt(ctx ternfe.TurnReceiptContext, uiState *codewhaleNativeUIState) (tern.Element, bool) {
	st, hasState := parseCodeWhaleStateFromFooter(ctx.Footer)
	if !hasState && uiState != nil {
		st, hasState = uiState.cachedState()
	}
	var spans []ui.Span
	addSep := func() {
		if len(spans) > 0 {
			spans = append(spans, ui.Span{T: " · ", S: "dim"})
		}
	}
	model := strings.TrimSpace(ctx.Footer.Model)
	if model == "" && hasState {
		model = strings.TrimSpace(st.Model)
	}
	if model != "" {
		spans = append(spans, ui.Span{T: model, S: "accent"})
	}
	if hasState && strings.TrimSpace(st.Mode) != "" {
		addSep()
		spans = append(spans, ui.Span{
			T: codewhaleModeBadgeText(st.Mode, st.ModeLabel),
			S: codewhaleModeSpanStyle(st.Mode),
		})
	}
	if hasState && strings.TrimSpace(st.FleetRole) != "" {
		addSep()
		spans = append(spans, ui.Span{T: "fleet:" + st.FleetRole, S: "muted"})
	}
	if ctx.Duration > 0 {
		addSep()
		spans = append(spans, ui.Span{T: formatCodeWhaleDuration(ctx.Duration), S: "dim"})
	}
	if !ctx.Footer.ContextUsage.Unknown && ctx.Footer.ContextUsage.ContextWindow > 0 {
		left := math.Max(0, 100-ctx.Footer.ContextUsage.Percent)
		addSep()
		spans = append(spans, ui.Span{T: fmt.Sprintf("%.0f%% context left", left), S: "dim"})
	}
	if len(spans) == 0 {
		return nil, false
	}
	return ui.Text{
		Common: ui.Common{Key: "receipt", Role: "codewhale.turn.receipt"},
		Spans:  spans,
	}, true
}

// codewhaleFormCardBuild draws an approval / single-choice question card with
// numbered choices (1..N) and Esc cancel when the form has a single select or
// radio field. Multi-field or free-text forms fall back to pig-tern's built-in
// form card.
func codewhaleFormCardBuild(ctx ternfe.FormCardContext) (tern.WireNode, bool) {
	choiceField, desc, ok := findCodeWhaleChoiceField(ctx.Card)
	if !ok {
		return tern.WireNode{}, false
	}
	title := strings.TrimSpace(ctx.Card.Title)
	if title == "" {
		title = "Approval"
	}
	children := make([]tern.WireNode, 0, len(choiceField.Options)+2)
	if desc != "" {
		children = append(children, tern.WireNode{
			ID: ctx.ID + ".desc",
			K:  tern.KindText,
			P:  map[string]any{"spans": []any{map[string]any{"t": desc, "s": "muted"}}},
		})
	}
	for i, opt := range choiceField.Options {
		num := i + 1
		label := fmt.Sprintf("%d. %s", num, opt.Label)
		tone := ""
		lower := strings.ToLower(opt.Label)
		switch {
		case strings.HasPrefix(lower, "no") || strings.Contains(lower, "deny") || strings.Contains(lower, "reject") || strings.Contains(lower, "cancel"):
			tone = string(ui.ToneError)
		case num == 1 || strings.Contains(lower, "allow") || strings.Contains(lower, "approve"):
			tone = string(ui.ToneAccent)
		}
		p := map[string]any{
			"role":    "codewhale.approval.choice",
			"text":    label,
			"actions": map[string]any{"click": fmt.Sprintf("codewhale.pick.%d", i)},
			"keys":    []any{strconv.Itoa(num)},
		}
		if tone != "" {
			p["tone"] = tone
		}
		if opt.Description != "" {
			p["title"] = opt.Description
		}
		children = append(children, tern.WireNode{
			ID: fmt.Sprintf("%s.choice.%d", ctx.ID, i),
			K:  tern.KindButton,
			P:  p,
		})
	}
	children = append(children, tern.WireNode{
		ID: ctx.ID + ".cancel",
		K:  tern.KindButton,
		P: map[string]any{
			"role":    "codewhale.approval.cancel",
			"text":    "Esc · Cancel",
			"variant": string(ui.ButtonQuiet),
			"actions": map[string]any{"click": "form.cancel"},
			"keys":    []any{"escape"},
		},
	})
	return tern.WireNode{
		ID: ctx.ID,
		K:  tern.KindCard,
		P: map[string]any{
			"role": "codewhale.approval",
			"head": title,
			"tone": string(ui.ToneWarning),
		},
		C: children,
	}, true
}

func codewhaleFormCardAction(ctx ternfe.FormCardContext, ev *tern.Action) {
	if ev == nil || !strings.HasPrefix(ev.Act, "codewhale.pick.") {
		return
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(ev.Act, "codewhale.pick."))
	if err != nil || idx < 0 {
		return
	}
	choiceField, _, ok := findCodeWhaleChoiceField(ctx.Card)
	if !ok || idx >= len(choiceField.Options) {
		return
	}
	values := make(map[string]any, len(ctx.Values)+1)
	for k, v := range ctx.Values {
		values[k] = v
	}
	values[choiceField.ID] = choiceField.Options[idx].Value
	ctx.Submit(true, values, ctx.Notes)
}

func findCodeWhaleChoiceField(card fe.FormCard) (fe.FormField, string, bool) {
	var fields []fe.FormField
	var desc string
	for _, sec := range card.Sections {
		if desc == "" && strings.TrimSpace(sec.Description) != "" {
			desc = strings.TrimSpace(sec.Description)
		}
		fields = append(fields, sec.Fields...)
	}
	if len(fields) != 1 {
		return fe.FormField{}, "", false
	}
	f := fields[0]
	if (f.Kind != "select" && f.Kind != "radio") || len(f.Options) == 0 {
		return fe.FormField{}, "", false
	}
	if desc == "" {
		desc = strings.TrimSpace(f.Description)
	}
	return f, desc, true
}

// codewhaleToastMapper renders informational compaction notices as a native
// KindRule divider. Warnings and errors stay toasts so their severity is preserved.
func codewhaleToastMapper(id string, toast fe.Toast) (tern.WireNode, bool) {
	if toast.Level == fe.ToastWarning || toast.Level == fe.ToastError {
		return tern.WireNode{}, false
	}
	text := strings.TrimSpace(tui.StripTerminalSequences(toast.Text))
	if text == "" && len(toast.Lines) > 0 {
		text = strings.TrimSpace(tui.StripTerminalSequences(strings.Join(toast.Lines, " ")))
	}
	if strings.Contains(strings.ToLower(text), "compact") {
		return tern.WireNode{
			ID: id,
			K:  tern.KindRule,
			P: map[string]any{
				"role":  "codewhale.compaction",
				"label": text,
			},
		}, true
	}
	return tern.WireNode{}, false
}

// codewhaleAssistantTurnFooter appends a concise per-turn footer (model · fleet ·
// duration) to settled assistant turns in RegionMain.
func codewhaleAssistantTurnFooter(ctx ternfe.AssistantTurnContext, uiState *codewhaleNativeUIState) (tern.WireNode, bool) {
	if ctx.Turn.Streaming {
		return tern.WireNode{}, false
	}
	st, hasState := parseCodeWhaleStateFromFooter(ctx.Footer)
	if !hasState && uiState != nil {
		st, hasState = uiState.cachedState()
	}
	model := strings.TrimSpace(ctx.Footer.Model)
	if model == "" && hasState {
		model = strings.TrimSpace(st.Model)
	}
	var spans []any
	addSep := func() {
		if len(spans) > 0 {
			spans = append(spans, map[string]any{"t": " · ", "s": "dim"})
		}
	}
	if model != "" {
		spans = append(spans, map[string]any{"t": model, "s": "accent"})
	}
	if hasState && strings.TrimSpace(st.FleetRole) != "" {
		addSep()
		spans = append(spans, map[string]any{"t": "fleet:" + st.FleetRole, "s": "muted"})
	}
	if ctx.Turn.TurnUsage != nil && ctx.Turn.TurnUsage.Duration > 0 {
		addSep()
		spans = append(spans, map[string]any{"t": formatCodeWhaleDuration(ctx.Turn.TurnUsage.Duration), "s": "dim"})
	}
	if len(spans) == 0 {
		return tern.WireNode{}, false
	}
	return tern.WireNode{
		ID: ctx.ID + ".cw.footer",
		K:  tern.KindText,
		P: map[string]any{
			"role":  "codewhale.turn.footer",
			"spans": spans,
		},
	}, true
}

// codewhaleFooterFilter strips the machine-readable "codewhale-state:" JSON
// entry from Footer.ExtensionStatuses before pig-tern renders the bottom status
// strip, caching the decoded CodeWhaleState and substituting concise human-readable
// status badges (posture, fleet role, receipts, snapshots).
func codewhaleFooterFilter(f fe.Footer, uiState *codewhaleNativeUIState) fe.Footer {
	if len(f.ExtensionStatuses) == 0 {
		return f
	}
	cleaned := make([]string, 0, len(f.ExtensionStatuses)+1)
	var parsedState *CodeWhaleState
	for _, raw := range f.ExtensionStatuses {
		plain := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if idx := strings.Index(plain, codewhaleStatePrefix); idx >= 0 {
			payload := strings.TrimSpace(plain[idx+len(codewhaleStatePrefix):])
			var st CodeWhaleState
			if err := json.Unmarshal([]byte(payload), &st); err == nil {
				parsedState = &st
				if uiState != nil {
					uiState.updateState(st)
				}
			}
			continue
		}
		if plain != "" {
			cleaned = append(cleaned, raw)
		}
	}
	if parsedState != nil {
		var parts []string
		if strings.TrimSpace(parsedState.Mode) != "" {
			parts = append(parts, codewhaleModeBadgeText(parsedState.Mode, parsedState.ModeLabel))
		}
		if role := strings.TrimSpace(parsedState.FleetRole); role != "" {
			parts = append(parts, "fleet:"+role)
		}
		parts = append(parts, fmt.Sprintf("receipts:%d", parsedState.ReceiptCount))
		parts = append(parts, fmt.Sprintf("snaps:%d", parsedState.SnapshotCount))
		cleaned = append([]string{strings.Join(parts, " · ")}, cleaned...)
	}
	f.ExtensionStatuses = cleaned
	return f
}

// codewhaleOverlayMapper wraps capturing non-View overlays in a native Tern card
// with real Confirm (Enter) and Close (Escape) buttons backed by OverlayContext.
func codewhaleOverlayMapper(ctx ternfe.OverlayContext) (tern.Element, bool) {
	if ctx.Overlay.NonCapturing || len(ctx.Overlay.Lines) == 0 {
		return nil, false
	}
	var bodyLines []string
	title := codewhaleBrandName
	for _, raw := range ctx.Overlay.Lines {
		clean := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if clean == "" {
			continue
		}
		if title == codewhaleBrandName && len(bodyLines) == 0 {
			title = clean
			continue
		}
		bodyLines = append(bodyLines, clean)
	}
	if len(bodyLines) == 0 && title == codewhaleBrandName {
		return nil, false
	}
	var actions []tern.Element
	if ctx.Confirm != nil {
		confirm := ctx.Confirm
		actions = append(actions, ui.Button{
			Common: ui.Common{
				Key:     "confirm",
				Role:    "codewhale.overlay.confirm",
				Tone:    ui.ToneAccent,
				OnClick: func(*tern.Action) { confirm() },
			},
			Text: "Confirm",
		})
	}
	if ctx.Dismiss != nil {
		dismiss := ctx.Dismiss
		actions = append(actions, ui.Button{
			Common: ui.Common{
				Key:     "dismiss",
				Role:    "codewhale.overlay.dismiss",
				OnClick: func(*tern.Action) { dismiss() },
			},
			Text: "Close",
		})
	}
	var kids []tern.Element
	if len(bodyLines) > 0 {
		kids = append(kids, ui.Text{
			Common: ui.Common{Key: "body"},
			Text:   strings.Join(bodyLines, "\n"),
		})
	}
	if len(actions) > 0 {
		kids = append(kids, ui.Row{
			Common:   ui.Common{Key: "actions"},
			Gap:      ui.GapSM,
			Children: actions,
		})
	}
	return ui.Card{
		Common:   ui.Common{Key: ctx.ID, Role: "codewhale.overlay"},
		Head:     ui.T(title),
		Children: kids,
	}, true
}

// codewhaleDockLinesMapper omits any dock fe.Lines widget that carries raw
// "codewhale-state:" machine markers so they can never leak into a Tern surface.
func codewhaleDockLinesMapper(ctx ternfe.DockLinesContext) ([]tern.Element, bool) {
	for _, raw := range ctx.Lines.Lines {
		plain := tui.StripTerminalSequences(raw)
		if strings.Contains(plain, codewhaleStatePrefix) {
			return nil, true
		}
	}
	return nil, false
}

func codewhaleModeBadgeText(mode, modeLabel string) string {
	label := strings.TrimSpace(modeLabel)
	if label == "" {
		switch mode {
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

func codewhaleModeSpanStyle(mode string) string {
	switch mode {
	case "plan":
		return "accent"
	case "ask":
		return "warning"
	case "full-access":
		return "bad"
	case "auto-review":
		return "accent"
	default:
		return "ok"
	}
}

func codewhaleToolStatusBadges(status fe.ToolStatus) []any {
	switch status {
	case fe.ToolDone:
		return []any{map[string]any{"t": "done", "s": "ok"}}
	case fe.ToolError:
		return []any{map[string]any{"t": "error", "s": "bad"}}
	case fe.ToolCancelled:
		return []any{map[string]any{"t": "cancelled", "s": "warning"}}
	case fe.ToolRunning, fe.ToolPending:
		return []any{map[string]any{"t": "running", "s": "accent"}}
	default:
		return nil
	}
}

func formatCodeWhaleDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	m := int(d / time.Minute)
	s := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", m, s)
}

func codewhaleLangFromPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".go":
		return "go"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx", ".mjs":
		return "javascript"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md":
		return "markdown"
	case ".sh", ".bash", ".zsh":
		return "bash"
	default:
		return ""
	}
}
