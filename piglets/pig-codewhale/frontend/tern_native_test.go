package frontend

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
	"github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend/terntest"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestTernNativeIdleWelcomeSidebarAndFooterFilter(t *testing.T) {
	host := terntest.NewHost(t)
	sess := host.OpenReady(Frontend(), nil)

	st, ok := sess.(fe.StructuredTranscriptSession)
	if !ok {
		t.Fatalf("native session does not implement fe.StructuredTranscriptSession")
	}
	opts := st.StructuredTranscript()
	if !opts.Toasts || !opts.AssistantTurns || !opts.FormCards {
		t.Fatalf("StructuredTranscript = %+v, want all true", opts)
	}

	cwState := CodeWhaleState{
		Version:       "0.1.0",
		Mode:          "plan",
		ModeLabel:     "Plan",
		FleetRole:     "reviewer",
		FleetRoles:    map[string]string{"coder": "test-coder-model", "reviewer": "test-reviewer-model"},
		Model:         "test-reviewer-model",
		Cwd:           "/tmp/workspace",
		GitBranch:     "main",
		GitDirty:      true,
		ReceiptCount:  3,
		SnapshotCount: 2,
		Sessions: []SessionSummary{
			{ID: "sess-1", Source: "pig", Title: "Review patch", Active: true},
		},
	}
	rawState, err := json.Marshal(cwState)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}

	ops := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "footer",
			Index:  0,
			Node: fe.Footer{
				Model:             "test-reviewer-model",
				Cwd:               "/tmp/workspace",
				GitBranch:         "main",
				ContextUsage:      fe.ContextUsage{Percent: 25, ContextWindow: 128000},
				ExtensionStatuses: []string{codewhaleStatePrefix + string(rawState), "custom-badge"},
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "header",
			Index:  0,
			Node: fe.Lines{
				Lines: []string{"  pig v0.9.0", "  ctrl+o expand · esc interrupt"},
				Click: &fe.Area{Row: 0, Column: 0, Rows: 2, Columns: 6},
			},
		},
	)

	// FooterFilter must strip raw "codewhale-state:" JSON from the status strip.
	wire := mustMarshalCW(t, ops)
	if strings.Contains(wire, codewhaleStatePrefix) {
		t.Fatalf("raw codewhale-state: leaked into TSP wire ops: %s", wire)
	}
	if !strings.Contains(wire, "[Plan]") || !strings.Contains(wire, "fleet:reviewer") || !strings.Contains(wire, "custom-badge") {
		t.Fatalf("expected filtered status badges in wire ops, got: %s", wire)
	}

	// Welcome card replaces startup header.
	welcomes := terntest.NodesByRole(ops, "codewhale.welcome")
	if len(welcomes) != 1 {
		t.Fatalf("expected 1 codewhale.welcome card, got %d in %s", len(welcomes), wire)
	}
	if head := terntest.StringProp(welcomes[0], "head"); !strings.Contains(head, codewhaleBrandName) {
		t.Fatalf("welcome head = %q, want %q", head, codewhaleBrandName)
	}

	// SideRegion renders real status, fleets, and sessions when wide enough.
	sidebars := terntest.NodesByRole(ops, "codewhale.sidebar")
	if len(sidebars) != 1 {
		t.Fatalf("expected 1 codewhale.sidebar overlay, got %d", len(sidebars))
	}
	if fleets := terntest.NodesByRole(ops, "codewhale.sidebar.fleets"); len(fleets) != 1 {
		t.Fatalf("expected 1 codewhale.sidebar.fleets table, got %d", len(fleets))
	}
	if sessions := terntest.NodesByRole(ops, "codewhale.sidebar.sessions"); len(sessions) != 1 {
		t.Fatalf("expected 1 codewhale.sidebar.sessions table, got %d", len(sessions))
	}

	// Ctrl+X a toggles sidebar visibility.
	if !sess.HandleInput("\x18") {
		t.Fatalf("expected Ctrl+X prefix to be consumed")
	}
	if !sess.HandleInput("a") {
		t.Fatalf("expected Ctrl+X a to be consumed")
	}
	_ = host.Frames()

	if ignored := host.IgnoredActions(); len(ignored) != 0 {
		t.Fatalf("IgnoredActions = %+v, want empty", ignored)
	}
}

