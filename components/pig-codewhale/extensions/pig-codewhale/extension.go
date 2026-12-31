package pigcodewhale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Pi-in-Go/PiG/extensions/sdk"
)

const (
	codewhaleVersion = "0.1.0"
	statusPrefix     = "codewhale-state:"
	statusKey        = "codewhale"
	outputCustomType = "codewhale-output"
	gitProbeTimeout  = 3 * time.Second
)

// CodeWhaleState is the JSON snapshot published via
// ctx.SetStatus("codewhale", "codewhale-state:"+json) to the pig-codewhale D91 frontend.
type CodeWhaleState struct {
	Version           string            `json:"version"`
	Mode              PermissionMode    `json:"mode"`
	ModeLabel         string            `json:"modeLabel"`
	FleetRole         string            `json:"fleetRole"`
	FleetRoles        map[string]string `json:"fleetRoles,omitempty"`
	FleetCoordination bool              `json:"fleetCoordination,omitempty"`
	Verbosity         string            `json:"verbosity,omitempty"`
	ChromeDensity     string            `json:"chromeDensity,omitempty"`
	Model             string            `json:"model"`
	Cwd               string            `json:"cwd"`
	GitBranch         string            `json:"gitBranch"`
	GitDirty          bool              `json:"gitDirty"`
	ReceiptCount      int               `json:"receiptCount"`
	SnapshotCount     int               `json:"snapshotCount"`
	LinkedSession     string            `json:"linkedSession,omitempty"`
	SessionRole       *SessionRole      `json:"sessionRole,omitempty"`
	Sessions          []SessionSummary  `json:"sessions,omitempty"`
	Warnings          []string          `json:"warnings,omitempty"`
}

type turnRecord struct {
	Active         bool
	TurnIndex      int
	StartedAt      time.Time
	Mode           PermissionMode
	FleetRole      string
	Model          string
	Coordination   bool
	GitHeadBefore  string
	SnapshotTaken  bool
	SnapshotID     string
	ToolCalls      []ReceiptToolCall
	FilesTouched   []string
	LastUserPrompt string
}

type codewhaleRuntime struct {
	mu sync.RWMutex

	cfg               CodeWhaleConfig
	mode              PermissionMode
	fleetCoordination bool
	cwd               string
	homeDir           string
	model             string
	gitBranch         string
	gitDirty          bool
	receiptCount      int
	snapshotCount     int
	projectTrusted    bool
	lastTurnSnapID    string
	lastTurnTouched   []string
	linked            *LinkedSession
	sessions          []SessionSummary
	turn              turnRecord
	role              *SessionRole
	roleLocked        bool
	restorePoint      *SnapshotManifest

	gitProbeRunning bool
	gitProbePending bool
	shutdown        bool
	probeCancel     context.CancelFunc
	probeWg         sync.WaitGroup
}

func newCodeWhaleRuntime() *codewhaleRuntime {
	return &codewhaleRuntime{
		cfg: CodeWhaleConfig{
			DefaultMode: ModeAcceptEdits,
			ActiveRole:  "coder",
			Roles:       DefaultFleetRoles(),
		},
		mode: ModeAcceptEdits,
	}
}

// Extension constructs the pig-codewhale PiG extension.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-codewhale")
	rt := newCodeWhaleRuntime()

	rt.registerLifecycle(ext)
	rt.registerCommands(ext)

	return ext
}

