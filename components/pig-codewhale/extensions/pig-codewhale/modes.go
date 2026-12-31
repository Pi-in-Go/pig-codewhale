package pigcodewhale

import (
	"fmt"
	"strings"
)

// PermissionMode represents CodeWhale's 5-stop permission posture dial.
type PermissionMode string

const (
	ModeAsk         PermissionMode = "ask"
	ModeAcceptEdits PermissionMode = "accept-edits"
	ModePlan        PermissionMode = "plan"
	ModeAutoReview  PermissionMode = "auto-review"
	ModeFullAccess  PermissionMode = "full-access"
)

// ModeOrder is CodeWhale's canonical Shift+Tab cycle order:
// Ask -> Accept Edits -> Plan -> Auto-Review -> Full Access -> Ask.
var ModeOrder = []PermissionMode{
	ModeAsk,
	ModeAcceptEdits,
	ModePlan,
	ModeAutoReview,
	ModeFullAccess,
}

// ParseMode parses canonical mode names and upstream compatibility aliases.
func ParseMode(raw string) (PermissionMode, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	switch s {
	case "ask":
		return ModeAsk, true
	case "accept-edits", "accept", "edits", "work", "act", "operate", "default":
		return ModeAcceptEdits, true
	case "plan", "read-only", "readonly":
		return ModePlan, true
	case "auto-review", "autoreview", "review", "auto":
		return ModeAutoReview, true
	case "full-access", "full", "yolo", "danger-full-access":
		return ModeFullAccess, true
	default:
		return "", false
	}
}

// CycleMode advances the permission posture dial by one stop.
func CycleMode(cur PermissionMode) PermissionMode {
	for i, m := range ModeOrder {
		if m == cur {
			return ModeOrder[(i+1)%len(ModeOrder)]
		}
	}
	return ModeAcceptEdits
}

// ModeLabel returns the human-readable posture label.
func ModeLabel(m PermissionMode) string {
	switch m {
	case ModeAsk:
		return "Ask"
	case ModeAcceptEdits:
		return "Accept Edits"
	case ModePlan:
		return "Plan"
	case ModeAutoReview:
		return "Auto-Review"
	case ModeFullAccess:
		return "Full Access"
	default:
		return "Accept Edits"
	}
}

// ModeBadge returns the bracketed posture badge shown in the TUI.
func ModeBadge(m PermissionMode) string {
	return "[" + ModeLabel(m) + "]"
}

// ToolDecision is the posture verdict for a tool call.
type ToolDecision string

const (
	DecisionAllow  ToolDecision = "allow"
	DecisionPrompt ToolDecision = "prompt"
	DecisionDeny   ToolDecision = "deny"
)

// ToolVerdict captures the outcome of evaluating a tool call under a PermissionMode.
type ToolVerdict struct {
	Decision  ToolDecision
	Reason    string
	ReviewTag string
	Mutating  bool
}

// ToolCallHints carries MCP tool annotations reported by the host. MCP
// readOnlyHint values are author claims and are NOT verified: Auto-Review must
// still check a declared read-only MCP tool instead of trusting the label.
type ToolCallHints struct {
	ReadOnlyHint    bool
	DestructiveHint bool
	// Trusted marks a read-only hint as verified by a reviewed plugin or the
	// signed desktop browser pool. Local MCP annotations are never trusted.
	Trusted bool
}

// IsMCPTool reports whether toolName addresses an MCP server tool.
func IsMCPTool(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	return strings.HasPrefix(name, "mcp_") || strings.HasPrefix(name, "mcp__")
}

var readOnlyTools = map[string]bool{
	"read":        true,
	"read_file":   true,
	"grep":        true,
	"grep_files":  true,
	"find":        true,
	"glob":        true,
	"ls":          true,
	"file_search": true,
	"view_image":  true,
	"todo_read":   true,
	"get_goal":    true,
}

var fileEditTools = map[string]bool{
	"write":       true,
	"write_file":  true,
	"edit":        true,
	"edit_file":   true,
	"apply_patch": true,
	"patch":       true,
	"delete_file": true,
}

var shellTools = map[string]bool{
	"bash":          true,
	"exec":          true,
	"exec_shell":    true,
	"shell":         true,
	"shell_command": true,
	"run_command":   true,
}

// IsMutatingTool reports whether a tool name can mutate workspace or system state.
func IsMutatingTool(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if readOnlyTools[name] {
		return false
	}
	if fileEditTools[name] || shellTools[name] {
		return true
	}
	return false
}

// IsDangerousCommand detects high-risk shell patterns blocked under Auto-Review.
func IsDangerousCommand(cmd string) (bool, string) {
	lower := strings.ToLower(strings.TrimSpace(cmd))
	if lower == "" {
		return false, ""
	}
	patterns := []struct {
		substr string
		reason string
	}{
		{"rm -rf /", "recursive delete at filesystem root"},
		{"rm -fr /", "recursive delete at filesystem root"},
		{"mkfs.", "filesystem format command"},
		{"dd if=", "raw disk write command"},
		{":(){ :|:& };:", "fork bomb"},
		{"shutdown", "system shutdown command"},
		{"reboot", "system reboot command"},
	}
	for _, p := range patterns {
		if strings.Contains(lower, p.substr) {
			return true, p.reason
		}
	}
	if (strings.Contains(lower, "curl ") || strings.Contains(lower, "wget ")) &&
		(strings.Contains(lower, "| sh") || strings.Contains(lower, "| bash") || strings.Contains(lower, "|sh") || strings.Contains(lower, "|bash")) {
		return true, "pipe remote script directly to shell"
	}
	return false, ""
}

