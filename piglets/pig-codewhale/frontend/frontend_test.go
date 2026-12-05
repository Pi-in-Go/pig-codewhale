package frontend

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

var sgrColorRegex = regexp.MustCompile(`\x1b\[[0-9;]*m`)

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
	var buf bytes.Buffer
	f := New()
	sess, err := f.Open(fe.Env{
		Out:     &buf,
		Columns: 60,
		Getenv: func(k string) string {
			if k == "LINES" {
				return "18"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sess.Close()

	cwSess := sess.(*codewhaleSession)
	cwSess.mu.Lock()
	frame := cwSess.renderScreenLocked(60, 18)
	cwSess.mu.Unlock()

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