func (s *codewhaleRuntime) registerLifecycle(ext *sdk.Extension) {
	ext.OnEvent(sdk.EventSessionStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := ctx.Cwd()
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		home, _ := os.UserHomeDir()
		trusted := isProjectExplicitlyTrusted(ctx)
		cfg := LoadCodeWhaleConfig(cwd, home, trusted)

		var startupIgnored []string
		startupIgnored = append(startupIgnored, cfg.IgnoredFiles...)
		if untrackedSnaps := UntrackedProjectSnapshots(cwd); len(untrackedSnaps) > 0 {
			for _, name := range untrackedSnaps {
				startupIgnored = append(startupIgnored, ".codewhale/snapshots/"+name)
			}
		}
		var startupWarn string
		if len(startupIgnored) > 0 {
			startupWarn = fmt.Sprintf(
				"Project files skipped (%s): project is not trusted (run /trust then restart to allow project config; project-local snapshots are never applied).",
				strings.Join(startupIgnored, ", "),
			)
			cfg.Warnings = append(cfg.Warnings, startupWarn)
		}

		model := strings.TrimSpace(ctx.Model())
		if model == "" && cfg.DefaultModel != "" {
			model = cfg.DefaultModel
		}
		if cfg.DefaultModel != "" {
			if ok, err := ctx.SetModelNamed(cfg.DefaultModel); err == nil && ok {
				model = cfg.DefaultModel
			}
		}

		receipts, _ := LoadReceipts(cwd)
		snaps, _ := ListSnapshotsInStore(cwd, ResolvePigAgentDir(home))
		var sessionRole *SessionRole
		if sf := sessionFileFromContext(ctx); sf != "" {
			if loaded, err := LoadSessionRole(sf); err == nil && loaded != nil {
				sessionRole = loaded
			}
		}

		s.mu.Lock()
		s.cfg = cfg
		s.mode = cfg.DefaultMode
		s.cwd = cwd
		s.homeDir = home
		s.projectTrusted = trusted
		s.model = model
		s.receiptCount = len(receipts)
		s.snapshotCount = len(snaps)
		s.role = sessionRole
		s.roleLocked = len(receipts) > 0
		s.restorePoint = nil
		s.shutdown = false
		s.mu.Unlock()

		if startupWarn != "" && ctx.HasUI() {
			ctx.Notify(startupWarn, "warning")
		}

		s.refreshSessions(ctx)
		s.publishState(ctx)
		s.triggerGitProbe(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, data map[string]any) (any, error) {
		opts, ok := data["systemPromptOptions"].(map[string]any)
		if !ok || opts == nil {
			return nil, nil
		}
		sections, ok := opts["sections"].(*sdk.SystemPromptSections)
		if !ok || sections == nil {
			return nil, nil
		}
		sections.Set("codewhale", s.buildPromptSection())
		return nil, nil
	})

	ext.OnEvent(sdk.EventTurnStart, func(ctx sdk.Context, data map[string]any) (any, error) {
		cwd := s.currentCwd(ctx)
		head := probeGitHead(context.Background(), cwd)

		s.mu.Lock()
		nextIdx := s.receiptCount + 1
		if hostModel := strings.TrimSpace(ctx.Model()); hostModel != "" {
			s.model = hostModel
		}
		// A session role is fixed after its first message.
		s.roleLocked = true
		s.restorePoint = nil
		s.turn = turnRecord{
			Active:        true,
			TurnIndex:     nextIdx,
			StartedAt:     time.Now().UTC(),
			Mode:          s.mode,
			FleetRole:     s.cfg.ActiveRole,
			Model:         s.model,
			Coordination:  s.fleetCoordination,
			GitHeadBefore: head,
		}
		linked := s.linked
		s.mu.Unlock()

		// If linked to a CodeWhale session and user prompt is available, append it.
		if linked != nil {
			if prompt, _ := data["prompt"].(string); strings.TrimSpace(prompt) != "" {
				_ = AppendCodeWhaleTurn(linked.CodeWhalePath, "user", prompt)
			}
		}
		s.publishState(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventToolCall, func(ctx sdk.Context, data map[string]any) (any, error) {
		toolName := stringParam(data, "toolName")
		if toolName == "" {
			toolName = stringParam(data, "name")
		}
		input, _ := data["input"].(map[string]any)
		if input == nil {
			input, _ = data["args"].(map[string]any)
		}

		s.mu.RLock()
		mode := s.mode
		cwd := s.cwd
		decisionModel := s.cfg.AutoReviewDecision.Model
		s.mu.RUnlock()
		if cwd == "" {
			cwd = ctx.Cwd()
		}

		hints := extractToolCallHints(data)
		verdict := EvaluateToolCallWithHints(mode, toolName, input, hints)
		summary := summarizeToolInput(toolName, input)
		touched := ExtractTouchedPaths(toolName, input)
		review := extractReceiptReview(data, mode, decisionModel)

		switch verdict.Decision {
		case DecisionDeny:
			s.recordToolCall(ReceiptToolCall{
				Name:      toolName,
				Summary:   summary,
				Decision:  string(verdict.Decision),
				ReviewTag: verdict.ReviewTag,
				Blocked:   true,
			}, nil)
			return map[string]any{
				"block":  true,
				"reason": verdict.Reason,
			}, nil

		case DecisionPrompt:
			if ctx.HasUI() {
				msg := fmt.Sprintf("Allow %s (%s) under %s mode?", toolName, summary, ModeLabel(mode))
				if summary == "" {
					msg = fmt.Sprintf("Allow %s under %s mode?", toolName, ModeLabel(mode))
				}
				approved, err := ctx.Confirm("CodeWhale Permission", msg)
				okBool, _ := approved.(bool)
				if err != nil || !okBool {
					s.recordToolCall(ReceiptToolCall{
						Name:     toolName,
						Summary:  summary,
						Decision: "denied",
						Blocked:  true,
					}, nil)
					return map[string]any{
						"block":  true,
						"reason": fmt.Sprintf("Denied %q by user under %s mode", toolName, ModeLabel(mode)),
					}, nil
				}
			} else {
				// Non-interactive headless mode: fail closed in Ask/Accept-Edits for prompted tools.
				s.recordToolCall(ReceiptToolCall{
					Name:     toolName,
					Summary:  summary,
					Decision: "denied",
					Blocked:  true,
				}, nil)
				return map[string]any{
					"block":  true,
					"reason": verdict.Reason + " (non-interactive session; switch to /mode full-access or /mode auto-review)",
				}, nil
			}
		}

		// Before each mutating tool call, reuse an unchanged restore point or
		// take a fresh snapshot when the workspace changed externally.
		if verdict.Mutating && cwd != "" {
			s.ensurePreTurnSnapshot(cwd)
		}

		tc := ReceiptToolCall{
			Name:      toolName,
			Summary:   summary,
			Decision:  string(verdict.Decision),
			ReviewTag: verdict.ReviewTag,
			Blocked:   false,
		}
		if review != nil {
			tc.ApplyReviewEvidence(*review)
		}
		s.recordToolCall(tc, touched)

		return nil, nil
	})

	ext.OnEvent(sdk.EventTurnEnd, func(ctx sdk.Context, data map[string]any) (any, error) {
		cwd := s.currentCwd(ctx)
		headAfter := probeGitHead(context.Background(), cwd)

		s.mu.Lock()
		tr := s.turn
		s.turn = turnRecord{}
		if tr.SnapshotTaken && tr.SnapshotID != "" {
			s.lastTurnSnapID = tr.SnapshotID
			s.lastTurnTouched = slices.Clone(tr.FilesTouched)
		}
		linked := s.linked
		s.mu.Unlock()
		if tr.Active && cwd != "" {
			rec := TurnReceipt{
				TurnIndex: tr.TurnIndex,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
				Mode:      tr.Mode,
				FleetRole: tr.FleetRole,
				Model:     tr.Model,
				ResolvedRoute: &ReceiptResolvedRoute{
					Role:         tr.FleetRole,
					Model:        tr.Model,
					Coordination: tr.Coordination,
				},
				ToolCalls:     tr.ToolCalls,
				FilesTouched:  tr.FilesTouched,
				GitHeadBefore: tr.GitHeadBefore,
				GitHeadAfter:  headAfter,
			}
			if _, err := AppendReceipt(cwd, rec); err == nil {
				s.mu.Lock()
				s.receiptCount++
				s.mu.Unlock()
			}
		}

		if linked != nil {
			if txt := extractAssistantTextFromTurnEnd(data); txt != "" {
				_ = AppendCodeWhaleTurn(linked.CodeWhalePath, "assistant", txt)
			}
		}

		s.triggerGitProbe(ctx)
		s.publishState(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventContext, func(_ sdk.Context, data map[string]any) (any, error) {
		rawMsgs, ok := data["messages"].([]any)
		if !ok || len(rawMsgs) == 0 {
			return nil, nil
		}
		filtered := make([]any, 0, len(rawMsgs))
		changed := false
		for _, item := range rawMsgs {
			if m, ok := item.(map[string]any); ok {
				if ct, _ := m["customType"].(string); ct == outputCustomType {
					changed = true
					continue
				}
			}
			filtered = append(filtered, item)
		}
		if !changed {
			return nil, nil
		}
		return map[string]any{"messages": filtered}, nil
	})

	ext.OnEvent(sdk.EventSessionShutdown, func(_ sdk.Context, _ map[string]any) (any, error) {
		s.stopProbes()
		return nil, nil
	})
}

func (s *codewhaleRuntime) registerCommands(ext *sdk.Extension) {
	ext.RegisterCommand("mode", sdk.CommandOptions{
		Description: "Get, cycle, or set 5-mode permission posture (ask|accept-edits|plan|auto-review|full-access)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "cycle", Label: "cycle", Description: "Cycle to next permission posture"},
				{Value: "ask", Label: "ask", Description: "Prompt before every write and command"},
				{Value: "accept-edits", Label: "accept-edits", Description: "Allow file edits, prompt before shell"},
				{Value: "plan", Label: "plan", Description: "Read-only planning mode"},
				{Value: "auto-review", Label: "auto-review", Description: "Auto-approve routine calls, block high-risk"},
				{Value: "full-access", Label: "full-access", Description: "Unrestricted execution"},
			}), nil
		},
		Handler: func(ctx sdk.Context, args string) error {
			return s.cmdMode(ctx, args)
		},
	})

	ext.RegisterCommand("fleet", sdk.CommandOptions{
		Description: "Coordinate multi-model fleet mode or manage roles (<task> | on | off | status | use <role> | set <role> <model> | help)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Label: "on", Description: "Enter Fleet coordination mode"},
				{Value: "off", Label: "off", Description: "Exit Fleet coordination mode"},
				{Value: "status", Label: "status", Description: "Show fleet roles and active routing"},
				{Value: "use planner", Label: "use planner", Description: "Route turns to planner model"},
				{Value: "use coder", Label: "use coder", Description: "Route turns to coder model"},
				{Value: "use reviewer", Label: "use reviewer", Description: "Route turns to reviewer model"},
				{Value: "use fast", Label: "use fast", Description: "Route turns to fast model"},
				{Value: "set ", Label: "set <role> <model>", Description: "Assign model to a fleet role"},
				{Value: "help", Label: "help", Description: "Show Fleet coordination usage"},
			}), nil
		},
		Handler: func(ctx sdk.Context, args string) error {
			return s.cmdFleet(ctx, args)
		},
	})

	ext.RegisterCommand("receipts", sdk.CommandOptions{
		Description: "Inspect or verify SHA-256 tamper-evident turn receipts (verify | last | clear)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "verify", Label: "verify", Description: "Verify SHA-256 chain integrity"},
				{Value: "last", Label: "last", Description: "Show most recent turn receipt"},
				{Value: "clear", Label: "clear", Description: "Clear receipts ledger"},
			}), nil
		},
		Handler: func(ctx sdk.Context, args string) error {
			return s.cmdReceipts(ctx, args)
		},
	})

	ext.Command("snapshot", "Create or list workspace snapshots ([label] | list)", func(ctx sdk.Context, args string) error {
		return s.cmdSnapshot(ctx, args)
	})

	ext.Command("undo", "Restore the workspace to the latest pre-turn snapshot", func(ctx sdk.Context, _ string) error {
		return s.cmdRestore(ctx, "last")
	})

	ext.Command("restore", "Restore the workspace to a named snapshot (/restore <id>)", func(ctx sdk.Context, args string) error {
		return s.cmdRestore(ctx, args)
	})

	ext.Command("sessions", "List discovered CodeWhale and PiG sessions", func(ctx sdk.Context, _ string) error {
		return s.cmdSessions(ctx)
	})

	ext.Command("takeover", "Take over a CodeWhale session with append-only write-back (/takeover <id|unlink>)", func(ctx sdk.Context, args string) error {
		return s.cmdTakeover(ctx, args)
	})

	ext.Command("role", "Show or set the conversation role (/role [<id>])", func(ctx sdk.Context, args string) error {
		return s.cmdRole(ctx, args)
	})

	ext.Command("status", "Show CodeWhale posture, fleet, receipts, snapshots, and session status", func(ctx sdk.Context, _ string) error {
		return s.cmdStatus(ctx)
	})

	ext.Command("help", "Show PiG-CodeWhale command reference", func(ctx sdk.Context, _ string) error {
		return s.cmdHelp(ctx)
	})
}

