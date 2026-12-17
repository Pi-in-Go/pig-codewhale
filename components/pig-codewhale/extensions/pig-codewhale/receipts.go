package pigcodewhale

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ReceiptToolCall records one tool call inside a verifiable turn receipt.
type ReceiptToolCall struct {
	Name      string `json:"name"`
	Summary   string `json:"summary,omitempty"`
	Decision  string `json:"decision"`
	ReviewTag string `json:"reviewTag,omitempty"`
	Blocked   bool   `json:"blocked,omitempty"`
}

// ReceiptResolvedRoute records the effective model & fleet route resolved for a turn.
type ReceiptResolvedRoute struct {
	Role         string `json:"role,omitempty"`
	Model        string `json:"model,omitempty"`
	Coordination bool   `json:"coordination,omitempty"`
}

// TurnReceipt is a SHA-256 tamper-evident record of one agent turn, chained to PrevHash.
type TurnReceipt struct {
	TurnIndex     int                   `json:"turnIndex"`
	Timestamp     string                `json:"timestamp"`
	Mode          PermissionMode        `json:"mode"`
	FleetRole     string                `json:"fleetRole,omitempty"`
	Model         string                `json:"model,omitempty"`
	ResolvedRoute *ReceiptResolvedRoute `json:"resolvedRoute,omitempty"`
	ToolCalls     []ReceiptToolCall     `json:"toolCalls,omitempty"`
	FilesTouched  []string              `json:"filesTouched,omitempty"`
	GitHeadBefore string                `json:"gitHeadBefore,omitempty"`
	GitHeadAfter  string                `json:"gitHeadAfter,omitempty"`
	PrevHash      string                `json:"prevHash"`
	Hash          string                `json:"hash"`
}

// ReceiptVerifyResult reports the integrity check of .codewhale/receipts.jsonl.
type ReceiptVerifyResult struct {
	Valid       bool   `json:"valid"`
	Count       int    `json:"count"`
	BrokenIndex int    `json:"brokenIndex,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// ReceiptsFilePath returns <cwd>/.codewhale/receipts.jsonl.
func ReceiptsFilePath(cwd string) string {
	return filepath.Join(cwd, ".codewhale", "receipts.jsonl")
}

// ComputeReceiptHash computes the deterministic SHA-256 hex digest of a TurnReceipt
// with its Hash field zeroed.
func ComputeReceiptHash(r TurnReceipt) string {
	cp := r
	cp.Hash = ""
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// LoadReceipts reads all TurnReceipts from <cwd>/.codewhale/receipts.jsonl.
func LoadReceipts(cwd string) ([]TurnReceipt, error) {
	path := ReceiptsFilePath(cwd)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []TurnReceipt
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r TurnReceipt
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return out, fmt.Errorf("receipt line %d: %w", lineNo, err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// AppendReceipt seals a TurnReceipt with PrevHash and SHA-256 Hash and appends it
// to <cwd>/.codewhale/receipts.jsonl.
func AppendReceipt(cwd string, r TurnReceipt) (TurnReceipt, error) {
	if strings.TrimSpace(cwd) == "" {
		return r, fmt.Errorf("cannot append receipt: empty workspace directory")
	}
	existing, err := LoadReceipts(cwd)
	if err != nil {
		return r, err
	}
	if len(existing) > 0 {
		r.PrevHash = existing[len(existing)-1].Hash
		if r.TurnIndex <= 0 {
			r.TurnIndex = existing[len(existing)-1].TurnIndex + 1
		}
	} else {
		r.PrevHash = "genesis"
		if r.TurnIndex <= 0 {
			r.TurnIndex = 1
		}
	}
	if len(r.FilesTouched) > 0 {
		slices.Sort(r.FilesTouched)
		r.FilesTouched = slices.Compact(r.FilesTouched)
	}
	r.Hash = ComputeReceiptHash(r)

	path := ReceiptsFilePath(cwd)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return r, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return r, err
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return r, err
	}
	return r, nil
}

// VerifyReceipts checks both each receipt's SHA-256 digest and the prevHash chain.
func VerifyReceipts(cwd string) (ReceiptVerifyResult, error) {
	receipts, err := LoadReceipts(cwd)
	if err != nil {
		return ReceiptVerifyResult{
			Valid:  false,
			Reason: err.Error(),
		}, nil
	}
	prev := "genesis"
	for i, r := range receipts {
		if r.PrevHash != prev {
			return ReceiptVerifyResult{
				Valid:       false,
				Count:       len(receipts),
				BrokenIndex: i + 1,
				Reason:      fmt.Sprintf("chain break at receipt #%d (expected prevHash %q, got %q)", i+1, prev, r.PrevHash),
			}, nil
		}
		want := ComputeReceiptHash(r)
		if r.Hash != want {
			return ReceiptVerifyResult{
				Valid:       false,
				Count:       len(receipts),
				BrokenIndex: i + 1,
				Reason:      fmt.Sprintf("SHA-256 mismatch at receipt #%d (expected %s, got %s)", i+1, want[:12], shortHash(r.Hash)),
			}, nil
		}
		prev = r.Hash
	}
	return ReceiptVerifyResult{
		Valid: true,
		Count: len(receipts),
	}, nil
}

// ClearReceipts removes <cwd>/.codewhale/receipts.jsonl.
func ClearReceipts(cwd string) error {
	err := os.Remove(ReceiptsFilePath(cwd))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// FormatReceiptSummary renders a human-readable summary of a TurnReceipt.
func FormatReceiptSummary(r TurnReceipt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Receipt #%d · %s · %s · sha256:%s\n", r.TurnIndex, ModeBadge(r.Mode), r.Timestamp, shortHash(r.Hash))
	if r.Model != "" || r.FleetRole != "" {
		fmt.Fprintf(&b, "  Model: %s (fleet role: %s)\n", r.Model, r.FleetRole)
	}
	if r.ResolvedRoute != nil {
		fmt.Fprintf(&b, "  Resolved route: role=%s model=%s coordination=%v\n",
			r.ResolvedRoute.Role, r.ResolvedRoute.Model, r.ResolvedRoute.Coordination)
	}
	if r.GitHeadBefore != "" || r.GitHeadAfter != "" {
		fmt.Fprintf(&b, "  Git HEAD: %s -> %s\n", shortHash(r.GitHeadBefore), shortHash(r.GitHeadAfter))
	}
	if len(r.FilesTouched) > 0 {
		fmt.Fprintf(&b, "  Files touched (%d): %s\n", len(r.FilesTouched), strings.Join(r.FilesTouched, ", "))
	}
	if len(r.ToolCalls) > 0 {
		fmt.Fprintf(&b, "  Tool calls (%d):\n", len(r.ToolCalls))
		for i, tc := range r.ToolCalls {
			status := tc.Decision
			if tc.Blocked {
				status = "blocked"
			}
			if tc.ReviewTag != "" {
				status += " [" + tc.ReviewTag + "]"
			}
			if tc.Summary != "" {
				fmt.Fprintf(&b, "    %d. %s (%s) — %s\n", i+1, tc.Name, status, tc.Summary)
			} else {
				fmt.Fprintf(&b, "    %d. %s (%s)\n", i+1, tc.Name, status)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "none"
	}
	return h
}