// ExtractShellCommand returns the command string from a shell tool's input map.
func ExtractShellCommand(input map[string]any) string {
	for _, k := range []string{"command", "cmd", "script"} {
		if v, ok := input[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ExtractTouchedPaths extracts file path arguments from a tool call input map.
func ExtractTouchedPaths(toolName string, input map[string]any) []string {
	if input == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	for _, k := range []string{"path", "file_path", "file", "target", "dest", "destination"} {
		if v, ok := input[k].(string); ok {
			add(v)
		}
	}
	if arr, ok := input["paths"].([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	return out
}

// EvaluateToolCall evaluates a tool invocation against the active 5-mode permission posture.
func EvaluateToolCall(mode PermissionMode, toolName string, input map[string]any) ToolVerdict {
	return EvaluateToolCallWithHints(mode, toolName, input, ToolCallHints{})
}

// EvaluateToolCallWithHints evaluates a tool invocation with MCP annotation
// hints. A declared read-only MCP tool is still checked under Auto-Review;
// only a verified/trusted read-only hint runs like a built-in resource read.
func EvaluateToolCallWithHints(mode PermissionMode, toolName string, input map[string]any, hints ToolCallHints) ToolVerdict {
	name := strings.ToLower(strings.TrimSpace(toolName))
	isEdit := fileEditTools[name]
	isShell := shellTools[name]
	mutating := isEdit || isShell

	if readOnlyTools[name] {
		return ToolVerdict{Decision: DecisionAllow, Mutating: false}
	}

	if IsMCPTool(name) {
		if hints.Trusted && hints.ReadOnlyHint {
			return ToolVerdict{Decision: DecisionAllow, Mutating: false}
		}
		// A declared destructive hint always blocks under Auto-Review; a
		// declared read-only hint from an unverified server is still checked.
		if mode == ModeFullAccess {
			return ToolVerdict{
				Decision: DecisionAllow,
				Mutating: true,
				Reason:   "unrestricted under Full Access posture",
			}
		}
		if mode == ModePlan || hints.DestructiveHint {
			tag := "auto-review:mcp-unverified"
			reason := fmt.Sprintf("unverified MCP tool %q cannot run under %s", toolName, ModeLabel(mode))
			if mode == ModeAutoReview {
				reason = fmt.Sprintf("Auto-Review blocked unverified MCP tool %q (destructive hint)", toolName)
				tag = "auto-review:blocked"
			}
			return ToolVerdict{
				Decision:  DecisionDeny,
				Mutating:  true,
				ReviewTag: tag,
				Reason:    reason,
			}
		}
		reason := fmt.Sprintf("Auto-Review requires confirmation for unverified MCP tool %q", toolName)
		if hints.ReadOnlyHint {
			reason = fmt.Sprintf("Auto-Review requires confirmation for unverified MCP tool %q (declared read-only is not verified)", toolName)
		}
		return ToolVerdict{
			Decision:  DecisionPrompt,
			Mutating:  true,
			ReviewTag: "auto-review:mcp-unverified",
			Reason:    reason,
		}
	}

	switch mode {
	case ModePlan:
		if mutating {
			return ToolVerdict{
				Decision: DecisionDeny,
				Mutating: true,
				Reason:   fmt.Sprintf("Plan mode is read-only: blocked mutating tool %q (press Shift+Tab or run /mode accept-edits to allow edits)", toolName),
			}
		}
		return ToolVerdict{Decision: DecisionAllow, Mutating: false}

	case ModeAsk:
		if mutating {
			return ToolVerdict{
				Decision: DecisionPrompt,
				Mutating: true,
				Reason:   fmt.Sprintf("Ask mode requires confirmation before running %q", toolName),
			}
		}
		return ToolVerdict{Decision: DecisionAllow, Mutating: false}

	case ModeAcceptEdits:
		if isEdit {
			return ToolVerdict{
				Decision: DecisionAllow,
				Mutating: true,
				Reason:   "allowed by Accept Edits posture",
			}
		}
		if isShell {
			return ToolVerdict{
				Decision: DecisionPrompt,
				Mutating: true,
				Reason:   fmt.Sprintf("Accept Edits mode requires confirmation before shell tool %q", toolName),
			}
		}
		return ToolVerdict{Decision: DecisionAllow, Mutating: false}

	case ModeAutoReview:
		if isShell {
			cmd := ExtractShellCommand(input)
			if dangerous, why := IsDangerousCommand(cmd); dangerous {
				return ToolVerdict{
					Decision:  DecisionDeny,
					Mutating:  true,
					ReviewTag: "auto-review:blocked",
					Reason:    fmt.Sprintf("Auto-Review blocked high-risk command (%s): %q", why, cmd),
				}
			}
		}
		tag := "auto-review:approved"
		return ToolVerdict{
			Decision:  DecisionAllow,
			Mutating:  mutating,
			ReviewTag: tag,
			Reason:    "approved with auto-review tag",
		}

	case ModeFullAccess:
		return ToolVerdict{
			Decision: DecisionAllow,
			Mutating: mutating,
			Reason:   "unrestricted under Full Access posture",
		}

	default:
		return EvaluateToolCallWithHints(ModeAcceptEdits, toolName, input, hints)
	}
}