// ── Command Handlers ─────────────────────────────────────────────────────────

func (s *codewhaleRuntime) cmdMode(ctx sdk.Context, args string) error {
	arg := strings.TrimSpace(args)
	if arg == "" {
		s.mu.RLock()
		cur := s.mode
		s.mu.RUnlock()
		return sendCommandOutput(ctx, fmt.Sprintf(
			"Permission posture: %s (%s)\nModes: ask | accept-edits | plan | auto-review | full-access\nTip: press Shift+Tab to cycle modes.",
			ModeBadge(cur), cur,
		))
	}

	var next PermissionMode
	if strings.EqualFold(arg, "cycle") || strings.EqualFold(arg, "next") {
		s.mu.RLock()
		cur := s.mode
		s.mu.RUnlock()
		next = CycleMode(cur)
	} else {
		parsed, ok := ParseMode(arg)
		if !ok {
			return sendCommandOutput(ctx, fmt.Sprintf("Unknown mode %q. Valid modes: ask, accept-edits, plan, auto-review, full-access", arg))
		}
		next = parsed
	}

	s.mu.Lock()
	s.mode = next
	s.mu.Unlock()
	s.publishState(ctx)

	return sendCommandOutput(ctx, fmt.Sprintf("Permissions changed to %s (%s)", ModeBadge(next), next))
}