func TestTernNativeTurnToolCallsWorkingAndShiftTab(t *testing.T) {
	host := terntest.NewHost(t)
	sess := host.OpenReady(Frontend(), nil)

	ops := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "tool.bash",
			Index:  0,
			Node: fe.ToolCard{
				Name:      "bash",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"command": "go test ./..."},
				Output:    "ok\n",
				Elapsed:   250 * time.Millisecond,
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "tool.edit",
			Index:  1,
			Node: fe.ToolCard{
				Name:      "edit",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"path": "main.go"},
				Diff:      &fe.Diff{Text: "@@ -1,2 +1,2 @@\n-old\n+new\n"},
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "tool.read",
			Index:  2,
			Node: fe.ToolCard{
				Name:      "read",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"path": "README.md"},
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "working",
			Index:  0,
			Node:   fe.Working{Message: "Running tests", Interruptible: true, StartedAt: time.Now().Add(-2 * time.Second)},
		},
	)

	if shells := terntest.NodesByRole(ops, "codewhale.tool.shell"); len(shells) != 1 || shells[0]["k"] != tern.KindShell {
		t.Fatalf("expected 1 KindShell codewhale.tool.shell, got %#v", shells)
	}
	if diffs := terntest.NodesByRole(ops, "codewhale.tool.diff"); len(diffs) != 1 || diffs[0]["k"] != tern.KindDiff {
		t.Fatalf("expected 1 KindDiff codewhale.tool.diff, got %#v", diffs)
	}
	if reads := terntest.NodesByRole(ops, "codewhale.tool.read"); len(reads) != 1 || reads[0]["k"] != tern.KindTool {
		t.Fatalf("expected 1 KindTool codewhale.tool.read, got %#v", reads)
	}

	stops := terntest.NodesByRole(ops, "codewhale.working.stop")
	if len(stops) != 1 {
		t.Fatalf("expected 1 codewhale.working.stop button, got %d", len(stops))
	}
	stopID, _ := stops[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":` + mustQuoteCW(stopID) + `,"act":"click"}`)
	host.Sync()
	if got := host.Interrupts(); got != 1 {
		t.Fatalf("Interrupts = %d, want 1", got)
	}

	// Shift+Tab cycles posture via /mode cycle.
	if !sess.HandleInput("\x1b[Z") {
		t.Fatalf("expected Shift+Tab to be consumed")
	}
	sends := host.Sends()
	if len(sends) != 1 || sends[0] != "/mode cycle" {
		t.Fatalf("Sends = %#v, want [\"/mode cycle\"]", sends)
	}

	if ignored := host.IgnoredActions(); len(ignored) != 0 {
		t.Fatalf("IgnoredActions = %+v, want empty", ignored)
	}
}

func TestTernNativeApprovalFormCardClickAnswers(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	ops := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionMain,
		ID:     "form.1",
		Index:  0,
		Node: fe.FormCard{
			FormID: "approve-bash",
			Title:  "Approve command",
			Sections: []fe.FormSection{{
				Description: "Run git status",
				Fields: []fe.FormField{{
					ID:   "decision",
					Kind: "select",
					Options: []fe.FormOption{
						{Value: "allow", Label: "Allow once"},
						{Value: "deny", Label: "Deny"},
					},
				}},
			}},
		},
	})

	cards := terntest.NodesByRole(ops, "codewhale.approval")
	if len(cards) != 1 {
		t.Fatalf("expected 1 codewhale.approval card, got %d", len(cards))
	}
	choices := terntest.NodesByRole(ops, "codewhale.approval.choice")
	if len(choices) != 2 {
		t.Fatalf("expected 2 codewhale.approval.choice buttons, got %d", len(choices))
	}
	choiceID, _ := choices[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":` + mustQuoteCW(choiceID) + `,"act":"codewhale.pick.0"}`)
	host.Sync()

	submits := host.FormSubmits()
	if len(submits) != 1 {
		t.Fatalf("FormSubmits = %+v, want 1", submits)
	}
	if submits[0].FormID != "approve-bash" || !submits[0].Submitted || submits[0].Values["decision"] != "allow" {
		t.Fatalf("unexpected FormSubmit: %+v", submits[0])
	}
	if ignored := host.IgnoredActions(); len(ignored) != 0 {
		t.Fatalf("IgnoredActions = %+v, want empty", ignored)
	}
}