func (s *codewhaleRuntime) applyFleetCommand(args string) (reply string, coordTask string, stateChanged bool) {
	trimmed := strings.TrimSpace(args)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 || strings.EqualFold(fields[0], "status") {
		s.mu.RLock()
		active := s.cfg.ActiveRole
		roles := maps.Clone(s.cfg.Roles)
		sources := slices.Clone(s.cfg.ConfigSources)
		coord := s.fleetCoordination
		s.mu.RUnlock()
		out := FormatFleetStatus(active, roles, sources)
		if coord {
			out += "\nCoordination mode: ON (use /fleet off to exit)"
		} else {
			out += "\nCoordination mode: OFF (use /fleet on or /fleet <task>)"
		}
		return out, "", false
	}

	sub := strings.ToLower(fields[0])
	switch sub {
	case "on":
		if len(fields) == 1 {
			s.mu.Lock()
			s.fleetCoordination = true
			role := s.cfg.ActiveRole
			s.mu.Unlock()
			return fmt.Sprintf("Fleet coordination mode ON (active role: %s). Use /fleet off to exit.", role), "", true
		}
	case "off":
		if len(fields) == 1 {
			s.mu.Lock()
			s.fleetCoordination = false
			s.mu.Unlock()
			return "Fleet coordination mode OFF.", "", true
		}
	case "help", "?":
		if len(fields) == 1 {
			return "Usage: /fleet [<task>|on|off|status|use <role>|set <role> <model>|help]", "", false
		}
	}

	// Treat any other non-verb phrase as /fleet <task> coordination request.
	s.mu.Lock()
	s.fleetCoordination = true
	role := s.cfg.ActiveRole
	s.mu.Unlock()
	return fmt.Sprintf("Fleet coordination mode ON (role: %s) — starting task: %s", role, trimmed), trimmed, true
}

func (s *codewhaleRuntime) cmdFleet(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		reply, _, _ := s.applyFleetCommand("")
		return sendCommandOutput(ctx, reply)
	}

	sub := strings.ToLower(fields[0])
	switch sub {
	case "status":
		if len(fields) == 1 {
			reply, _, _ := s.applyFleetCommand("status")
			return sendCommandOutput(ctx, reply)
		}
	case "on", "off", "help", "?":
		if len(fields) == 1 {
			reply, _, changed := s.applyFleetCommand(trimmed)
			if changed {
				s.publishState(ctx)
			}
			return sendCommandOutput(ctx, reply)
		}
	case "use":
		if len(fields) < 2 {
			return sendCommandOutput(ctx, "Usage: /fleet use <planner|coder|reviewer|fast>")
		}
		role := normalizeFleetRole(fields[1])
		s.mu.Lock()
		model, ok := s.cfg.Roles[role]
		if !ok {
			s.mu.Unlock()
			return sendCommandOutput(ctx, fmt.Sprintf("Unknown fleet role %q. Run /fleet status to see available roles.", fields[1]))
		}
		s.cfg.ActiveRole = role
		s.model = model
		cwd := s.cwd
		rolesCopy := maps.Clone(s.cfg.Roles)
		s.mu.Unlock()

		appliedMsg := ""
		if ok, err := ctx.SetModelNamed(model); err != nil {
			appliedMsg = fmt.Sprintf(" (host model switch note: %v)", err)
		} else if !ok {
			appliedMsg = " (routing recorded; host model unchanged)"
		}
		if cwd != "" {
			_ = SaveWorkspaceFleet(cwd, role, rolesCopy)
		}
		s.publishState(ctx)
		return sendCommandOutput(ctx, fmt.Sprintf("Fleet active role -> %s (%s)%s", role, model, appliedMsg))

	case "set":
		if len(fields) < 3 {
			return sendCommandOutput(ctx, "Usage: /fleet set <role> <model>")
		}
		role := normalizeDeclaredFleetRole(fields[1])
		model := strings.TrimSpace(fields[2])
		if role == "" || model == "" {
			return sendCommandOutput(ctx, "Usage: /fleet set <role> <model> (role must be alphanumeric, '-', or '_')")
		}
		s.mu.Lock()
		if s.cfg.Roles == nil {
			s.cfg.Roles = DefaultFleetRoles()
		}
		s.cfg.Roles[role] = model
		active := s.cfg.ActiveRole
		if active == role {
			s.model = model
		}
		cwd := s.cwd
		rolesCopy := maps.Clone(s.cfg.Roles)
		s.mu.Unlock()

		if cwd != "" {
			if err := SaveWorkspaceFleet(cwd, active, rolesCopy); err != nil {
				return sendCommandOutput(ctx, fmt.Sprintf("Updated role %s -> %s in memory, but failed to save .codewhale/fleets.json: %v", role, model, err))
			}
		}
		s.publishState(ctx)
		return sendCommandOutput(ctx, fmt.Sprintf("Fleet role %s set to %s (saved to .codewhale/fleets.json)", role, model))
	}

	reply, task, changed := s.applyFleetCommand(trimmed)
	if changed {
		s.publishState(ctx)
	}
	if task != "" {
		_ = ctx.SendMessage(outputCustomType, reply, true, sdk.SendMessageOptions{TriggerTurn: sdk.Bool(true)})
		return nil
	}
	return sendCommandOutput(ctx, reply)
}

func (s *codewhaleRuntime) cmdReceipts(ctx sdk.Context, args string) error {
	cwd := s.currentCwd(ctx)
	arg := strings.ToLower(strings.TrimSpace(args))

	switch arg {
	case "verify":
		res, err := VerifyReceipts(cwd)
		if err != nil {
			return sendCommandOutput(ctx, fmt.Sprintf("Receipt verification error: %v", err))
		}
		if res.Count == 0 && res.Valid {
			return sendCommandOutput(ctx, "Receipts ledger is empty (0 receipts, valid).")
		}
		if res.Valid {
			return sendCommandOutput(ctx, fmt.Sprintf("Receipts verified OK: %d turn receipts, SHA-256 hash chain intact.", res.Count))
		}
		return sendCommandOutput(ctx, fmt.Sprintf("Receipts verification FAILED at #%d: %s", res.BrokenIndex, res.Reason))

	case "clear":
		if err := ClearReceipts(cwd); err != nil {
			return sendCommandOutput(ctx, fmt.Sprintf("Failed to clear receipts: %v", err))
		}
		s.mu.Lock()
		s.receiptCount = 0
		s.mu.Unlock()
		s.publishState(ctx)
		return sendCommandOutput(ctx, "Cleared .codewhale/receipts.jsonl.")

	case "last":
		receipts, err := LoadReceipts(cwd)
		if err != nil {
			return sendCommandOutput(ctx, fmt.Sprintf("Failed to load receipts: %v", err))
		}
		if len(receipts) == 0 {
			return sendCommandOutput(ctx, "No turn receipts recorded yet.")
		}
		return sendCommandOutput(ctx, FormatReceiptSummary(receipts[len(receipts)-1]))

	default:
		receipts, err := LoadReceipts(cwd)
		if err != nil {
			return sendCommandOutput(ctx, fmt.Sprintf("Failed to load receipts: %v", err))
		}
		if len(receipts) == 0 {
			return sendCommandOutput(ctx, "No turn receipts recorded yet. Receipts are written to .codewhale/receipts.jsonl after each turn.")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Turn Receipts (%d total, showing up to last 5):\n", len(receipts))
		start := len(receipts) - 5
		if start < 0 {
			start = 0
		}
		for _, r := range receipts[start:] {
			b.WriteString(FormatReceiptSummary(r))
			b.WriteByte('\n')
		}
		return sendCommandOutput(ctx, strings.TrimRight(b.String(), "\n"))
	}
}

func (s *codewhaleRuntime) cmdSnapshot(ctx sdk.Context, args string) error {
	cwd := s.currentCwd(ctx)
	agentDir := ResolvePigAgentDir(s.currentHomeDir())
	arg := strings.TrimSpace(args)

	if strings.EqualFold(arg, "list") {
		snaps, err := ListSnapshotsInStore(cwd, agentDir)
		if err != nil {
			return sendCommandOutput(ctx, fmt.Sprintf("Failed to list snapshots: %v", err))
		}
		if len(snaps) == 0 {
			return sendCommandOutput(ctx, "No workspace snapshots yet. Run /snapshot [label] to create one.")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Workspace Snapshots (%d):\n", len(snaps))
		for _, sn := range snaps {
			fmt.Fprintf(&b, "  %s · %s · %d files · %s\n", sn.ID, sn.Label, len(sn.Files), sn.CreatedAt)
		}
		return sendCommandOutput(ctx, strings.TrimRight(b.String(), "\n"))
	}

	head := probeGitHead(context.Background(), cwd)
	m, err := CreateSnapshotInStore(cwd, agentDir, arg, head)
	if err != nil {
		return sendCommandOutput(ctx, fmt.Sprintf("Failed to create snapshot: %v", err))
	}
	snaps, _ := ListSnapshotsInStore(cwd, agentDir)
	s.mu.Lock()
	s.snapshotCount = len(snaps)
	s.mu.Unlock()
	s.publishState(ctx)

	return sendCommandOutput(ctx, fmt.Sprintf("Snapshot created: %s (%s, %d files)", m.ID, m.Label, len(m.Files)))
}

func (s *codewhaleRuntime) cmdRestore(ctx sdk.Context, args string) error {
	cwd := s.currentCwd(ctx)
	agentDir := ResolvePigAgentDir(s.currentHomeDir())
	id := strings.TrimSpace(args)

	var createdAfter []string
	s.mu.RLock()
	if s.lastTurnSnapID != "" && (id == "" || id == "last" || id == "latest" || id == s.lastTurnSnapID || strings.HasPrefix(s.lastTurnSnapID, id)) {
		createdAfter = slices.Clone(s.lastTurnTouched)
	}
	lastTurnSnapID := s.lastTurnSnapID
	s.mu.RUnlock()

	if id == "" || id == "last" || id == "latest" {
		snaps, _ := ListSnapshotsInStore(cwd, agentDir)
		if lastTurnSnapID == "" {
			if len(snaps) == 0 {
				return sendCommandOutput(ctx, "Nothing to undo: no recorded file edits yet. The next mutating tool call records a restore point automatically.")
			}
			return sendCommandOutput(ctx, "Nothing to undo: no recorded file edits for this turn. Use /restore <id> to restore a workspace snapshot, or continue with a mutating tool call.")
		}
	}

	m, restored, removed, err := RestoreSnapshotFromStore(cwd, agentDir, id, createdAfter...)
	if err != nil {
		return sendCommandOutput(ctx, fmt.Sprintf("Restore failed: %v", err))
	}
	s.triggerGitProbe(ctx)
	s.publishState(ctx)
	return sendCommandOutput(ctx, fmt.Sprintf("Restored snapshot %s (%s): %d files restored, %d newer files removed.", m.ID, m.Label, restored, removed))
}
func (s *codewhaleRuntime) cmdSessions(ctx sdk.Context) error {
	s.refreshSessions(ctx)
	s.mu.RLock()
	sessions := slices.Clone(s.sessions)
	linked := s.linked
	s.mu.RUnlock()

	if len(sessions) == 0 {
		return sendCommandOutput(ctx, "No CodeWhale or PiG sessions discovered yet.")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Discovered Sessions (%d):\n", len(sessions))
	for _, sess := range sessions {
		activeMark := "  "
		if sess.Active {
			activeMark = "* "
		}
		fmt.Fprintf(&b, "%s[%s] %s — %s (%d msgs)\n", activeMark, sess.Source, sess.ID, sess.Title, sess.MessageCount)
	}
	if linked != nil {
		fmt.Fprintf(&b, "Write-back active: %s -> %s", linked.CodeWhaleID, linked.CodeWhalePath)
	}
	return sendCommandOutput(ctx, strings.TrimRight(b.String(), "\n"))
}

func (s *codewhaleRuntime) cmdTakeover(ctx sdk.Context, args string) error {
	arg := strings.TrimSpace(args)
	if strings.EqualFold(arg, "unlink") || strings.EqualFold(arg, "off") {
		s.mu.Lock()
		s.linked = nil
		s.mu.Unlock()
		s.refreshSessions(ctx)
		s.publishState(ctx)
		return sendCommandOutput(ctx, "Unlinked CodeWhale bidirectional write-back.")
	}

	s.refreshSessions(ctx)
	s.mu.RLock()
	sessions := slices.Clone(s.sessions)
	s.mu.RUnlock()

	if arg == "" {
		return s.cmdSessions(ctx)
	}

	target, err := FindSessionByID(sessions, arg)
	if err != nil {
		return sendCommandOutput(ctx, fmt.Sprintf("Takeover failed: %v", err))
	}

	if target.Source == "codewhale" || target.Source == "linked" {
		msgs, _ := ReadCodeWhaleTranscript(target.CodeWhalePath)
		s.mu.Lock()
		s.linked = &LinkedSession{
			CodeWhaleID:   target.ID,
			CodeWhalePath: target.CodeWhalePath,
			PigPath:       sessionFileFromContext(ctx),
		}
		s.mu.Unlock()
		s.refreshSessions(ctx)
		s.publishState(ctx)
		return sendCommandOutput(ctx, fmt.Sprintf(
			"Took over CodeWhale session %s (%d messages loaded; append-only write-back active to %s).",
			target.ID, len(msgs), target.CodeWhalePath,
		))
	}

	return sendCommandOutput(ctx, fmt.Sprintf("Selected PiG session %s (%s).", target.ID, target.Path))
}

// applyRoleCommand reports or installs the conversation-scoped role. A role is
// resolved before the first message and fixed afterwards; it is guidance only
// and never changes permissions.
func (s *codewhaleRuntime) applyRoleCommand(args, sessionPath string) (string, error) {
	arg := strings.TrimSpace(args)
	s.mu.RLock()
	role := s.role
	locked := s.roleLocked
	s.mu.RUnlock()

	if arg == "" {
		if role == nil {
			return "No session role set. Use /role <id> to choose one before the first message.", nil
		}
		source := role.sourceLabel()
		if strings.TrimSpace(role.SourcePath) != "" {
			source = role.SourcePath
		}
		return fmt.Sprintf("Session role: %s (%s) · %s", role.Name(), role.ID, source), nil
	}

	if locked {
		return "", fmt.Errorf("session role is fixed after the first message; start a new conversation with /new --role %s", arg)
	}
	s.mu.RLock()
	cwd := s.cwd
	home := s.homeDir
	linked := s.linked
	s.mu.RUnlock()
	resolved, err := ResolveSessionRole(cwd, home, arg)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.role = &resolved
	s.mu.Unlock()
	if strings.TrimSpace(sessionPath) != "" {
		if err := SaveSessionRole(sessionPath, &resolved); err != nil {
			return fmt.Sprintf("Session role set to %s (%s) in memory, but failed to save it with the session: %v", resolved.Name(), resolved.ID, err), nil
		}
	}
	if linked != nil && linked.CodeWhalePath != "" && linked.CodeWhalePath != sessionPath {
		_ = SaveSessionRole(linked.CodeWhalePath, &resolved)
	}
	source := resolved.sourceLabel()
	if strings.TrimSpace(resolved.SourcePath) != "" {
		source = resolved.SourcePath
	}
	return fmt.Sprintf("Session role set to %s (%s) · %s", resolved.Name(), resolved.ID, source), nil
}

func (s *codewhaleRuntime) cmdRole(ctx sdk.Context, args string) error {
	msg, err := s.applyRoleCommand(args, sessionFileFromContext(ctx))
	if err != nil {
		return sendCommandOutput(ctx, err.Error())
	}
	s.publishState(ctx)
	return sendCommandOutput(ctx, msg)
}

func (s *codewhaleRuntime) cmdStatus(ctx sdk.Context) error {
	st := s.snapshotState()
	var b strings.Builder
	fmt.Fprintf(&b, "PiG-CodeWhale v%s\n", st.Version)
	fmt.Fprintf(&b, "  Posture:   %s (%s)\n", ModeBadge(st.Mode), st.Mode)
	fmt.Fprintf(&b, "  Fleet:     %s -> %s\n", st.FleetRole, st.Model)
	fmt.Fprintf(&b, "  Workspace: %s", st.Cwd)
	if st.GitBranch != "" {
		dirty := ""
		if st.GitDirty {
			dirty = "*"
		}
		fmt.Fprintf(&b, " (%s%s)", st.GitBranch, dirty)
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "  Receipts:  %d verified-ledger entries (.codewhale/receipts.jsonl)\n", st.ReceiptCount)
	fmt.Fprintf(&b, "  Snapshots: %d available (agent store)\n", st.SnapshotCount)
	if st.LinkedSession != "" {
		fmt.Fprintf(&b, "  Takeover:  linked to %s (append-only write-back)\n", st.LinkedSession)
	}
	if st.SessionRole != nil {
		fmt.Fprintf(&b, "  Role:      %s (%s)\n", st.SessionRole.Name(), st.SessionRole.ID)
	}
	return sendCommandOutput(ctx, strings.TrimRight(b.String(), "\n"))
}

func (s *codewhaleRuntime) cmdHelp(ctx sdk.Context) error {
	help := strings.Join([]string{
		"PiG-CodeWhale Slash Commands:",
		"  /mode [ask|accept-edits|plan|auto-review|full-access|cycle]  Set or cycle 5-mode permission posture (Shift+Tab)",
		"  /fleet [<task>|on|off|status|use <role>|set <role> <model>|help]  Coordinate Fleet or route roles",
		"  /receipts [verify|last|clear]                                Inspect or verify SHA-256 turn receipts",
		"  /snapshot [label|list]                                       Create or list workspace snapshots",
		"  /undo                                                        Restore latest pre-turn workspace snapshot",
		"  /restore <id>                                                Restore workspace to a specific snapshot",
		"  /sessions                                                    List discovered CodeWhale and PiG sessions",
		"  /takeover <id|unlink>                                        Take over a CodeWhale session with write-back",
		"  /role [<id>]                                                 Show or set the conversation role before the first message",
		"  /status                                                      Show posture, fleet, receipts, and workspace status",
		"  /help                                                        Show this command reference",
	}, "\n")
	return sendCommandOutput(ctx, help)
}

// ── State, Git Probe & Helpers ───────────────────────────────────────────────

func (s *codewhaleRuntime) snapshotState() CodeWhaleState {
	s.mu.RLock()
	defer s.mu.RUnlock()

	linkedID := ""
	if s.linked != nil {
		linkedID = s.linked.CodeWhaleID
	}
	var roleCopy *SessionRole
	if s.role != nil {
		cp := *s.role
		roleCopy = &cp
	}
	return CodeWhaleState{
		Version:           codewhaleVersion,
		Mode:              s.mode,
		ModeLabel:         ModeLabel(s.mode),
		FleetRole:         s.cfg.ActiveRole,
		FleetRoles:        maps.Clone(s.cfg.Roles),
		FleetCoordination: s.fleetCoordination,
		Verbosity:         s.cfg.Verbosity,
		ChromeDensity:     s.cfg.ChromeDensity,
		Model:             s.model,
		Cwd:               s.cwd,
		GitBranch:         s.gitBranch,
		GitDirty:          s.gitDirty,
		ReceiptCount:      s.receiptCount,
		SnapshotCount:     s.snapshotCount,
		LinkedSession:     linkedID,
		SessionRole:       roleCopy,
		Sessions:          slices.Clone(s.sessions),
		Warnings:          slices.Clone(s.cfg.Warnings),
	}
}

func (s *codewhaleRuntime) publishState(ctx sdk.Context) {
	if os.Getenv("PIG_CODEWHALE_STOCK_TUI") == "1" {
		return
	}
	if ctx.Mode() != "tui" {
		return
	}
	raw, err := json.Marshal(s.snapshotState())
	if err != nil {
		return
	}
	ctx.SetStatus(statusKey, statusPrefix+string(raw))
}

func (s *codewhaleRuntime) buildPromptSection() string {
	st := s.snapshotState()
	var b strings.Builder
	fmt.Fprintf(&b, "Active CodeWhale permission posture: %s (%s).\n", ModeBadge(st.Mode), st.Mode)
	if st.Mode == ModePlan {
		b.WriteString("You are in Plan mode (read-only). Do not attempt file edits or shell commands; produce a clear implementation plan.\n")
	}
	if st.FleetRole != "" {
		if _, ok := st.FleetRoles[st.FleetRole]; ok {
			fmt.Fprintf(&b, "Active multi-model fleet role: %s.\n", st.FleetRole)
		}
	}
	if st.FleetCoordination {
		b.WriteString("Fleet coordination mode is ACTIVE for this conversation.\n")
	}
	if st.Verbosity != "" && st.Verbosity != "normal" {
		fmt.Fprintf(&b, "Response verbosity preference: %s.\n", st.Verbosity)
	}
	if st.SessionRole != nil {
		b.WriteString("\n\n")
		b.WriteString(st.SessionRole.Guidance())
	}
	return strings.TrimSpace(b.String())
}

func (s *codewhaleRuntime) currentCwd(ctx sdk.Context) string {
	s.mu.RLock()
	cwd := s.cwd
	s.mu.RUnlock()
	if cwd == "" {
		cwd = ctx.Cwd()
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return cwd
}

func (s *codewhaleRuntime) currentHomeDir() string {
	s.mu.RLock()
	home := s.homeDir
	s.mu.RUnlock()
	return home
}

func (s *codewhaleRuntime) recordToolCall(tc ReceiptToolCall, touched []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.turn.Active {
		return
	}
	s.turn.ToolCalls = append(s.turn.ToolCalls, tc)
	if len(touched) > 0 {
		s.turn.FilesTouched = append(s.turn.FilesTouched, touched...)
	}
}

func (s *codewhaleRuntime) ensurePreTurnSnapshot(cwd string) {
	s.mu.RLock()
	prev := s.restorePoint
	turnIdx := s.turn.TurnIndex
	head := s.turn.GitHeadBefore
	home := s.homeDir
	s.mu.RUnlock()

	label := fmt.Sprintf("pre-turn-%d", turnIdx)
	if prev != nil {
		label = fmt.Sprintf("pre-tool-%d", turnIdx)
	}
	agentDir := ResolvePigAgentDir(home)
	m, _, err := EnsureRestorePointInStore(cwd, agentDir, label, head, prev)
	if err != nil {
		return
	}
	snaps, _ := ListSnapshotsInStore(cwd, agentDir)
	s.mu.Lock()
	s.restorePoint = &m
	s.snapshotCount = len(snaps)
	if s.turn.Active && s.turn.TurnIndex == turnIdx {
		s.turn.SnapshotID = m.ID
		s.turn.SnapshotTaken = true
	}
	s.mu.Unlock()
}

func (s *codewhaleRuntime) refreshSessions(ctx sdk.Context) {
	s.mu.RLock()
	cwHome := s.cfg.CodeWhaleHome
	home := s.homeDir
	linked := s.linked
	s.mu.RUnlock()

	if cwHome == "" {
		cwHome = ResolveCodeWhaleHome(home)
	}
	pigAgentDir := ResolvePigAgentDir(home)
	discovered := DiscoverSessions(cwHome, pigAgentDir, sessionFileFromContext(ctx), linked)

	s.mu.Lock()
	s.sessions = discovered
	s.mu.Unlock()
}

func sessionFileFromContext(ctx sdk.Context) string {
	if sf, err := ctx.GetSessionFile(); err == nil && sf != nil {
		return strings.TrimSpace(*sf)
	}
	return ""
}

func (s *codewhaleRuntime) triggerGitProbe(ctx sdk.Context) {
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return
	}
	if s.gitProbeRunning {
		s.gitProbePending = true
		s.mu.Unlock()
		return
	}
	s.gitProbeRunning = true
	cwd := s.cwd
	probeCtx, cancel := context.WithCancel(context.Background())
	s.probeCancel = cancel
	s.probeWg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.probeWg.Done()
		for {
			branch, dirty := probeGitStatus(probeCtx, cwd)
			s.mu.Lock()
			changed := s.gitBranch != branch || s.gitDirty != dirty
			s.gitBranch = branch
			s.gitDirty = dirty
			again := s.gitProbePending && !s.shutdown
			s.gitProbePending = false
			if !again {
				s.gitProbeRunning = false
				s.probeCancel = nil
			}
			cwd = s.cwd
			s.mu.Unlock()

			if changed && probeCtx.Err() == nil {
				s.publishState(ctx)
			}
			if !again || probeCtx.Err() != nil {
				return
			}
		}
	}()
}

func (s *codewhaleRuntime) stopProbes() {
	s.mu.Lock()
	s.shutdown = true
	cancel := s.probeCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.probeWg.Wait()
}

func hardenedGitCommand(ctx context.Context, cwd string, args ...string) *exec.Cmd {
	baseArgs := []string{
		"--no-pager",
		"--no-optional-locks",
		"-c", "core.fsmonitor=false",
		"-c", "safe.bareRepository=explicit",
		"-c", "diff.external=",
		"-c", "core.pager=cat",
	}
	cmd := exec.CommandContext(ctx, "git", append(baseArgs, args...)...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"GIT_PAGER=cat",
		"GIT_EXTERNAL_DIFF=",
		"GIT_TERMINAL_PROMPT=0",
	)
	return cmd
}

func probeGitStatus(parent context.Context, cwd string) (branch string, dirty bool) {
	if cwd == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(parent, gitProbeTimeout)
	defer cancel()

	brCmd := hardenedGitCommand(ctx, cwd, "rev-parse", "--abbrev-ref", "HEAD")
	brOut, err := brCmd.Output()
	if err != nil {
		return "", false
	}
	branch = strings.TrimSpace(string(brOut))

	stCmd := hardenedGitCommand(ctx, cwd, "status", "--porcelain", "--no-renames")
	stOut, err := stCmd.Output()
	if err != nil {
		return branch, false
	}
	dirty = len(bytes.TrimSpace(stOut)) > 0
	return branch, dirty
}

func probeGitHead(parent context.Context, cwd string) string {
	if cwd == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(parent, gitProbeTimeout)
	defer cancel()
	cmd := hardenedGitCommand(ctx, cwd, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sendCommandOutput(ctx sdk.Context, text string) error {
	if ctx.HasUI() && !strings.Contains(text, "\n") {
		ctx.Notify(text, "info")
		return nil
	}
	_ = ctx.SendMessage(outputCustomType, text, true, sdk.SendMessageOptions{TriggerTurn: sdk.Bool(false)})
	return nil
}

func extractToolCallHints(data map[string]any) ToolCallHints {
	var hints ToolCallHints
	if data == nil {
		return hints
	}
	readBool := func(m map[string]any, key string) (bool, bool) {
		if m == nil {
			return false, false
		}
		b, ok := m[key].(bool)
		return b, ok
	}
	annotations, _ := data["annotations"].(map[string]any)
	if annotations == nil {
		annotations, _ = data["toolAnnotations"].(map[string]any)
	}
	if b, ok := readBool(annotations, "readOnlyHint"); ok {
		hints.ReadOnlyHint = b
	}
	if b, ok := readBool(annotations, "destructiveHint"); ok {
		hints.DestructiveHint = b
	}
	if b, ok := readBool(data, "readOnlyHint"); ok {
		hints.ReadOnlyHint = b
	}
	if b, ok := readBool(data, "destructiveHint"); ok {
		hints.DestructiveHint = b
	}
	if b, ok := readBool(data, "trustedReadOnly"); ok {
		hints.Trusted = b
	}
	return hints
}

func extractReceiptReview(data map[string]any, mode PermissionMode, decisionModel string) *ReceiptReview {
	if mode != ModeAutoReview || data == nil {
		return nil
	}
	kind := stringParam(data, "reviewKind")
	model := stringParam(data, "reviewModel")
	if model == "" {
		model = strings.TrimSpace(decisionModel)
	}
	confidence, hasConfidence := numericParam(data, "reviewConfidence")
	inputTokens, hasInput := numericParam(data, "reviewInputTokens")
	outputTokens, hasOutput := numericParam(data, "reviewOutputTokens")
	complete, hasComplete := data["reviewUsageComplete"].(bool)
	if kind == "" && !hasConfidence && !hasInput && !hasOutput && !hasComplete && stringParam(data, "reviewModel") == "" {
		return nil
	}
	if kind == "" {
		kind = "decision"
	}
	review := &ReceiptReview{
		Kind:  kind,
		Model: model,
	}
	if hasConfidence && confidence >= 0 && confidence <= 1 {
		c := confidence
		review.Confidence = &c
	}
	if hasInput || hasOutput || hasComplete {
		review.Usage = &ReceiptReviewerUsage{
			InputTokens:  int(inputTokens),
			OutputTokens: int(outputTokens),
			Complete:     complete,
		}
	}
	if cost := stringParam(data, "reviewProviderCostUSD"); cost != "" {
		review.ProviderCostUSD = cost
	}
	return review
}

func numericParam(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func stringParam(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func summarizeToolInput(toolName string, input map[string]any) string {
	if input == nil {
		return ""
	}
	if cmd := ExtractShellCommand(input); cmd != "" {
		return truncateRunes(cmd, 60)
	}
	if paths := ExtractTouchedPaths(toolName, input); len(paths) > 0 {
		return strings.Join(paths, ", ")
	}
	return ""
}

func extractAssistantTextFromTurnEnd(data map[string]any) string {
	if data == nil {
		return ""
	}
	if txt, _ := data["text"].(string); strings.TrimSpace(txt) != "" {
		return strings.TrimSpace(txt)
	}
	if msg, ok := data["message"].(map[string]any); ok {
		if txt := extractAnyText(msg["content"]); txt != "" {
			return txt
		}
	}
	return ""
}

func filterCompletions(prefix string, items []sdk.AutocompleteItem) []sdk.AutocompleteItem {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		return items
	}
	var out []sdk.AutocompleteItem
	for _, it := range items {
		if strings.HasPrefix(strings.ToLower(it.Value), p) {
			out = append(out, it)
		}
	}
	return out
}