func TestTernNativeQueuedMessagesAndOverlayDismiss(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	// Queued messages from Frame.QueuedMessages render natively in the dock.
	host.ApplyFrame(fe.Frame{
		QueuedMessages: &fe.QueuedMessages{
			Steering:  []string{"focus on tests"},
			FollowUps: []string{"summarize diff"},
		},
	})
	var qOps []any
	for _, f := range host.Frames() {
		if list, ok := f.Body["ops"].([]any); ok {
			qOps = append(qOps, list...)
		}
	}
	if queued := terntest.NodesByRole(qOps, "pig.queued"); len(queued) != 1 {
		t.Fatalf("expected 1 pig.queued node, got %d in %s", len(queued), mustMarshalCW(t, qOps))
	}
	if wire := mustMarshalCW(t, qOps); !strings.Contains(wire, "focus on tests") || !strings.Contains(wire, "summarize diff") {
		t.Fatalf("expected queued message text in wire ops: %s", wire)
	}

	// Capturing overlay renders as native card; Close button dismisses it via Env.Act.
	ovOps := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.1",
		Index:  0,
		Node: fe.Overlay{
			Lines: []string{"Receipts Verification", "Chain verified: 3 entries"},
		},
	})
	ovCards := terntest.NodesByRole(ovOps, "codewhale.overlay")
	if len(ovCards) != 1 {
		t.Fatalf("expected 1 codewhale.overlay card, got %d", len(ovCards))
	}
	dismissBtns := terntest.NodesByRole(ovOps, "codewhale.overlay.dismiss")
	if len(dismissBtns) != 1 {
		t.Fatalf("expected 1 codewhale.overlay.dismiss button, got %d", len(dismissBtns))
	}
	dismissID, _ := dismissBtns[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":` + mustQuoteCW(dismissID) + `,"act":"click"}`)
	host.Sync()

	actions := host.Actions()
	if len(actions) != 1 || actions[0].Node != "overlay.1" || actions[0].Kind != fe.Dismiss {
		t.Fatalf("Actions = %+v, want [{Node:overlay.1 Kind:Dismiss}]", actions)
	}
	if ignored := host.IgnoredActions(); len(ignored) != 0 {
		t.Fatalf("IgnoredActions = %+v, want empty", ignored)
	}
}

func TestTernNativeOptOutsAndNonTernFallback(t *testing.T) {
	// Outside Tern -> ANSI codewhaleSession directly.
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Getenv:  func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("Open outside Tern failed: %v", err)
	}
	if _, ok := sess.(*codewhaleSession); !ok {
		t.Fatalf("expected *codewhaleSession outside Tern, got %T", sess)
	}
	_ = sess.Close()

	// PIG_CODEWHALE_STOCK_TUI=1 declines both native and ANSI.
	sess, err = Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Getenv: func(k string) string {
			switch k {
			case "TERM_PROGRAM":
				return "tern"
			case "PIG_CODEWHALE_STOCK_TUI":
				return "1"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Open with stock opt-out failed: %v", err)
	}
	if sess != nil {
		_ = sess.Close()
		t.Fatalf("expected nil session when PIG_CODEWHALE_STOCK_TUI=1, got %T", sess)
	}

	// Compaction toast maps to KindRule.
	node, ok := codewhaleToastMapper("t.1", fe.Toast{Level: fe.ToastInfo, Text: "Compacted 12 messages"})
	if !ok || node.K != tern.KindRule {
		t.Fatalf("expected KindRule for compaction toast, got ok=%v node=%+v", ok, node)
	}
	if _, ok := codewhaleToastMapper("t.2", fe.Toast{Level: fe.ToastError, Text: "Compaction failed"}); ok {
		t.Fatalf("error toast should not be mapped to KindRule")
	}

	// DockLinesMapper hides raw state lines.
	if els, ok := codewhaleDockLinesMapper(ternfe.DockLinesContext{
		Lines: fe.Lines{Lines: []string{tui.StripTerminalSequences(codewhaleStatePrefix + "{}")}},
	}); !ok || len(els) != 0 {
		t.Fatalf("expected raw state dock lines to be hidden, got ok=%v len=%d", ok, len(els))
	}
}

func mustMarshalCW(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func mustQuoteCW(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
